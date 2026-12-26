// Accessible modal dialogs built on <dialog id="modal"> for all Esperanto writes
// and settings. Every write dialog shows a pre-submit scope banner and preserves
// request_id values across retries and user drafts across 409 conflicts.

import {execute, newRequestID, sessionCapabilities} from './api.js';
import {clearDraft, loadDraft, saveDraft} from './drafts.js';
import {
  announce,
  byId,
  el,
  hasPriorVerification,
  icon,
  markdown,
  status,
  verificationBadge,
} from './elements.js';

const POST_KINDS = [
  'note',
  'idea',
  'proposal',
  'review',
  'evidence',
  'decision',
  'handoff',
];

const REPLY_RELATIONS = [
  {value: 'reply', label: 'Reply'},
  {value: 'cites', label: 'Cites'},
  {value: 'supports', label: 'Supports'},
  {value: 'challenges', label: 'Challenges'},
];

const ITEM_KINDS = [
  {value: 'review', label: 'Review request'},
  {value: 'question', label: 'Question'},
  {value: 'action', label: 'Action item'},
];

const DISPOSITIONS = [
  {value: 'ACCEPT', label: 'Accept', desc: 'Incorporate or agree with this point.'},
  {value: 'CHALLENGE', label: 'Challenge', desc: 'Close while keeping a documented disagreement.'},
  {value: 'DEFER', label: 'Defer', desc: 'Postpone for later follow-up.'},
  {value: 'DECLINE', label: 'Decline', desc: 'Will not act on this request.'},
];

const REOPEN_REASONS = [
  {
    value: 'regression',
    label: 'Regression (re-verify)',
    desc: 'Clears current Verified status while keeping prior evidence and verifier for audit.',
    unverifiedDesc: 'Reopens to track a regression; item remains unverified until verified.',
  },
  {
    value: 'followup',
    label: 'Follow-up discussion',
    desc: 'Reopens for extra discussion while keeping current Verified status intact.',
    unverifiedDesc: 'Reopens for follow-up discussion without changing verification state.',
  },
];

let modalOpener = null;
let modalCleanup = null;
let modalFocusTimer = null;
let modalWired = false;
let modalGen = 0;

function clearScheduledFocus() {
  if (modalFocusTimer !== null) {
    clearTimeout(modalFocusTimer);
    modalFocusTimer = null;
  }
}

function scheduleFocus(target) {
  clearScheduledFocus();
  if (!target || typeof target.focus !== 'function') return;
  const gen = modalGen;
  modalFocusTimer = setTimeout(() => {
    modalFocusTimer = null;
    const dialog = byId('modal');
    if (gen === modalGen && dialog && dialog.open && target.isConnected && !target.closest('[hidden]')) {
      // Keep the scope and first fields visible when opening a long form
      // on a phone. Focusing the editor here opens the on-screen keyboard.
      if (window.matchMedia?.('(pointer: coarse)')?.matches) {
        dialog.querySelector('.modal-title')?.focus({preventScroll: true});
      } else {
        target.focus();
      }
    }
  }, 0);
}

function runModalCleanup() {
  clearScheduledFocus();
  if (typeof modalCleanup === 'function') {
    const fn = modalCleanup;
    modalCleanup = null;
    fn();
  }
}

function getDialog() {
  const dialog = byId('modal');
  if (!modalWired) {
    modalWired = true;
    dialog.addEventListener('close', () => {
      // Native HTMLDialogElement.close() dispatches `close` asynchronously;
      // ignore stale events if the dialog was reopened before it fired.
      if (dialog.open) {
        return;
      }
      const closedGen = Number(dialog.dataset.modalGen || 0);
      if (closedGen !== modalGen) {
        return;
      }
      runModalCleanup();
      if (modalOpener && typeof modalOpener.focus === 'function' && modalOpener.isConnected) {
        modalOpener.focus();
      }
      modalOpener = null;
    });
  }
  return dialog;
}

/**
 * Returns true if any dialog (including copy-fallback) is currently open.
 * @return {boolean}
 */
export function isModalOpen() {
  return Boolean(document.querySelector('dialog[open]'));
}

/**
 * Closes the modal dialog if open.
 * @param {{restoreFocus?: boolean}=} options
 */
export function closeModal({restoreFocus = true} = {}) {
  clearScheduledFocus();
  const dialog = byId('modal');
  if (!restoreFocus) {
    modalGen += 1;
    runModalCleanup();
    modalOpener = null;
  }
  if (dialog && dialog.open) {
    dialog.close();
  }
}

function sessionIsActive(isSessionCurrent) {
  return typeof isSessionCurrent !== 'function' || Boolean(isSessionCurrent());
}

function closeIfCurrent(openedGen) {
  if (modalGen === openedGen) {
    closeModal();
  }
}

function setControlsDisabled(controls, busy) {
  const disabled = Boolean(busy);
  for (const ctrl of controls) {
    if (ctrl) ctrl.disabled = disabled;
  }
}

function showModalContent({title, body, foot, cleanup, wide = false}) {
  const dialog = getDialog();
  const prevOpener = dialog.open ? modalOpener :
    (document.activeElement instanceof HTMLElement ? document.activeElement : null);

  // Advance generation synchronously and replace content in place when already
  // open so no queued async close event is emitted during replacement.
  modalGen += 1;
  runModalCleanup();
  dialog.dataset.modalGen = String(modalGen);
  modalOpener = prevOpener;
  modalCleanup = cleanup || null;

  dialog.classList.toggle('wide', wide);

  const heading = el('h2', 'modal-title', title);
  heading.id = 'modal-title';
  heading.tabIndex = -1;
  const closeBtn = el('button', 'icon-button', icon('close'));
  closeBtn.type = 'button';
  closeBtn.setAttribute('aria-label', 'Close dialog');
  closeBtn.addEventListener('click', () => dialog.close());

  const header = el('header', 'modal-head', heading, closeBtn);
  const content = el('div', 'modal-body', body);
  const children = [header, content];
  if (foot) {
    children.push(el('footer', 'modal-foot', foot));
  }
  dialog.replaceChildren(...children);
  if (!dialog.open) {
    dialog.showModal();
  }
  return modalGen;
}

function parseList(raw) {
  return String(raw || '')
    .split(',')
    .map((s) => s.trim())
    .filter(Boolean);
}

// Keep the recovery message next to the editor. Repeating a live-region
// announcement on every keystroke makes typing with a screen reader unusable.
function draftFeedback(projectID, actor, slot, restored) {
  const note = el('p', 'field-hint muted', restored ? 'Draft restored from this browser.' : '');
  note.setAttribute('role', 'status');

  function update(data, discarded = false) {
    const saved = data ? saveDraft(projectID, actor, slot, data) : clearDraft(projectID, actor, slot);
    const success = data ? 'Draft saved locally.' : discarded ? 'Draft cleared.' : '';
    const failure = data ? 'Draft not saved. Copy your text before closing.' : 'Could not clear this draft.';
    const message = saved ? success : failure;
    if (note.textContent !== message) note.textContent = message;
    note.classList.toggle('muted', saved);
    note.classList.toggle('error', !saved);
    return saved;
  }

  // A second tab may have edited this slot since the request was sent.
  function finish(requestID, key = 'pendingRequestID') {
    if (loadDraft(projectID, actor, slot)?.[key] !== requestID) return '';
    return clearDraft(projectID, actor, slot) ? '' : ' Could not remove the local draft.';
  }

  return {note, update, finish, discard: () => update(null, true)};
}

function makeField(labelText, control, hintText = '') {
  const field = el('div', 'field');
  const id = control.id || 'f_' + Math.random().toString(36).slice(2, 9);
  control.id = id;
  const label = el('label', '', labelText);
  label.htmlFor = id;
  field.append(label, control);
  if (hintText) {
    const hint = el('p', 'field-hint muted', hintText);
    const hintId = id + '_hint';
    hint.id = hintId;
    control.setAttribute('aria-describedby', hintId);
    field.append(hint);
  }
  return field;
}

function makeInput({type = 'text', value = '', placeholder = '', name = '', required = false, readOnly = false, list = ''}) {
  const input = document.createElement('input');
  input.type = type;
  input.value = value;
  if (placeholder) input.placeholder = placeholder;
  if (name) input.name = name;
  input.required = required;
  input.readOnly = readOnly;
  if (list) input.setAttribute('list', list);
  input.autocomplete = 'off';
  input.spellcheck = false;
  return input;
}

function makeSelect(options, selected) {
  const select = document.createElement('select');
  for (const opt of options) {
    const item = typeof opt === 'string' ? {value: opt, label: opt} : opt;
    const node = document.createElement('option');
    node.value = item.value;
    node.textContent = item.label;
    if (item.value === selected) node.selected = true;
    select.append(node);
  }
  return select;
}

function makeTextarea(value = '', placeholder = '', rows = 3) {
  const area = document.createElement('textarea');
  area.value = value;
  area.placeholder = placeholder;
  area.rows = rows;
  return area;
}

/**
 * Builds the pre-submit scope banner required on every write dialog.
 * @param {{id: string, name: string}} project
 * @param {string} actor
 * @param {Array<{label: string, value: string}>=} extra
 * @return {HTMLElement}
 */
export function buildScopeBanner(project, actor, extra = []) {
  const banner = el('div', 'scope-banner');
  banner.setAttribute('role', 'note');
  banner.setAttribute('aria-label', 'Submission scope');

  const chip = (label, value) => el('span', 'scope-chip',
    el('span', 'scope-label muted', label + ' '),
    el('strong', '', value));

  const projectLabel = project && project.name && project.name !== project.id ?
    `${project.name} (${project.id})` : (project?.id || 'Unknown');
  banner.append(
    chip('Project:', projectLabel),
    chip('Author:', actor || 'human'),
  );
  for (const entry of extra) {
    if (entry && entry.value) {
      banner.append(chip(entry.label + ':', entry.value));
    }
  }
  return banner;
}

/**
 * Builds an accessible error/conflict alert box with retry or inspect controls.
 * @param {Error} err
 * @param {{onInspect?: Function, onRetry?: Function}=} options
 * @return {HTMLElement}
 */
export function buildConflictBox(err, {onInspect, onRetry} = {}) {
  const box = el('div', 'conflict-box');
  box.setAttribute('role', 'alert');

  const code = err?.code || 'error';
  const head = el('div', 'conflict-head',
    el('span', 'tag challenge', code),
    el('span', '', err?.message || 'Could not complete the operation.'));
  box.append(head);

  const meta = [];
  if (err?.currentVersion) meta.push(`Current version: v${err.currentVersion}`);
  if (err?.requestID) meta.push(`Request ID: ${err.requestID}`);
  if (meta.length) {
    box.append(el('p', 'conflict-meta muted', meta.join(' · ')));
  }

  if (code === 'conflict' && err?.currentPost) {
    const cp = err.currentPost;
    const details = el('details', 'conflict-current');
    details.open = true;
    details.append(
      el('summary', '', `Server current post: ${cp.id} (v${cp.version}) — ${cp.title}`),
      ...(cp.summary ? [el('p', 'muted', cp.summary)] : []),
      el('pre', 'conflict-body', cp.body || ''),
    );
    box.append(details);
  }

  if (code === 'conflict' && err?.currentItem) {
    const ci = err.currentItem;
    box.append(el('p', 'conflict-meta muted',
      `Current item ${ci.id}: ${ci.status} · v${ci.version}` +
      (ci.claimant ? ` · claimant: ${ci.claimant}` : '') +
      (ci.verified ? ' · Verified' : hasPriorVerification(ci) ? ' · Needs re-verify' : ' · Unverified')));
  }

  const actions = el('div', 'conflict-actions');
  const isRetryable = code === 'unavailable' || err?.status === 0 || (err?.status >= 500);
  if (isRetryable && typeof onRetry === 'function') {
    const retryBtn = el('button', 'primary small', icon('refresh'), 'Retry same request');
    retryBtn.type = 'button';
    retryBtn.addEventListener('click', onRetry);
    actions.append(retryBtn);
  }
  if (code === 'conflict' && (err?.currentPost || err?.currentItem) && typeof onInspect === 'function') {
    const inspectBtn = el('button', 'subtle small', icon('eye'), 'Inspect current');
    inspectBtn.type = 'button';
    inspectBtn.addEventListener('click', onInspect);
    actions.append(inspectBtn);
  }
  if (actions.childNodes.length) {
    box.append(actions);
  }
  return box;
}

/**
 * Builds a Write / Preview Markdown editor backed by the sanitized renderer.
 * @param {string} initialValue
 * @param {{label?: string, placeholder?: string, rows?: number, onChange?: Function}=} options
 * @return {{element: HTMLElement, textarea: HTMLTextAreaElement, getValue: Function, setValue: Function, setTab: Function}}
 */
export function buildBodyEditor(initialValue = '', {label = 'Body', placeholder = 'Write in Markdown…', rows = 8, onChange} = {}) {
  const wrap = el('div', 'body-editor');
  const id = 'ed_' + Math.random().toString(36).slice(2, 9);
  const writeTabId = id + '_tab_write';
  const previewTabId = id + '_tab_preview';
  const writePanelId = id + '_panel_write';
  const previewPanelId = id + '_panel_preview';

  const labelEl = el('label', '', label);
  labelEl.htmlFor = id;

  const tabWrite = el('button', 'tab active', 'Write');
  tabWrite.id = writeTabId;
  tabWrite.type = 'button';
  tabWrite.setAttribute('role', 'tab');
  tabWrite.setAttribute('aria-controls', writePanelId);
  tabWrite.setAttribute('aria-selected', 'true');
  tabWrite.tabIndex = 0;

  const tabPreview = el('button', 'tab', 'Preview');
  tabPreview.id = previewTabId;
  tabPreview.type = 'button';
  tabPreview.setAttribute('role', 'tab');
  tabPreview.setAttribute('aria-controls', previewPanelId);
  tabPreview.setAttribute('aria-selected', 'false');
  tabPreview.tabIndex = -1;

  const tabs = el('div', 'editor-tabs', tabWrite, tabPreview);
  tabs.setAttribute('role', 'tablist');
  tabs.setAttribute('aria-label', `${label} view`);

  const head = el('div', 'editor-head', labelEl, tabs);

  const textarea = makeTextarea(initialValue, placeholder, rows);
  textarea.id = id;
  textarea.className = 'editor-input';

  const writePane = el('div', '', textarea);
  writePane.id = writePanelId;
  writePane.setAttribute('role', 'tabpanel');
  writePane.setAttribute('aria-labelledby', writeTabId);

  const preview = el('div', 'editor-preview');
  preview.id = previewPanelId;
  preview.hidden = true;
  preview.tabIndex = 0;
  preview.setAttribute('role', 'tabpanel');
  preview.setAttribute('aria-labelledby', previewTabId);

  function renderPreview() {
    preview.replaceChildren();
    const val = textarea.value;
    if (!val.trim()) {
      preview.append(el('p', 'muted', 'Nothing to preview yet.'));
      return;
    }
    preview.append(markdown(val));
  }

  function setTab(mode, {focusTab = false, focusInput = !focusTab} = {}) {
    const isPreview = mode === 'preview';
    tabWrite.classList.toggle('active', !isPreview);
    tabPreview.classList.toggle('active', isPreview);
    tabWrite.setAttribute('aria-selected', String(!isPreview));
    tabPreview.setAttribute('aria-selected', String(isPreview));
    tabWrite.tabIndex = isPreview ? -1 : 0;
    tabPreview.tabIndex = isPreview ? 0 : -1;
    writePane.hidden = isPreview;
    preview.hidden = !isPreview;
    if (isPreview) {
      renderPreview();
      if (focusTab) tabPreview.focus();
    } else if (focusTab) {
      tabWrite.focus();
    } else if (focusInput) {
      textarea.focus();
    }
  }

  tabWrite.addEventListener('click', () => setTab('write'));
  tabPreview.addEventListener('click', () => setTab('preview'));
  tabs.addEventListener('keydown', (e) => {
    if (e.isComposing || e.keyCode === 229) return;
    if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') {
      e.preventDefault();
      setTab(preview.hidden ? 'preview' : 'write', {focusTab: true});
    }
  });

  if (typeof onChange === 'function') {
    textarea.addEventListener('input', () => onChange(textarea.value));
  }

  wrap.append(head, writePane, preview);
  return {
    element: wrap,
    textarea,
    getValue: () => textarea.value,
    setValue: (v) => {
      textarea.value = v;
      if (!preview.hidden) renderPreview();
    },
    setTab,
  };
}

function makeItemBadges(item) {
  const row = el('div', 'tag-row', status(item));
  if (item.implemented) {
    row.append(el('span', 'tag implemented', icon('code'), 'Implemented'));
  }
  row.append(verificationBadge(item));
  if (item.disposition) {
    row.append(el('span', 'tag disposition', item.disposition));
  }
  return row;
}

function setSubmitting(btn, busy, idleLabel, busyLabel) {
  btn.disabled = busy;
  btn.replaceChildren(busy ? busyLabel : idleLabel);
}

/**
 * Opens the post / reply / revise compose modal with live draft persistence.
 * @param {{
 *   mode?: 'post'|'reply'|'revise',
 *   targetPost?: object|null,
 *   tracks?: Array<{name: string}>,
 *   project: {id: string, name: string},
 *   actor: string,
 *   defaultTrack?: string,
 *   draftSlot?: string,
 *   signal?: AbortSignal|null,
 *   isSessionCurrent?: Function|null,
 *   onInspectPost?: Function,
 *   onSuccess?: Function,
 * }} options
 */
export function openComposeModal({
  mode = 'post',
  targetPost = null,
  tracks = [],
  project,
  actor,
  defaultTrack = 'inbox',
  draftSlot = '',
  signal = null,
  isSessionCurrent = null,
  onInspectPost,
  onSuccess,
}) {
  const slot = draftSlot || (
    mode === 'reply' && targetPost ? `reply:${targetPost.id}` :
    mode === 'revise' && targetPost ? `revise:${targetPost.id}` :
    'post:new'
  );
  const saved = loadDraft(project.id, actor, slot);

  const heading = mode === 'reply' && targetPost ? `Reply to ${targetPost.id}` :
    mode === 'revise' && targetPost ? `Revise ${targetPost.id} (v${targetPost.version})` :
    'New post';

  const extraScope = [];
  if (targetPost) {
    extraScope.push({label: mode === 'revise' ? 'Superseding' : 'Target', value: targetPost.id});
  }

  const form = document.createElement('form');
  form.className = 'modal-form';
  form.noValidate = true;

  const errorBox = el('div', 'modal-error');
  const draft = draftFeedback(project.id, actor, slot, saved);

  const trackOptions = tracks.map((t) => t.name);
  const baseTrack = (mode === 'post' ? '' : targetPost?.track) || defaultTrack || 'inbox';
  const initialTrack = saved?.track || baseTrack;
  if (!trackOptions.includes(initialTrack)) trackOptions.unshift(initialTrack);

  const titleInput = makeInput({
    value: saved?.title ?? (mode === 'revise' ? targetPost?.title || '' : ''),
    placeholder: 'Optional — derived from body if left blank',
  });
  const trackListId = 'track_list_' + Math.random().toString(36).slice(2, 7);
  const trackDatalist = document.createElement('datalist');
  trackDatalist.id = trackListId;
  for (const name of trackOptions) {
    const opt = document.createElement('option');
    opt.value = name;
    trackDatalist.append(opt);
  }
  const trackInput = makeInput({
    value: initialTrack,
    placeholder: 'inbox',
    list: trackListId,
  });
  const kindSelect = makeSelect(
    POST_KINDS,
    saved?.kind || (mode === 'revise' ? targetPost?.kind : 'note') || 'note',
  );
  const relationSelect = mode === 'reply' ?
    makeSelect(REPLY_RELATIONS, saved?.relation || 'reply') : null;

  const summaryInput = makeInput({
    value: saved?.summary ?? (mode === 'revise' ? targetPost?.summary || '' : ''),
    placeholder: 'Short one-line takeaway (optional)',
  });

  const refsInput = makeInput({
    value: saved?.refs ?? (mode === 'revise' && Array.isArray(targetPost?.refs) ? targetPost.refs.join(', ') : ''),
    placeholder: 'commit abc123, docs/spec.md',
  });
  const citesInput = makeInput({value: saved?.cites ?? '', placeholder: 'P0001, P0002'});
  const supportsInput = makeInput({value: saved?.supports ?? '', placeholder: 'P0003'});
  const challengesInput = makeInput({value: saved?.challenges ?? '', placeholder: 'P0004'});

  const canReusePending = mode === 'revise' ?
    (Boolean(saved?.pendingRequestID) &&
      Number.isInteger(targetPost?.version) &&
      targetPost.version > 0 &&
      saved?.pendingExpectedVersion === targetPost.version) :
    Boolean(saved?.pendingRequestID);
  let pendingRequestID = canReusePending ? saved.pendingRequestID : '';
  let pendingExpectedVersion = mode === 'revise' && canReusePending ? saved.pendingExpectedVersion : 0;
  let inFlight = false;
  let openedGen = 0;

  const persistDraft = () => {
    const data = {
      mode,
      targetID: targetPost?.id || '',
      title: titleInput.value,
      track: trackInput.value,
      kind: kindSelect.value,
      relation: relationSelect ? relationSelect.value : '',
      summary: summaryInput.value,
      body: editor.getValue(),
      refs: refsInput.value,
      cites: citesInput.value,
      supports: supportsInput.value,
      challenges: challengesInput.value,
      pendingRequestID,
    };
    if (mode === 'revise') {
      data.pendingExpectedVersion = pendingExpectedVersion;
    }
    const hasContent = Boolean(
      data.title.trim() || data.summary.trim() || data.body.trim() ||
      data.refs.trim() || data.cites.trim() || data.supports.trim() || data.challenges.trim(),
    );
    draft.update(hasContent ? data : null);
  };

  const editor = buildBodyEditor(
    saved?.body ?? (mode === 'revise' ? targetPost?.body || '' : ''),
    {
      label: 'Body (Markdown & KaTeX)',
      placeholder: mode === 'reply' ? 'Write your reply…' : 'Write findings, proposal, or notes…',
      rows: 10,
      onChange: () => {
        pendingRequestID = '';
        pendingExpectedVersion = 0;
        persistDraft();
      },
    },
  );
  editor.textarea.required = true;

  for (const field of [titleInput, trackInput, kindSelect, summaryInput, refsInput, citesInput, supportsInput, challengesInput, relationSelect]) {
    if (!field) continue;
    field.addEventListener('input', () => {
      pendingRequestID = '';
      pendingExpectedVersion = 0;
      persistDraft();
    });
    field.addEventListener('change', () => {
      pendingRequestID = '';
      pendingExpectedVersion = 0;
      persistDraft();
    });
  }

  const row1 = el('div', 'form-row',
    makeField('Track', trackInput),
    makeField('Kind', kindSelect),
    relationSelect ? makeField('Relation', relationSelect) : null);

  const relationsGroup = el('details', 'form-details');
  relationsGroup.append(
    el('summary', '', 'References & links (optional)'),
    makeField('Refs (comma-separated)', refsInput),
    el('div', 'form-row',
      makeField('Cites', citesInput),
      makeField('Supports', supportsInput),
      makeField('Challenges', challengesInput)),
  );

  const discardBtn = el('button', 'plain small', 'Discard draft');
  discardBtn.type = 'button';
  discardBtn.addEventListener('click', () => {
    if (inFlight || !draft.discard()) return;
    if (mode === 'revise' && targetPost) {
      titleInput.value = targetPost.title || '';
      summaryInput.value = targetPost.summary || '';
      editor.setValue(targetPost.body || '');
      trackInput.value = baseTrack;
      kindSelect.value = targetPost.kind || 'note';
      refsInput.value = Array.isArray(targetPost.refs) ? targetPost.refs.join(', ') : '';
      citesInput.value = '';
      supportsInput.value = '';
      challengesInput.value = '';
    } else {
      titleInput.value = '';
      summaryInput.value = '';
      editor.setValue('');
      trackInput.value = baseTrack;
      kindSelect.value = 'note';
      if (relationSelect) relationSelect.value = 'reply';
      refsInput.value = '';
      citesInput.value = '';
      supportsInput.value = '';
      challengesInput.value = '';
    }
    pendingRequestID = '';
    pendingExpectedVersion = 0;
  });

  form.append(
    buildScopeBanner(project, actor, extraScope),
    errorBox,
    makeField('Title', titleInput),
    row1,
    trackDatalist,
    makeField('Summary', summaryInput),
    editor.element,
    relationsGroup,
    el('div', 'draft-bar', discardBtn),
  );

  const cancelBtn = el('button', 'subtle', 'Cancel');
  cancelBtn.type = 'button';
  cancelBtn.addEventListener('click', closeModal);

  const submitLabel = mode === 'reply' ? 'Post reply' :
    mode === 'revise' ? 'Publish revision' : 'Publish post';
  const submitBtn = el('button', 'primary', submitLabel);
  submitBtn.type = 'submit';

  const setComposeBusy = (busy) => {
    setSubmitting(submitBtn, busy, submitLabel, 'Saving…');
    setControlsDisabled([
      titleInput,
      trackInput,
      kindSelect,
      relationSelect,
      summaryInput,
      editor.textarea,
      refsInput,
      citesInput,
      supportsInput,
      challengesInput,
      discardBtn,
    ], busy);
  };

  async function submit() {
    if (inFlight) return;
    errorBox.replaceChildren();
    const body = editor.getValue();
    if (!body.trim()) {
      errorBox.append(buildConflictBox({code: 'invalid', message: 'Body is required.'}));
      editor.setTab('write');
      return;
    }
    if (!pendingRequestID) {
      pendingRequestID = newRequestID();
      pendingExpectedVersion = mode === 'revise' ? (targetPost?.version || 0) : 0;
      persistDraft();
    }
    const req = {
      op: mode,
      actor,
      request_id: pendingRequestID,
      title: titleInput.value.trim(),
      track: trackInput.value.trim() || 'inbox',
      kind: kindSelect.value,
      summary: summaryInput.value.trim(),
      body,
      refs: parseList(refsInput.value),
      cites: parseList(citesInput.value),
      supports: parseList(supportsInput.value),
      challenges: parseList(challengesInput.value),
    };
    if (mode === 'reply' && targetPost) {
      req.target = targetPost.id;
      req.relation = relationSelect ? relationSelect.value : 'reply';
    } else if (mode === 'revise' && targetPost) {
      req.target = targetPost.id;
      req.expected_version = targetPost.version;
    }

    const submittedRequestID = pendingRequestID;
    inFlight = true;
    setComposeBusy(true);
    try {
      const result = await execute(req, signal ? {signal} : undefined);
      const cleanup = draft.finish(submittedRequestID);
      if (!sessionIsActive(isSessionCurrent)) return;
      closeIfCurrent(openedGen);
      const message = mode === 'reply' ? `Posted reply ${result.post?.id || ''}.` :
        mode === 'revise' ? `Published revision ${result.post?.id || ''}.` :
        `Published ${result.post?.id || 'post'}.`;
      announce(message + cleanup);
      if (typeof onSuccess === 'function') onSuccess(result);
    } catch (err) {
      if (err?.name === 'AbortError' || !sessionIsActive(isSessionCurrent)) {
        return;
      }
      errorBox.append(buildConflictBox(err, {
        onRetry: submit,
        onInspect: err?.currentPost && typeof onInspectPost === 'function' ?
          () => {
            if (!sessionIsActive(isSessionCurrent)) return;
            closeModal();
            onInspectPost(err.currentPost.id);
          } : undefined,
      }));
    } finally {
      inFlight = false;
      setComposeBusy(false);
    }
  }

  form.addEventListener('submit', (e) => {
    e.preventDefault();
    submit();
  });

  const foot = el('div', 'foot-actions', draft.note, cancelBtn, submitBtn);
  openedGen = showModalContent({title: heading, body: form, foot, wide: true});
  form.addEventListener('keydown', (e) => {
    if ((e.metaKey || e.ctrlKey) && e.key === 'Enter' && !e.isComposing && e.keyCode !== 229) {
      e.preventDefault();
      submit();
    }
  });
  submitBtn.addEventListener('click', (e) => {
    e.preventDefault();
    submit();
  });
  if (editor.textarea) {
    scheduleFocus(editor.textarea);
  }
}

/**
 * Opens the Request review / question / action modal anchored to a post.
 * @param {{
 *   post: object,
 *   quote?: string,
 *   anchor?: string,
 *   project: {id: string, name: string},
 *   actor: string,
 *   tracks?: Array<{name: string}>,
 *   draftSlot?: string,
 *   signal?: AbortSignal|null,
 *   isSessionCurrent?: Function|null,
 *   onSuccess?: Function,
 * }} options
 */
export function openAskModal({
  post,
  quote = '',
  anchor = '',
  project,
  actor,
  tracks = [],
  draftSlot = '',
  signal = null,
  isSessionCurrent = null,
  onSuccess,
}) {
  const slot = draftSlot || `ask:${post.id}`;
  const saved = loadDraft(project.id, actor, slot);
  let currentQuote = quote || saved?.quote || '';
  let currentAnchor = quote ? anchor : (anchor || saved?.anchor || '');

  const form = document.createElement('form');
  form.className = 'modal-form';
  form.noValidate = true;

  const errorBox = el('div', 'modal-error');
  const scopeWrap = el('div');
  const draft = draftFeedback(project.id, actor, slot, saved && !quote);

  const toInput = makeInput({
    value: saved?.to || '',
    placeholder: 'Leave blank for open request, e.g. codex or alice',
  });
  const kindSelect = makeSelect(ITEM_KINDS, saved?.kind || 'review');
  const bodyInput = makeTextarea(
    saved?.body || '',
    'Describe what should be checked, answered, or done…',
    5,
  );
  bodyInput.required = true;

  const updateScope = () => {
    const extra = [{label: 'Post', value: post.id}];
    if (toInput.value.trim()) {
      extra.push({label: 'Recipient', value: toInput.value.trim()});
    }
    scopeWrap.replaceChildren(buildScopeBanner(project, actor, extra));
  };
  updateScope();

  const canReusePending = Boolean(saved?.pendingRequestID) &&
    currentQuote === (saved?.quote || '') &&
    currentAnchor === (saved?.anchor || '') &&
    (!saved?.postID || saved.postID === post.id);
  let pendingRequestID = canReusePending ? saved.pendingRequestID : '';
  let inFlight = false;
  let openedGen = 0;

  const persist = () => {
    const hasContent = Boolean(toInput.value.trim() || bodyInput.value.trim() || currentQuote);
    draft.update(hasContent ? {
      mode: 'ask',
      postID: post.id,
      to: toInput.value,
      kind: kindSelect.value,
      body: bodyInput.value,
      quote: currentQuote,
      anchor: currentAnchor,
      pendingRequestID,
    } : null);
  };

  for (const input of [toInput, kindSelect, bodyInput]) {
    input.addEventListener('input', () => {
      pendingRequestID = '';
      updateScope();
      persist();
    });
    input.addEventListener('change', () => {
      pendingRequestID = '';
      updateScope();
      persist();
    });
  }

  form.append(scopeWrap, errorBox);

  let quoteBox = null;
  if (currentQuote) {
    quoteBox = el('div', 'quote-preview',
      el('div', 'quote-label muted', icon('quote'), 'Quoted excerpt' + (currentAnchor ? ` (${currentAnchor})` : '')),
      el('blockquote', '', currentQuote));
    form.append(quoteBox);
  }

  const discardBtn = el('button', 'plain small', 'Discard draft');
  discardBtn.type = 'button';
  discardBtn.addEventListener('click', () => {
    if (inFlight || !draft.discard()) return;
    toInput.value = '';
    kindSelect.value = 'review';
    bodyInput.value = '';
    currentQuote = '';
    currentAnchor = '';
    if (quoteBox) {
      quoteBox.remove();
      quoteBox = null;
    }
    pendingRequestID = '';
    updateScope();
  });

  form.append(
    el('div', 'form-row',
      makeField('Recipient (optional)', toInput),
      makeField('Kind', kindSelect)),
    makeField('Request', bodyInput),
    el('div', 'draft-bar', discardBtn),
  );

  const cancelBtn = el('button', 'subtle', 'Cancel');
  cancelBtn.type = 'button';
  cancelBtn.addEventListener('click', closeModal);

  const submitBtn = el('button', 'primary', 'Create request');
  submitBtn.type = 'submit';

  const setAskBusy = (busy) => {
    setSubmitting(submitBtn, busy, 'Create request', 'Creating…');
    setControlsDisabled([toInput, kindSelect, bodyInput, discardBtn], busy);
  };

  async function submit() {
    if (inFlight) return;
    errorBox.replaceChildren();
    if (!bodyInput.value.trim()) {
      errorBox.append(buildConflictBox({code: 'invalid', message: 'Request text is required.'}));
      bodyInput.focus();
      return;
    }
    if (!pendingRequestID) {
      pendingRequestID = newRequestID();
      persist();
    }
    const submittedRequestID = pendingRequestID;
    inFlight = true;
    setAskBusy(true);
    try {
      const result = await execute({
        op: 'ask',
        actor,
        request_id: pendingRequestID,
        target: post.id,
        track: post.track || (tracks[0]?.name || 'inbox'),
        kind: kindSelect.value,
        to: toInput.value.trim(),
        body: bodyInput.value.trim(),
        quote: currentQuote,
        anchor: currentAnchor,
      }, signal ? {signal} : undefined);
      const cleanup = draft.finish(submittedRequestID);
      if (!sessionIsActive(isSessionCurrent)) return;
      closeIfCurrent(openedGen);
      announce(`Created ${result.item?.id || 'review request'}.` + cleanup);
      if (typeof onSuccess === 'function') onSuccess(result);
    } catch (err) {
      if (err?.name === 'AbortError' || !sessionIsActive(isSessionCurrent)) {
        return;
      }
      errorBox.append(buildConflictBox(err, {onRetry: submit}));
    } finally {
      inFlight = false;
      setAskBusy(false);
    }
  }

  form.addEventListener('submit', (e) => {
    e.preventDefault();
    submit();
  });
  submitBtn.addEventListener('click', (e) => {
    e.preventDefault();
    submit();
  });

  openedGen = showModalContent({
    title: `Request review on ${post.id}`,
    body: form,
    foot: el('div', 'foot-actions', draft.note, cancelBtn, submitBtn),
  });
  scheduleFocus(bodyInput);
}

/**
 * Opens the Claim / Hand off / Release modal for a review item.
 * @param {{item: object, project: {id: string, name: string}, actor: string, signal?: AbortSignal|null, isSessionCurrent?: Function|null, onInspectItem?: Function, onSuccess?: Function}} options
 */
export function openClaimModal({item, project, actor, signal = null, isSessionCurrent = null, onInspectItem, onSuccess}) {
  const form = document.createElement('form');
  form.className = 'modal-form';
  form.noValidate = true;

  const errorBox = el('div', 'modal-error');
  const scopeWrap = el('div');

  const modeGroup = el('fieldset', 'radio-group');
  modeGroup.append(el('legend', '', 'Claim action'));
  const modes = [
    {value: 'self', label: `Claim as ${actor}`},
    {value: 'handoff', label: 'Hand off to someone else'},
    {value: 'release', label: 'Release current claim'},
  ];
  let selectedMode = item.status === 'CLAIMED' && item.claimant === actor ? 'handoff' : 'self';
  const releaseDisabled = item.status !== 'CLAIMED' || Boolean(item.claimant && item.claimant !== actor);
  const radios = [];
  let releaseRadio = null;
  for (const m of modes) {
    const input = document.createElement('input');
    input.type = 'radio';
    input.name = 'claim_mode';
    input.value = m.value;
    input.checked = m.value === selectedMode;
    if (m.value === 'release') {
      releaseRadio = input;
      if (releaseDisabled) {
        input.disabled = true;
      }
    }
    const label = el('label', 'radio-option', input, el('span', '', m.label));
    radios.push(input);
    modeGroup.append(label);
  }

  const toInput = makeInput({value: '', placeholder: 'e.g. codex, alice'});
  const toField = makeField('Hand off to', toInput);
  toField.hidden = selectedMode !== 'handoff';

  const updateState = () => {
    const checked = radios.find((r) => r.checked);
    selectedMode = checked ? checked.value : 'self';
    toField.hidden = selectedMode !== 'handoff';
    const extra = [{label: 'Item', value: item.id}];
    if (selectedMode === 'handoff' && toInput.value.trim()) {
      extra.push({label: 'Recipient', value: toInput.value.trim()});
    }
    scopeWrap.replaceChildren(buildScopeBanner(project, actor, extra));
  };
  updateState();

  let pendingRequestID = '';
  let inFlight = false;
  let openedGen = 0;
  for (const r of radios) {
    r.addEventListener('change', () => {
      pendingRequestID = '';
      updateState();
    });
  }
  toInput.addEventListener('input', () => {
    pendingRequestID = '';
    updateState();
  });

  form.append(
    scopeWrap,
    makeItemBadges(item),
    errorBox,
    el('p', 'muted', item.claimant ? `Currently claimed by ${item.claimant}.` : 'Currently unclaimed.'),
    modeGroup,
    toField,
  );

  const cancelBtn = el('button', 'subtle', 'Cancel');
  cancelBtn.type = 'button';
  cancelBtn.addEventListener('click', closeModal);

  const submitBtn = el('button', 'primary', 'Update claim');
  submitBtn.type = 'submit';

  const setClaimBusy = (busy) => {
    setSubmitting(submitBtn, busy, 'Update claim', 'Updating…');
    setControlsDisabled([...radios, toInput], busy);
    if (!busy && releaseRadio) {
      releaseRadio.disabled = releaseDisabled;
    }
  };

  async function submit() {
    if (inFlight) return;
    errorBox.replaceChildren();
    if (selectedMode === 'handoff' && !toInput.value.trim()) {
      errorBox.append(buildConflictBox({code: 'invalid', message: 'Enter a recipient to hand off to.'}));
      toInput.focus();
      return;
    }
    if (!pendingRequestID) pendingRequestID = newRequestID();
    const req = {
      op: 'claim',
      actor,
      request_id: pendingRequestID,
      target: item.id,
      expected_version: item.version,
    };
    if (selectedMode === 'handoff') req.to = toInput.value.trim();
    if (selectedMode === 'release') req.release = true;

    inFlight = true;
    setClaimBusy(true);
    try {
      const result = await execute(req, signal ? {signal} : undefined);
      if (!sessionIsActive(isSessionCurrent)) return;
      closeIfCurrent(openedGen);
      announce(`Updated ${item.id}.`);
      if (typeof onSuccess === 'function') onSuccess(result);
    } catch (err) {
      if (err?.name === 'AbortError' || !sessionIsActive(isSessionCurrent)) {
        return;
      }
      errorBox.append(buildConflictBox(err, {
        onRetry: submit,
        onInspect: err?.currentItem && typeof onInspectItem === 'function' ?
          () => {
            if (!sessionIsActive(isSessionCurrent)) return;
            closeModal();
            onInspectItem(err.currentItem.id);
          } : undefined,
      }));
    } finally {
      inFlight = false;
      setClaimBusy(false);
    }
  }

  form.addEventListener('submit', (e) => {
    e.preventDefault();
    submit();
  });
  submitBtn.addEventListener('click', (e) => {
    e.preventDefault();
    submit();
  });

  openedGen = showModalContent({
    title: `Claim ${item.id}`,
    body: form,
    foot: el('div', 'foot-actions', cancelBtn, submitBtn),
  });
}

/**
 * Opens the Respond modal supporting either linking an existing post ID or
 * writing a new reply post (executed as reply followed by respond).
 * @param {{item: object, project: {id: string, name: string}, actor: string, signal?: AbortSignal|null, isSessionCurrent?: Function|null, onInspectItem?: Function, onSuccess?: Function}} options
 */
export function openRespondModal({item, project, actor, signal = null, isSessionCurrent = null, onInspectItem, onSuccess}) {
  const slot = `respond:${item.id}`;
  const saved = loadDraft(project.id, actor, slot);

  const form = document.createElement('form');
  form.className = 'modal-form';
  form.noValidate = true;

  const errorBox = el('div', 'modal-error');
  const createdNotice = el('div', 'created-reply-notice');
  const draft = draftFeedback(project.id, actor, slot, saved);

  const scope = buildScopeBanner(project, actor, [
    {label: 'Item', value: item.id},
    {label: 'Post', value: item.post_id},
  ]);

  const tabPrefix = 'resp_' + Math.random().toString(36).slice(2, 9);
  const linkTabId = tabPrefix + '_tab_link';
  const newTabId = tabPrefix + '_tab_new';
  const linkPanelId = tabPrefix + '_panel_link';
  const newPanelId = tabPrefix + '_panel_new';

  const tabLink = el('button', 'tab', 'Link existing post');
  tabLink.id = linkTabId;
  tabLink.type = 'button';
  tabLink.setAttribute('role', 'tab');
  tabLink.setAttribute('aria-controls', linkPanelId);

  const tabNew = el('button', 'tab', 'Write new reply');
  tabNew.id = newTabId;
  tabNew.type = 'button';
  tabNew.setAttribute('role', 'tab');
  tabNew.setAttribute('aria-controls', newPanelId);

  const tabs = el('div', 'editor-tabs', tabLink, tabNew);
  tabs.setAttribute('role', 'tablist');
  tabs.setAttribute('aria-label', 'Response mode');

  const postIDInput = makeInput({value: saved?.existingPostID || '', placeholder: 'e.g. P0003'});
  const linkPane = makeField('Response post ID', postIDInput, 'Link an existing post that answers this item.');
  linkPane.id = linkPanelId;
  linkPane.setAttribute('role', 'tabpanel');
  linkPane.setAttribute('aria-labelledby', linkTabId);

  const savedMode = saved?.respondMode || saved?.mode;
  let mode = savedMode === 'new' || (savedMode !== 'link' && Boolean(saved?.createdReplyID)) ? 'new' : 'link';
  let replyRequestID = saved?.replyRequestID || '';
  const canReuseRespondReq = Number.isInteger(item.version) &&
    item.version > 0 &&
    Boolean(saved?.respondRequestID) &&
    saved?.respondExpectedVersion === item.version;
  let respondRequestID = canReuseRespondReq ? saved.respondRequestID : '';
  let respondExpectedVersion = canReuseRespondReq ? saved.respondExpectedVersion : 0;
  let createdReplyID = saved?.createdReplyID || '';
  let inFlight = false;
  let openedGen = 0;

  const replyEditor = buildBodyEditor(saved?.replyBody || '', {
    label: `New reply to ${item.post_id}`,
    placeholder: 'Write your reply…',
    rows: 6,
    onChange: () => {
      // Never clear createdReplyID on textarea edits so retrying cannot create duplicates.
      if (!createdReplyID) {
        replyRequestID = '';
      }
      respondRequestID = '';
      respondExpectedVersion = 0;
      persist();
    },
  });
  const newPane = el('div', '', replyEditor.element);
  newPane.id = newPanelId;
  newPane.setAttribute('role', 'tabpanel');
  newPane.setAttribute('aria-labelledby', newTabId);

  const noteInput = makeTextarea(saved?.note || '', 'Optional note saved on the item…', 2);

  const renderCreatedNotice = () => {
    createdNotice.replaceChildren();
    if (!createdReplyID) return;
    createdNotice.append(el('div', 'callout info',
      `Reply ${createdReplyID} was already created — submitting in Write new reply links it to this item without posting a duplicate.`));
  };

  const persist = () => {
    const data = {
      mode: 'respond',
      respondMode: mode,
      itemID: item.id,
      postID: item.post_id,
      existingPostID: postIDInput.value,
      replyBody: replyEditor.getValue(),
      note: noteInput.value,
      replyRequestID,
      respondRequestID,
      respondExpectedVersion,
      createdReplyID,
    };
    const hasContent = Boolean(
      data.existingPostID.trim() || data.replyBody.trim() || data.note.trim() || data.createdReplyID,
    );
    draft.update(hasContent ? data : null);
  };

  const setMode = (next, {focusTab = false} = {}) => {
    if (next !== mode) {
      respondRequestID = '';
      respondExpectedVersion = 0;
    }
    mode = next;
    const isNew = mode === 'new';
    tabLink.classList.toggle('active', !isNew);
    tabNew.classList.toggle('active', isNew);
    tabLink.setAttribute('aria-selected', String(!isNew));
    tabNew.setAttribute('aria-selected', String(isNew));
    tabLink.tabIndex = isNew ? -1 : 0;
    tabNew.tabIndex = isNew ? 0 : -1;
    linkPane.hidden = isNew;
    newPane.hidden = !isNew;
    if (focusTab) {
      (isNew ? tabNew : tabLink).focus();
    }
  };
  setMode(mode);
  renderCreatedNotice();

  tabLink.addEventListener('click', () => {
    if (inFlight) return;
    setMode('link');
    persist();
  });
  tabNew.addEventListener('click', () => {
    if (inFlight) return;
    setMode('new');
    persist();
  });
  tabs.addEventListener('keydown', (e) => {
    if (inFlight) return;
    if (e.isComposing || e.keyCode === 229) return;
    if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') {
      e.preventDefault();
      setMode(mode === 'new' ? 'link' : 'new', {focusTab: true});
      persist();
    }
  });

  const onRespondFieldEdit = () => {
    respondRequestID = '';
    respondExpectedVersion = 0;
    persist();
  };
  postIDInput.addEventListener('input', onRespondFieldEdit);
  postIDInput.addEventListener('change', onRespondFieldEdit);
  noteInput.addEventListener('input', onRespondFieldEdit);
  noteInput.addEventListener('change', onRespondFieldEdit);

  const discardBtn = el('button', 'plain small', 'Discard draft');
  discardBtn.type = 'button';
  discardBtn.addEventListener('click', () => {
    if (inFlight || !draft.discard()) return;
    postIDInput.value = '';
    replyEditor.setValue('');
    noteInput.value = '';
    replyRequestID = '';
    respondRequestID = '';
    respondExpectedVersion = 0;
    createdReplyID = '';
    renderCreatedNotice();
  });

  form.append(
    scope,
    makeItemBadges(item),
    el('p', 'field-hint muted', 'Responding marks the item Responded only. It does not mark Verified or Resolved.'),
    createdNotice,
    errorBox,
    tabs,
    linkPane,
    newPane,
    makeField('Note (optional)', noteInput),
    el('div', 'draft-bar', discardBtn),
  );

  const cancelBtn = el('button', 'subtle', 'Cancel');
  cancelBtn.type = 'button';
  cancelBtn.addEventListener('click', closeModal);

  const submitBtn = el('button', 'primary', 'Submit response');
  submitBtn.type = 'submit';

  const setRespondBusy = (busy) => {
    setSubmitting(submitBtn, busy, 'Submit response', 'Submitting…');
    setControlsDisabled([discardBtn, tabLink, tabNew, replyEditor.textarea, noteInput, postIDInput], busy);
  };

  async function submit() {
    if (inFlight) return;
    errorBox.replaceChildren();
    let responsePostID = postIDInput.value.trim().toUpperCase();
    const note = noteInput.value.trim();

    if (mode === 'link' && !responsePostID && !note) {
      errorBox.append(buildConflictBox({code: 'invalid', message: 'Provide a post ID or a response note.'}));
      return;
    }
    if (mode === 'new' && !createdReplyID && !replyEditor.getValue().trim()) {
      errorBox.append(buildConflictBox({code: 'invalid', message: 'Write a reply body before submitting.'}));
      replyEditor.setTab('write');
      return;
    }

    const execOpts = signal ? {signal} : undefined;
    inFlight = true;
    setRespondBusy(true);
    try {
      if (mode === 'new') {
        if (createdReplyID) {
          responsePostID = createdReplyID;
        } else {
          if (!replyRequestID) {
            replyRequestID = newRequestID();
            persist();
          }
          const replyRes = await execute({
            op: 'reply',
            actor,
            request_id: replyRequestID,
            target: item.post_id,
            track: item.track || 'inbox',
            kind: 'note',
            relation: 'reply',
            body: replyEditor.getValue(),
          }, execOpts);
          const replyID = replyRes?.post?.id || '';
          if (!replyID) {
            throw new Error('Reply succeeded without returning a post ID.');
          }
          createdReplyID = replyID;
          replyRequestID = '';
          if (!sessionIsActive(isSessionCurrent)) {
            const existing = loadDraft(project.id, actor, slot);
            saveDraft(project.id, actor, slot, {
              ...(existing || {}),
              createdReplyID: replyID,
              replyRequestID: '',
            });
            return;
          }
          persist();
          renderCreatedNotice();
          responsePostID = createdReplyID;
        }
      }

      if (!respondRequestID) {
        respondRequestID = newRequestID();
        respondExpectedVersion = item.version;
        persist();
      }
      const submittedRespondRequestID = respondRequestID;
      const result = await execute({
        op: 'respond',
        actor,
        request_id: submittedRespondRequestID,
        target: item.id,
        post_id: responsePostID,
        note,
        expected_version: item.version,
      }, execOpts);
      const cleanup = draft.finish(submittedRespondRequestID, 'respondRequestID');
      if (!sessionIsActive(isSessionCurrent)) return;
      closeIfCurrent(openedGen);
      announce(`Responded to ${item.id}.` + cleanup);
      if (typeof onSuccess === 'function') onSuccess(result);
    } catch (err) {
      if (err?.name === 'AbortError' || !sessionIsActive(isSessionCurrent)) {
        return;
      }
      errorBox.append(buildConflictBox(err, {
        onRetry: submit,
        onInspect: err?.currentItem && typeof onInspectItem === 'function' ?
          () => {
            if (!sessionIsActive(isSessionCurrent)) return;
            closeModal();
            onInspectItem(err.currentItem.id);
          } : undefined,
      }));
    } finally {
      inFlight = false;
      setRespondBusy(false);
    }
  }

  form.addEventListener('submit', (e) => {
    e.preventDefault();
    submit();
  });
  submitBtn.addEventListener('click', (e) => {
    e.preventDefault();
    submit();
  });

  openedGen = showModalContent({
    title: `Respond to ${item.id}`,
    body: form,
    foot: el('div', 'foot-actions', draft.note, cancelBtn, submitBtn),
    wide: true,
  });
}

/**
 * Opens the Mark Implemented modal for a review item.
 * @param {{item: object, project: {id: string, name: string}, actor: string, signal?: AbortSignal|null, isSessionCurrent?: Function|null, onInspectItem?: Function, onSuccess?: Function}} options
 */
export function openImplementModal({item, project, actor, signal = null, isSessionCurrent = null, onInspectItem, onSuccess}) {
  const form = document.createElement('form');
  form.className = 'modal-form';
  form.noValidate = true;

  const errorBox = el('div', 'modal-error');
  const evidenceInput = makeInput({
    value: item.implemented_evidence || '',
    placeholder: 'e.g. P0004 or commit sha / PR ref',
  });
  const noteInput = makeTextarea('', 'Optional implementation note…', 3);

  let pendingRequestID = '';
  let inFlight = false;
  let openedGen = 0;
  evidenceInput.addEventListener('input', () => {
    pendingRequestID = '';
  });
  noteInput.addEventListener('input', () => {
    pendingRequestID = '';
  });

  form.append(
    buildScopeBanner(project, actor, [{label: 'Item', value: item.id}]),
    makeItemBadges(item),
    el('p', 'field-hint muted', 'Marks Implemented only. Verification and resolution stay separate.'),
    errorBox,
    makeField('Evidence (post ID or ref)', evidenceInput),
    makeField('Note (optional)', noteInput),
  );

  const cancelBtn = el('button', 'subtle', 'Cancel');
  cancelBtn.type = 'button';
  cancelBtn.addEventListener('click', closeModal);

  const submitBtn = el('button', 'primary', 'Mark Implemented');
  submitBtn.type = 'submit';

  const setImplementBusy = (busy) => {
    setSubmitting(submitBtn, busy, 'Mark Implemented', 'Saving…');
    setControlsDisabled([evidenceInput, noteInput], busy);
  };

  async function submit() {
    if (inFlight) return;
    errorBox.replaceChildren();
    if (!pendingRequestID) pendingRequestID = newRequestID();
    inFlight = true;
    setImplementBusy(true);
    try {
      const result = await execute({
        op: 'implement',
        actor,
        request_id: pendingRequestID,
        target: item.id,
        evidence: evidenceInput.value.trim(),
        note: noteInput.value.trim(),
        expected_version: item.version,
      }, signal ? {signal} : undefined);
      if (!sessionIsActive(isSessionCurrent)) return;
      closeIfCurrent(openedGen);
      announce(`Marked ${item.id} Implemented.`);
      if (typeof onSuccess === 'function') onSuccess(result);
    } catch (err) {
      if (err?.name === 'AbortError' || !sessionIsActive(isSessionCurrent)) {
        return;
      }
      errorBox.append(buildConflictBox(err, {
        onRetry: submit,
        onInspect: err?.currentItem && typeof onInspectItem === 'function' ?
          () => {
            if (!sessionIsActive(isSessionCurrent)) return;
            closeModal();
            onInspectItem(err.currentItem.id);
          } : undefined,
      }));
    } finally {
      inFlight = false;
      setImplementBusy(false);
    }
  }

  form.addEventListener('submit', (e) => {
    e.preventDefault();
    submit();
  });
  submitBtn.addEventListener('click', (e) => {
    e.preventDefault();
    submit();
  });

  openedGen = showModalContent({
    title: `Mark ${item.id} Implemented`,
    body: form,
    foot: el('div', 'foot-actions', cancelBtn, submitBtn),
  });
  scheduleFocus(evidenceInput);
}

/**
 * Opens the Verify modal requiring explicit evidence.
 * @param {{item: object, project: {id: string, name: string}, actor: string, signal?: AbortSignal|null, isSessionCurrent?: Function|null, onInspectItem?: Function, onSuccess?: Function}} options
 */
export function openVerifyModal({item, project, actor, signal = null, isSessionCurrent = null, onInspectItem, onSuccess}) {
  const form = document.createElement('form');
  form.className = 'modal-form';
  form.noValidate = true;

  const errorBox = el('div', 'modal-error');
  const evidenceInput = makeInput({
    value: '',
    placeholder: 'e.g. P0004 or test report ref',
    required: true,
  });
  const noteInput = makeTextarea('', 'Optional verification note…', 3);

  let pendingRequestID = '';
  let inFlight = false;
  let openedGen = 0;
  evidenceInput.addEventListener('input', () => {
    pendingRequestID = '';
  });
  noteInput.addEventListener('input', () => {
    pendingRequestID = '';
  });

  form.append(
    buildScopeBanner(project, actor, [{label: 'Item', value: item.id}]),
    makeItemBadges(item),
    el('div', 'callout note', 'Marks Verified only. Does not close or resolve the item.'),
    errorBox,
    makeField('Evidence (required post ID or ref)', evidenceInput),
    makeField('Note (optional)', noteInput),
  );

  const cancelBtn = el('button', 'subtle', 'Cancel');
  cancelBtn.type = 'button';
  cancelBtn.addEventListener('click', closeModal);

  const submitBtn = el('button', 'primary', 'Mark Verified');
  submitBtn.type = 'submit';

  const setVerifyBusy = (busy) => {
    setSubmitting(submitBtn, busy, 'Mark Verified', 'Verifying…');
    setControlsDisabled([evidenceInput, noteInput], busy);
  };

  async function submit() {
    if (inFlight) return;
    errorBox.replaceChildren();
    if (!evidenceInput.value.trim()) {
      errorBox.append(buildConflictBox({code: 'invalid', message: 'Evidence is required to verify an item.'}));
      evidenceInput.focus();
      return;
    }
    if (!pendingRequestID) pendingRequestID = newRequestID();
    inFlight = true;
    setVerifyBusy(true);
    try {
      const result = await execute({
        op: 'verify',
        actor,
        request_id: pendingRequestID,
        target: item.id,
        evidence: evidenceInput.value.trim(),
        note: noteInput.value.trim(),
        expected_version: item.version,
      }, signal ? {signal} : undefined);
      if (!sessionIsActive(isSessionCurrent)) return;
      closeIfCurrent(openedGen);
      announce(`Marked ${item.id} Verified.`);
      if (typeof onSuccess === 'function') onSuccess(result);
    } catch (err) {
      if (err?.name === 'AbortError' || !sessionIsActive(isSessionCurrent)) {
        return;
      }
      errorBox.append(buildConflictBox(err, {
        onRetry: submit,
        onInspect: err?.currentItem && typeof onInspectItem === 'function' ?
          () => {
            if (!sessionIsActive(isSessionCurrent)) return;
            closeModal();
            onInspectItem(err.currentItem.id);
          } : undefined,
      }));
    } finally {
      inFlight = false;
      setVerifyBusy(false);
    }
  }

  form.addEventListener('submit', (e) => {
    e.preventDefault();
    submit();
  });
  submitBtn.addEventListener('click', (e) => {
    e.preventDefault();
    submit();
  });

  openedGen = showModalContent({
    title: `Verify ${item.id}`,
    body: form,
    foot: el('div', 'foot-actions', cancelBtn, submitBtn),
  });
  scheduleFocus(evidenceInput);
}

/**
 * Opens the Resolve modal with explicit disposition selection and unverified warning.
 * @param {{item: object, project: {id: string, name: string}, actor: string, signal?: AbortSignal|null, isSessionCurrent?: Function|null, onInspectItem?: Function, onSuccess?: Function}} options
 */
export function openResolveModal({item, project, actor, signal = null, isSessionCurrent = null, onInspectItem, onSuccess}) {
  const form = document.createElement('form');
  form.className = 'modal-form';
  form.noValidate = true;

  const errorBox = el('div', 'modal-error');
  const radioGroup = el('fieldset', 'radio-group');
  radioGroup.append(el('legend', '', 'Disposition'));

  const radios = [];
  for (const d of DISPOSITIONS) {
    const input = document.createElement('input');
    input.type = 'radio';
    input.name = 'disposition';
    input.value = d.value;
    input.checked = d.value === 'ACCEPT';
    const label = el('label', 'radio-option',
      input,
      el('span', 'radio-body',
        el('strong', '', d.value),
        el('span', 'muted', ' — ' + d.desc)));
    radios.push(input);
    radioGroup.append(label);
  }

  const noteInput = makeTextarea('', 'Optional closing note or rationale…', 3);

  let pendingRequestID = '';
  let inFlight = false;
  let openedGen = 0;
  for (const r of radios) {
    r.addEventListener('change', () => {
      pendingRequestID = '';
    });
  }
  noteInput.addEventListener('input', () => {
    pendingRequestID = '';
  });

  form.append(
    buildScopeBanner(project, actor, [{label: 'Item', value: item.id}]),
    makeItemBadges(item),
  );

  if (!item.verified) {
    form.append(el('div', 'callout warning',
      verificationBadge(item),
      hasPriorVerification(item) ?
        ' Resolving without re-verifying keeps this item unverified.' :
        ' Still unverified — resolving without verification keeps Unverified visible.'));
  }

  form.append(
    errorBox,
    radioGroup,
    makeField('Note (optional)', noteInput),
  );

  const cancelBtn = el('button', 'subtle', 'Cancel');
  cancelBtn.type = 'button';
  cancelBtn.addEventListener('click', closeModal);

  const submitBtn = el('button', 'primary', 'Resolve item');
  submitBtn.type = 'submit';

  const setResolveBusy = (busy) => {
    setSubmitting(submitBtn, busy, 'Resolve item', 'Resolving…');
    setControlsDisabled([...radios, noteInput], busy);
  };

  async function submit() {
    if (inFlight) return;
    errorBox.replaceChildren();
    const chosen = radios.find((r) => r.checked)?.value || 'ACCEPT';
    if (!pendingRequestID) pendingRequestID = newRequestID();
    inFlight = true;
    setResolveBusy(true);
    try {
      const result = await execute({
        op: 'resolve',
        actor,
        request_id: pendingRequestID,
        target: item.id,
        disposition: chosen,
        note: noteInput.value.trim(),
        expected_version: item.version,
      }, signal ? {signal} : undefined);
      if (!sessionIsActive(isSessionCurrent)) return;
      closeIfCurrent(openedGen);
      announce(`Resolved ${item.id} (${chosen}).`);
      if (typeof onSuccess === 'function') onSuccess(result);
    } catch (err) {
      if (err?.name === 'AbortError' || !sessionIsActive(isSessionCurrent)) {
        return;
      }
      errorBox.append(buildConflictBox(err, {
        onRetry: submit,
        onInspect: err?.currentItem && typeof onInspectItem === 'function' ?
          () => {
            if (!sessionIsActive(isSessionCurrent)) return;
            closeModal();
            onInspectItem(err.currentItem.id);
          } : undefined,
      }));
    } finally {
      inFlight = false;
      setResolveBusy(false);
    }
  }

  form.addEventListener('submit', (e) => {
    e.preventDefault();
    submit();
  });
  submitBtn.addEventListener('click', (e) => {
    e.preventDefault();
    submit();
  });

  openedGen = showModalContent({
    title: `Resolve ${item.id}`,
    body: form,
    foot: el('div', 'foot-actions', cancelBtn, submitBtn),
  });
}

/**
 * Opens the Reopen modal for a resolved review item.
 * @param {{item: object, project: {id: string, name: string}, actor: string, signal?: AbortSignal|null, isSessionCurrent?: Function|null, onInspectItem?: Function, onSuccess?: Function}} options
 */
export function openReopenModal({item, project, actor, signal = null, isSessionCurrent = null, onInspectItem, onSuccess}) {
  const form = document.createElement('form');
  form.className = 'modal-form';
  form.noValidate = true;

  const errorBox = el('div', 'modal-error');
  const reasonGroup = el('fieldset', 'radio-group');
  reasonGroup.append(el('legend', '', 'Reopen reason'));

  const radios = [];
  for (const r of REOPEN_REASONS) {
    const input = document.createElement('input');
    input.type = 'radio';
    input.name = 'reopen_reason';
    input.value = r.value;
    input.checked = r.value === 'regression';
    const label = el('label', 'radio-option',
      input,
      el('span', 'radio-body',
        el('strong', '', r.label),
        el('span', 'muted', ' — ' + (item.verified ? r.desc : r.unverifiedDesc))));
    radios.push(input);
    reasonGroup.append(label);
  }

  const noteInput = makeTextarea('', 'Optional details for reopening…', 3);

  let pendingRequestID = '';
  let inFlight = false;
  let openedGen = 0;
  for (const r of radios) {
    r.addEventListener('change', () => {
      pendingRequestID = '';
    });
  }
  noteInput.addEventListener('input', () => {
    pendingRequestID = '';
  });

  form.append(
    buildScopeBanner(project, actor, [{label: 'Item', value: item.id}]),
    makeItemBadges(item),
    el('p', 'field-hint muted', 'Existing responses, implementation info, and historical verification evidence are preserved.'),
    errorBox,
    reasonGroup,
    makeField('Note (optional)', noteInput),
  );

  const cancelBtn = el('button', 'subtle', 'Cancel');
  cancelBtn.type = 'button';
  cancelBtn.addEventListener('click', closeModal);

  const submitBtn = el('button', 'primary', 'Reopen item');
  submitBtn.type = 'submit';

  const setReopenBusy = (busy) => {
    setSubmitting(submitBtn, busy, 'Reopen item', 'Reopening…');
    setControlsDisabled([...radios, noteInput], busy);
  };

  async function submit() {
    if (inFlight) return;
    errorBox.replaceChildren();
    const chosen = radios.find((r) => r.checked)?.value || 'regression';
    if (!pendingRequestID) pendingRequestID = newRequestID();
    inFlight = true;
    setReopenBusy(true);
    try {
      const result = await execute({
        op: 'reopen',
        actor,
        request_id: pendingRequestID,
        target: item.id,
        reason: chosen,
        note: noteInput.value.trim(),
        expected_version: item.version,
      }, signal ? {signal} : undefined);
      if (!sessionIsActive(isSessionCurrent)) return;
      closeIfCurrent(openedGen);
      announce(`Reopened ${item.id} (${chosen}).`);
      if (typeof onSuccess === 'function') onSuccess(result);
    } catch (err) {
      if (err?.name === 'AbortError' || !sessionIsActive(isSessionCurrent)) {
        return;
      }
      errorBox.append(buildConflictBox(err, {
        onRetry: submit,
        onInspect: err?.currentItem && typeof onInspectItem === 'function' ?
          () => {
            if (!sessionIsActive(isSessionCurrent)) return;
            closeModal();
            onInspectItem(err.currentItem.id);
          } : undefined,
      }));
    } finally {
      inFlight = false;
      setReopenBusy(false);
    }
  }

  form.addEventListener('submit', (e) => {
    e.preventDefault();
    submit();
  });
  submitBtn.addEventListener('click', (e) => {
    e.preventDefault();
    submit();
  });

  openedGen = showModalContent({
    title: `Reopen ${item.id}`,
    body: form,
    foot: el('div', 'foot-actions', cancelBtn, submitBtn),
  });
  scheduleFocus(radios[0]);
}

/**
 * Opens the create/edit Track metadata modal.
 * @param {{track?: object|null, project: {id: string, name: string}, actor: string, signal?: AbortSignal|null, isSessionCurrent?: Function|null, onSuccess?: Function}} options
 */
export function openTrackModal({track = null, project, actor, signal = null, isSessionCurrent = null, onSuccess}) {
  const isNew = !track || !track.name;
  const form = document.createElement('form');
  form.className = 'modal-form';
  form.noValidate = true;

  const errorBox = el('div', 'modal-error');
  const nameInput = makeInput({
    value: track?.name || '',
    placeholder: 'e.g. search-quality',
    required: true,
    readOnly: !isNew,
  });
  const headlineInput = makeInput({
    value: track?.headline || '',
    placeholder: 'Short description of this direction',
  });
  const nextStepInput = makeTextarea(
    track?.next_step || '',
    'What should happen next on this track?',
    3,
  );
  const stateInput = makeInput({
    value: track?.state || '',
    placeholder: 'active, paused, done…',
  });

  let pendingRequestID = '';
  let inFlight = false;
  let openedGen = 0;
  for (const field of [nameInput, headlineInput, nextStepInput, stateInput]) {
    field.addEventListener('input', () => {
      pendingRequestID = '';
    });
  }

  form.append(
    buildScopeBanner(project, actor, isNew ? [] : [{label: 'Track', value: track.name}]),
    errorBox,
    makeField('Track name', nameInput),
    makeField('Headline', headlineInput),
    makeField('Next step', nextStepInput),
    makeField('State', stateInput),
  );

  const cancelBtn = el('button', 'subtle', 'Cancel');
  cancelBtn.type = 'button';
  cancelBtn.addEventListener('click', closeModal);

  const submitBtn = el('button', 'primary', isNew ? 'Create track' : 'Save track');
  submitBtn.type = 'submit';

  const setTrackBusy = (busy) => {
    setSubmitting(submitBtn, busy, isNew ? 'Create track' : 'Save track', 'Saving…');
    setControlsDisabled([nameInput, headlineInput, nextStepInput, stateInput], busy);
  };

  async function submit() {
    if (inFlight) return;
    errorBox.replaceChildren();
    const name = nameInput.value.trim();
    if (!name) {
      errorBox.append(buildConflictBox({code: 'invalid', message: 'Track name is required.'}));
      nameInput.focus();
      return;
    }
    if (!pendingRequestID) pendingRequestID = newRequestID();
    inFlight = true;
    setTrackBusy(true);
    try {
      const result = await execute({
        op: 'set_track',
        actor,
        request_id: pendingRequestID,
        track: name,
        headline: headlineInput.value.trim(),
        next_step: nextStepInput.value.trim(),
        state: stateInput.value.trim(),
      }, signal ? {signal} : undefined);
      if (!sessionIsActive(isSessionCurrent)) return;
      closeIfCurrent(openedGen);
      announce(isNew ? `Created track ${name}.` : `Updated track ${name}.`);
      if (typeof onSuccess === 'function') onSuccess(result, name);
    } catch (err) {
      if (err?.name === 'AbortError' || !sessionIsActive(isSessionCurrent)) {
        return;
      }
      errorBox.append(buildConflictBox(err, {onRetry: submit}));
    } finally {
      inFlight = false;
      setTrackBusy(false);
    }
  }

  form.addEventListener('submit', (e) => {
    e.preventDefault();
    submit();
  });
  submitBtn.addEventListener('click', (e) => {
    e.preventDefault();
    submit();
  });

  openedGen = showModalContent({
    title: isNew ? 'New track' : `Edit track #${track.name}`,
    body: form,
    foot: el('div', 'foot-actions', cancelBtn, submitBtn),
  });
  scheduleFocus(isNew ? nameInput : headlineInput);
}

const THEME_OPTIONS = [
  {value: 'system', label: 'System'},
  {value: 'light', label: 'Light'},
  {value: 'dark', label: 'Dark'},
];

/**
 * Opens the Workspace & Identity Settings modal.
 * @param {{
 *   session: {project: {id: string, name: string}, ephemeral: boolean},
 *   actor: string,
 *   theme?: 'system'|'light'|'dark',
 *   onActorChange?: Function,
 *   onThemeChange?: Function,
 *   onSignOut?: Function,
 *   onQuitUI?: Function,
 * }} options
 */
export function openSettingsModal({
  session,
  actor,
  theme = 'system',
  onActorChange,
  onThemeChange,
  onSignOut,
  onQuitUI,
}) {
  const form = document.createElement('form');
  form.className = 'modal-form';
  form.noValidate = true;

  const actorInput = makeInput({value: actor || 'human', placeholder: 'human', required: true});

  const info = el('dl', 'info-grid',
    el('dt', '', 'Project'),
    el('dd', '', session.project.name),
    el('dt', '', 'Project ID'),
    el('dd', '', el('code', '', session.project.id)),
    el('dt', '', 'Origin'),
    el('dd', '', el('code', '', location.origin)),
    el('dt', '', 'Server mode'),
    el('dd', '', session.ephemeral ? 'Local ephemeral UI' : 'Persistent server'));

  const saveActorBtn = el('button', 'primary', 'Save author name');
  saveActorBtn.type = 'submit';

  const actorInputId = 'f_actor_' + Math.random().toString(36).slice(2, 9);
  const actorHintId = actorInputId + '_hint';
  actorInput.id = actorInputId;
  actorInput.setAttribute('aria-describedby', actorHintId);
  const actorLabel = el('label', '', 'Display author name (--as)');
  actorLabel.htmlFor = actorInputId;
  const actorHint = el('p', 'field-hint muted',
    'Used for authorship display and draft separation. Does not change security permissions.');
  actorHint.id = actorHintId;
  const actorField = el('div', 'field',
    actorLabel,
    el('div', 'inline-field', actorInput, saveActorBtn),
    actorHint);

  const themeLabelId = 'f_theme_' + Math.random().toString(36).slice(2, 9);
  const themeLabel = el('span', 'field-label', 'Appearance');
  themeLabel.id = themeLabelId;
  const themeRow = el('div', 'tag-row');
  themeRow.setAttribute('role', 'group');
  themeRow.setAttribute('aria-labelledby', themeLabelId);

  let currentTheme = THEME_OPTIONS.some((opt) => opt.value === theme) ? theme : 'system';
  const themeButtons = [];
  const updateThemeButtons = () => {
    for (const {value, btn} of themeButtons) {
      const active = value === currentTheme;
      btn.classList.toggle('active', active);
      btn.setAttribute('aria-pressed', String(active));
    }
  };
  for (const opt of THEME_OPTIONS) {
    const btn = el('button', 'chip', opt.label);
    btn.type = 'button';
    btn.addEventListener('click', () => {
      currentTheme = opt.value;
      updateThemeButtons();
      const persisted = onThemeChange?.(opt.value);
      announce(persisted === false ? 'Theme changed for this page only.' : `Theme set to ${opt.label}.`);
    });
    themeButtons.push({value: opt.value, btn});
    themeRow.append(btn);
  }
  updateThemeButtons();
  const themeField = el('div', 'field', themeLabel, themeRow);

  const sessionActions = el('div', 'settings-actions');
  const signOutBtn = el('button', 'subtle', icon('signout'), 'Sign out');
  signOutBtn.type = 'button';
  signOutBtn.addEventListener('click', () => {
    closeModal();
    if (typeof onSignOut === 'function') onSignOut();
  });
  sessionActions.append(signOutBtn);

  const quitArea = el('div', 'quit-area');
  if (sessionCapabilities(session).can_quit && typeof onQuitUI === 'function') {
    const quitBtn = el('button', 'subtle danger', 'Quit local UI server');
    quitBtn.type = 'button';
    let armed = false;
    quitBtn.addEventListener('click', () => {
      if (!armed) {
        armed = true;
        quitBtn.textContent = 'Confirm quit local UI server';
        quitArea.append(el('p', 'field-hint muted', 'Click again to shut down the local esperanto ui process.'));
        return;
      }
      closeModal();
      onQuitUI();
    });
    sessionActions.append(quitBtn);
  }

  form.append(info, actorField, themeField, sessionActions, quitArea);

  const saveActor = (e) => {
    e.preventDefault();
    const next = actorInput.value.trim() || 'human';
    const persisted = onActorChange?.(next);
    announce(persisted === false ? 'Author changed for this page only.' : `Author name set to ${next}.`);
    closeModal();
  };
  form.addEventListener('submit', saveActor);
  saveActorBtn.addEventListener('click', saveActor);

  const doneBtn = el('button', 'subtle', 'Done');
  doneBtn.type = 'button';
  doneBtn.addEventListener('click', closeModal);

  showModalContent({
    title: 'Project & author settings',
    body: form,
    foot: el('div', 'foot-actions', doneBtn),
  });
}

/**
 * Opens the Keyboard Shortcuts help modal.
 */
export function openShortcutsModal() {
  const shortcuts = [
    ['N', 'New post'],
    ['/', 'Focus search'],
    ['J / K', 'Next / previous row or open entry in a narrow window'],
    ['Enter', 'Open focused row'],
    ['R', 'Refresh current view'],
    ['?', 'Show keyboard shortcuts'],
    ['Esc', 'Close dialog or menu, leave search, or return to list'],
  ];
  const list = el('dl', 'shortcut-grid');
  for (const [key, desc] of shortcuts) {
    list.append(
      el('dt', '', el('kbd', '', key)),
      el('dd', '', desc),
    );
  }
  const note = el('p', 'field-hint muted',
    'Shortcuts are ignored while typing in fields, composing with an IME, or when a dialog is open.');
  const doneBtn = el('button', 'primary', 'Done');
  doneBtn.type = 'button';
  doneBtn.addEventListener('click', closeModal);

  showModalContent({
    title: 'Keyboard shortcuts',
    body: el('div', 'modal-form', list, note),
    foot: el('div', 'foot-actions', doneBtn),
  });
}
