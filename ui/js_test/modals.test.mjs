import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import {after, afterEach, before, beforeEach, test} from 'node:test';
import {fileURLToPath} from 'node:url';
import vm from 'node:vm';

import {installDomGlobals, mockHost} from './dom_stub.mjs';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const MARKDOWN_JS_PATH = path.resolve(__dirname, '../static/lib/markdown.js');
const MARKDOWN_SOURCE = fs.readFileSync(MARKDOWN_JS_PATH, 'utf8');
const ORIGIN = 'http://127.0.0.1:8080';
const SESSION_KEY = 'esperanto:session:' + ORIGIN;
const PROJECT = {id: 'proj-1', name: 'Esperanto Web'};

let env;
let modals;
let drafts;
let originalFetchDesc;
let fetchImpl;
let originalRenderMarkdownDesc;
let originalSetTimeoutDesc;
let originalClearTimeoutDesc;
const pendingTimers = new Set();

function seedSession({ephemeral = false, project = PROJECT, token = 'tok_test'} = {}) {
  env.sessionStorage.setItem(SESSION_KEY, JSON.stringify({
    token,
    project,
    ephemeral,
  }));
}

function makeJsonResponse(status, body) {
  return {
    ok: status >= 200 && status < 300,
    status,
    async json() {
      return body;
    },
  };
}

function flushMicrotasks() {
  return new Promise((resolve) => {
    setImmediate(resolve);
  });
}

function findButton(root, label) {
  return root.querySelectorAll('button').find((b) => b.textContent.trim() === label) || null;
}

function dispatchInput(el, value) {
  el.value = value;
  el.dispatchEvent({type: 'input', target: el});
}

function dispatchChange(el, value) {
  el.value = value;
  el.dispatchEvent({type: 'change', target: el});
}

function findFieldControl(root, labelText) {
  const label = root.querySelectorAll('label').find((l) => l.textContent.trim() === labelText);
  if (!label || !label.htmlFor) return null;
  return root.querySelectorAll('input, textarea, select').find((c) => c.id === label.htmlFor) || null;
}

function findRadioByValue(root, value) {
  return root.querySelectorAll('input').find((el) => el.type === 'radio' && el.value === value) || null;
}

function findById(root, id) {
  return root.querySelectorAll('*').find((el) => el.id === id) || null;
}

before(async () => {
  originalFetchDesc = Object.getOwnPropertyDescriptor(globalThis, 'fetch');
  originalRenderMarkdownDesc = Object.getOwnPropertyDescriptor(globalThis, 'renderMarkdown');
  originalSetTimeoutDesc = Object.getOwnPropertyDescriptor(globalThis, 'setTimeout');
  originalClearTimeoutDesc = Object.getOwnPropertyDescriptor(globalThis, 'clearTimeout');

  const nativeSetTimeout = globalThis.setTimeout;
  const nativeClearTimeout = globalThis.clearTimeout;
  Object.defineProperty(globalThis, 'setTimeout', {
    value: (fn, delay, ...args) => {
      const id = nativeSetTimeout(() => {
        pendingTimers.delete(id);
        fn(...args);
      }, delay);
      if (id && typeof id.unref === 'function') id.unref();
      pendingTimers.add(id);
      return id;
    },
    configurable: true,
    writable: true,
  });
  Object.defineProperty(globalThis, 'clearTimeout', {
    value: (id) => {
      pendingTimers.delete(id);
      return nativeClearTimeout(id);
    },
    configurable: true,
    writable: true,
  });

  // api.js reads location.origin at module import time, so install globals first.
  env = installDomGlobals();
  vm.runInThisContext(MARKDOWN_SOURCE, {filename: MARKDOWN_JS_PATH});
  drafts = await import('../static/drafts.js');
  modals = await import('../static/modals.js');
});

beforeEach(() => {
  env.localStorage.clear();
  env.sessionStorage.clear();
  seedSession();
  env.notice.replaceChildren();
  env.document.activeElement = null;
  modals.closeModal();
  env.modal.replaceChildren();
  env.modal.className = '';
  for (const key of Object.keys(env.modal.dataset)) {
    delete env.modal.dataset[key];
  }
  for (const child of env.document.body.children.slice()) {
    if (child !== env.modal && child !== env.notice) {
      child.remove();
    }
  }
  fetchImpl = async () => {
    throw new Error('Unexpected fetch call');
  };
  Object.defineProperty(globalThis, 'fetch', {
    value: mockHost((url, options) => fetchImpl(url, options)),
    configurable: true,
    writable: true,
  });
});

afterEach(() => {
  modals.closeModal();
  for (const id of pendingTimers) {
    globalThis.clearTimeout(id);
  }
  pendingTimers.clear();
});

after(() => {
  if (originalFetchDesc) {
    Object.defineProperty(globalThis, 'fetch', originalFetchDesc);
  } else {
    delete globalThis.fetch;
  }
  if (originalRenderMarkdownDesc) {
    Object.defineProperty(globalThis, 'renderMarkdown', originalRenderMarkdownDesc);
  } else {
    delete globalThis.renderMarkdown;
  }
  if (originalSetTimeoutDesc) {
    Object.defineProperty(globalThis, 'setTimeout', originalSetTimeoutDesc);
  }
  if (originalClearTimeoutDesc) {
    Object.defineProperty(globalThis, 'clearTimeout', originalClearTimeoutDesc);
  }
  env.restore();
});

test('buildScopeBanner displays distinct project name/id, author, and skips empty extra chips', () => {
  const banner1 = modals.buildScopeBanner(
    {id: 'alpha', name: 'Alpha Search'},
    'alice',
    [
      {label: 'Target', value: 'P0003'},
      {label: 'Recipient', value: ''},
      {label: 'Empty', value: null},
    ],
  );
  assert.equal(banner1.getAttribute('role'), 'note');
  assert.equal(banner1.getAttribute('aria-label'), 'Submission scope');
  const chips1 = banner1.querySelectorAll('.scope-chip').map((c) => c.textContent);
  assert.deepEqual(chips1, [
    'Project: Alpha Search (alpha)',
    'Author: alice',
    'Target: P0003',
  ]);

  const banner2 = modals.buildScopeBanner({id: 'same', name: 'same'}, 'bob');
  const chips2 = banner2.querySelectorAll('.scope-chip').map((c) => c.textContent);
  assert.deepEqual(chips2, ['Project: same', 'Author: bob']);
});

test('buildConflictBox guards null/undefined summary (M9), renders item details, and wires retry/inspect', () => {
  let inspected = 0;
  let retried = 0;

  // 409 post conflict with summary: null and summary: undefined.
  for (const summaryVal of [null, undefined]) {
    const box = modals.buildConflictBox(
      {
        code: 'conflict',
        status: 409,
        message: 'Post changed on server.',
        currentVersion: 3,
        requestID: 'req_123',
        currentPost: {
          id: 'P0004',
          version: 3,
          title: 'Updated title',
          summary: summaryVal,
          body: 'Server body text',
        },
      },
      {
        onInspect: () => {
          inspected += 1;
        },
        onRetry: () => {
          retried += 1;
        },
      },
    );
    assert.equal(box.getAttribute('role'), 'alert');
    assert.ok(!box.textContent.includes('null'), `unexpected "null" for summary=${String(summaryVal)}`);
    assert.ok(!box.textContent.includes('undefined'), `unexpected "undefined" for summary=${String(summaryVal)}`);
    assert.ok(box.textContent.includes('Server current post: P0004 (v3) — Updated title'));
    assert.equal(findButton(box, 'Retry same request'), null);
    const inspectBtn = findButton(box, 'Inspect current');
    assert.ok(inspectBtn);
    inspectBtn.click();
  }
  assert.equal(inspected, 2);
  assert.equal(retried, 0);

  // 409 item conflict shows status, version, claimant, and Verified/Unverified.
  const itemBox = modals.buildConflictBox(
    {
      code: 'conflict',
      status: 409,
      message: 'Item changed.',
      currentItem: {
        id: 'I0005',
        status: 'CLAIMED',
        version: 2,
        claimant: 'codex',
        verified: false,
      },
    },
    {
      onInspect: () => {
        inspected += 1;
      },
    },
  );
  assert.ok(itemBox.textContent.includes('Current item I0005: CLAIMED · v2 · claimant: codex · Unverified'));
  findButton(itemBox, 'Inspect current').click();
  assert.equal(inspected, 3);

  // 409 item conflict shows Needs re-verify when prior verification exists.
  const reverifyBox = modals.buildConflictBox({
    code: 'conflict',
    status: 409,
    message: 'Item reopened.',
    currentItem: {
      id: 'I0006',
      status: 'OPEN',
      version: 5,
      verified: false,
      verified_by: 'alice',
      evidence_id: 'P0003',
    },
  });
  assert.ok(reverifyBox.textContent.includes('Current item I0006: OPEN · v5 · Needs re-verify'));

  // Retryable errors: unavailable, status 0, status 503.
  for (const err of [
    {code: 'unavailable', status: 0, message: 'Offline'},
    {code: 'internal', status: 0, message: 'Network drop'},
    {code: 'internal', status: 503, message: 'Service busy'},
  ]) {
    const rBox = modals.buildConflictBox(err, {
      onRetry: () => {
        retried += 1;
      },
    });
    const retryBtn = findButton(rBox, 'Retry same request');
    assert.ok(retryBtn);
    retryBtn.click();
  }
  assert.equal(retried, 3);
});

test('buildBodyEditor exposes WAI-ARIA tabs, ignores IME composition, and sanitizes preview Markdown', () => {
  const editor = modals.buildBodyEditor('', {label: 'Body'});
  env.document.body.append(editor.element);

  const tablist = editor.element.querySelector('[role="tablist"]');
  const tabs = editor.element.querySelectorAll('[role="tab"]');
  const panels = editor.element.querySelectorAll('[role="tabpanel"]');
  assert.ok(tablist);
  assert.equal(tabs.length, 2);
  assert.equal(panels.length, 2);

  const [tabWrite, tabPreview] = tabs;
  const [panelWrite, panelPreview] = panels;
  assert.equal(tabWrite.getAttribute('aria-controls'), panelWrite.id);
  assert.equal(tabPreview.getAttribute('aria-controls'), panelPreview.id);
  assert.equal(panelWrite.getAttribute('aria-labelledby'), tabWrite.id);
  assert.equal(panelPreview.getAttribute('aria-labelledby'), tabPreview.id);
  assert.equal(tabWrite.getAttribute('aria-selected'), 'true');
  assert.equal(tabPreview.getAttribute('aria-selected'), 'false');
  assert.equal(tabWrite.tabIndex, 0);
  assert.equal(tabPreview.tabIndex, -1);
  assert.equal(panelWrite.hidden, false);
  assert.equal(panelPreview.hidden, true);

  // IME composition events must be ignored.
  tablist.dispatchEvent({type: 'keydown', key: 'ArrowRight', isComposing: true});
  assert.equal(panelPreview.hidden, true);
  tablist.dispatchEvent({type: 'keydown', key: 'ArrowRight', keyCode: 229});
  assert.equal(panelPreview.hidden, true);

  // ArrowRight switches to Preview and shows empty placeholder.
  const rightEv = {type: 'keydown', key: 'ArrowRight', defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }};
  tablist.dispatchEvent(rightEv);
  assert.equal(rightEv.defaultPrevented, true);
  assert.equal(panelPreview.hidden, false);
  assert.equal(panelWrite.hidden, true);
  assert.equal(tabPreview.getAttribute('aria-selected'), 'true');
  assert.equal(tabWrite.getAttribute('aria-selected'), 'false');
  assert.equal(tabPreview.tabIndex, 0);
  assert.equal(tabWrite.tabIndex, -1);
  assert.equal(panelPreview.textContent, 'Nothing to preview yet.');

  // Populated content renders sanitized Markdown with zero <script> elements.
  editor.setValue('Hello **world**\n\n<script>alert(1)</script>');
  assert.equal(panelPreview.querySelectorAll('script').length, 0);
  assert.equal(panelPreview.querySelector('strong').textContent, 'world');
  assert.ok(panelPreview.textContent.includes('<script>alert(1)</script>'));

  // ArrowLeft switches back to Write.
  tablist.dispatchEvent({type: 'keydown', key: 'ArrowLeft'});
  assert.equal(panelWrite.hidden, false);
  assert.equal(panelPreview.hidden, true);
  assert.equal(tabWrite.getAttribute('aria-selected'), 'true');
});

test('openComposeModal autosaves/restores/discards drafts, preserves request_id on retry, keeps draft on 409, and clears on success', async () => {
  const inspected = [];
  const successes = [];
  const requests = [];

  // Open compose modal and type a draft.
  modals.openComposeModal({
    mode: 'post',
    project: PROJECT,
    actor: 'alice',
    tracks: [{name: 'inbox'}, {name: 'search'}],
    onInspectPost: (id) => inspected.push(id),
    onSuccess: (res) => successes.push(res),
  });
  assert.equal(modals.isModalOpen(), true);

  let form = env.modal.querySelector('form');
  let titleInput = form.querySelectorAll('input')[0];
  let textarea = form.querySelector('textarea');
  dispatchInput(titleInput, 'Draft title');
  dispatchInput(textarea, 'Draft body text');

  const saved = drafts.loadDraft(PROJECT.id, 'alice', 'post:new');
  assert.equal(saved.title, 'Draft title');
  assert.equal(saved.body, 'Draft body text');

  // Reopen restores draft.
  modals.closeModal();
  assert.equal(modals.isModalOpen(), false);
  modals.openComposeModal({
    mode: 'post',
    project: PROJECT,
    actor: 'alice',
    onInspectPost: (id) => inspected.push(id),
    onSuccess: (res) => successes.push(res),
  });
  form = env.modal.querySelector('form');
  titleInput = form.querySelectorAll('input')[0];
  textarea = form.querySelector('textarea');
  assert.equal(titleInput.value, 'Draft title');
  assert.equal(textarea.value, 'Draft body text');

  // Discard draft clears storage and resets fields.
  findButton(form, 'Discard draft').click();
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', 'post:new'), null);
  assert.equal(titleInput.value, '');
  assert.equal(textarea.value, '');

  // Type new draft and test 500 failure -> retry reuses EXACT same request_id.
  dispatchInput(titleInput, 'Retry test');
  dispatchInput(textarea, 'Body to preserve');

  let mode = '500';
  fetchImpl = async (url, opts) => {
    const payload = JSON.parse(opts.body);
    requests.push(payload);
    if (mode === '500') {
      return makeJsonResponse(500, {error: {code: 'internal', message: 'Temporary error'}});
    }
    if (mode === '409') {
      return makeJsonResponse(409, {
        error: {
          code: 'conflict',
          message: 'Version mismatch',
          current_version: 2,
          current_post: {id: 'P0008', version: 2, title: 'Server post', summary: null, body: 'Latest'},
        },
      });
    }
    return makeJsonResponse(200, {post: {id: 'P0012'}});
  };

  findButton(env.modal, 'Publish post').click();
  await flushMicrotasks();
  assert.equal(requests.length, 1);
  assert.ok(requests[0].request_id);
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', 'post:new').body, 'Body to preserve');

  // Clicking Retry same request keeps exact same request_id.
  const retryBtn = findButton(form, 'Retry same request');
  assert.ok(retryBtn);
  retryBtn.click();
  await flushMicrotasks();
  assert.equal(requests.length, 2);
  assert.equal(requests[1].request_id, requests[0].request_id);

  // 409 conflict keeps draft, leaves modal open, renders Inspect current.
  mode = '409';
  findButton(form, 'Retry same request').click();
  await flushMicrotasks();
  assert.equal(modals.isModalOpen(), true);
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', 'post:new').body, 'Body to preserve');
  const conflictBox = form.querySelector('.conflict-box');
  assert.ok(conflictBox);
  assert.ok(!conflictBox.textContent.includes('null'));
  const inspectBtn = findButton(conflictBox, 'Inspect current');
  assert.ok(inspectBtn);
  inspectBtn.click();
  assert.deepEqual(inspected, ['P0008']);
  assert.equal(modals.isModalOpen(), false);
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', 'post:new').body, 'Body to preserve');

  // Reopen with preserved draft and submit successfully.
  modals.openComposeModal({
    mode: 'post',
    project: PROJECT,
    actor: 'alice',
    onInspectPost: (id) => inspected.push(id),
    onSuccess: (res) => successes.push(res),
  });
  mode = 'ok';
  findButton(env.modal, 'Publish post').click();
  await flushMicrotasks();
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', 'post:new'), null);
  assert.equal(modals.isModalOpen(), false);
  assert.equal(successes.length, 1);
  assert.equal(successes[0].post.id, 'P0012');
});

test('openSettingsModal updates theme aria-pressed and gates 2-step ephemeral quit button', () => {
  const themeChanges = [];
  let quitCalls = 0;

  // Ephemeral session shows 2-step quit button.
  modals.openSettingsModal({
    session: {project: PROJECT, ephemeral: true},
    actor: 'alice',
    theme: 'light',
    onThemeChange: (t) => themeChanges.push(t),
    onQuitUI: () => {
      quitCalls += 1;
    },
  });

  const lightBtn = findButton(env.modal, 'Light');
  const darkBtn = findButton(env.modal, 'Dark');
  assert.equal(lightBtn.getAttribute('aria-pressed'), 'true');
  assert.equal(darkBtn.getAttribute('aria-pressed'), 'false');

  darkBtn.click();
  assert.equal(lightBtn.getAttribute('aria-pressed'), 'false');
  assert.equal(darkBtn.getAttribute('aria-pressed'), 'true');
  assert.deepEqual(themeChanges, ['dark']);

  const quitBtn = findButton(env.modal, 'Quit local UI server');
  assert.ok(quitBtn);
  // First click arms confirmation without calling onQuitUI.
  quitBtn.click();
  assert.equal(quitCalls, 0);
  assert.equal(quitBtn.textContent, 'Confirm quit local UI server');
  assert.equal(modals.isModalOpen(), true);
  // Second click closes modal and invokes onQuitUI.
  quitBtn.click();
  assert.equal(quitCalls, 1);
  assert.equal(modals.isModalOpen(), false);

  // Non-ephemeral session hides quit button.
  modals.openSettingsModal({
    session: {project: PROJECT, ephemeral: false},
    actor: 'alice',
    theme: 'system',
    onQuitUI: () => {
      quitCalls += 1;
    },
  });
  assert.equal(findButton(env.modal, 'Quit local UI server'), null);
});

test('settings only copies public project metadata and respects server capabilities', async () => {
  const original = Object.getOwnPropertyDescriptor(globalThis, 'navigator');
  const copied = [];
  Object.defineProperty(globalThis, 'navigator', {
    value: {clipboard: {writeText: async (value) => copied.push(value)}},
    configurable: true,
  });
  try {
    modals.openSettingsModal({
      session: {
        project: PROJECT,
        ephemeral: true,
        capabilities: {can_quit: false},
        token: 'not-for-display',
      },
      actor: 'alice',
      onThemeChange: () => false,
      onQuitUI: () => assert.fail('quit capability disabled'),
    });
    assert.equal(findButton(env.modal, 'Quit local UI server'), null);
    assert.ok(!env.modal.textContent.includes('not-for-display'));
    for (const btn of env.modal.querySelectorAll('button')) {
      if (btn.getAttribute('aria-label')?.startsWith('Copy ')) btn.click();
    }
    await flushMicrotasks();
    assert.deepEqual(copied, [PROJECT.id, location.origin]);
    findButton(env.modal, 'Dark').click();
    assert.match(env.modal.textContent, /Theme applies to this page only/);
    assert.equal(modals.isModalOpen(), true);
  } finally {
    if (original) Object.defineProperty(globalThis, 'navigator', original);
    else delete globalThis.navigator;
  }
});

test('showModalContent replaces open dialog in place and ignores stale close events', () => {
  const opener = env.document.createElement('button');
  env.document.body.append(opener);
  opener.focus();
  const initialFocusCount = opener.focusedCount;

  let closeEvents = 0;
  const onClose = () => {
    closeEvents += 1;
  };
  env.modal.addEventListener('close', onClose);
  try {
    // Open modal A.
    modals.openSettingsModal({
      session: {project: PROJECT, ephemeral: false},
      actor: 'alice',
      theme: 'system',
    });
    const firstGen = env.modal.dataset.modalGen;
    assert.ok(Number(firstGen) > 0);
    assert.equal(env.modal.open, true);

    // Replace modal A with modal B while A is still open.
    modals.openShortcutsModal();
    const secondGen = env.modal.dataset.modalGen;
    assert.equal(Number(secondGen), Number(firstGen) + 1);
    assert.equal(env.modal.open, true);
    assert.equal(closeEvents, 0);
    assert.equal(opener.focusedCount, initialFocusCount);

    // Simulate a stale queued async close event arriving while modal B is still
    // open and dataset.modalGen still holds modal B's generation.
    env.modal.dispatchEvent({type: 'close', target: env.modal});
    assert.equal(env.modal.open, true);
    assert.equal(opener.focusedCount, initialFocusCount);

    // When modal B finally closes, focus is restored to the original opener once.
    env.modal.close();
    assert.equal(env.modal.open, false);
    assert.equal(closeEvents, 2);
    assert.equal(opener.focusedCount, initialFocusCount + 1);
    assert.equal(env.document.activeElement, opener);
  } finally {
    env.modal.removeEventListener('close', onClose);
  }
});

test('stale queued close after dialog.close() and immediate reopen does not steal focus', () => {
  const opener = env.document.createElement('button');
  env.document.body.append(opener);
  opener.focus();
  const initialFocusCount = opener.focusedCount;

  // Open modal A.
  modals.openSettingsModal({
    session: {project: PROJECT, ephemeral: false},
    actor: 'alice',
    theme: 'system',
  });
  assert.equal(env.modal.open, true);

  // Simulate native dialog.close() clearing open synchronously while the close
  // event is still queued, followed immediately by opening modal B.
  env.modal.open = false;
  modals.openShortcutsModal();
  assert.equal(env.modal.open, true);

  const insideCloseBtn = env.modal.querySelector('button[aria-label="Close dialog"]');
  assert.ok(insideCloseBtn);
  insideCloseBtn.focus();
  assert.equal(env.document.activeElement, insideCloseBtn);

  // Queued async close event from modal A arrives while modal B is open.
  env.modal.dispatchEvent({type: 'close', target: env.modal});
  assert.equal(env.modal.open, true);
  assert.equal(env.document.activeElement, insideCloseBtn);
  assert.equal(opener.focusedCount, initialFocusCount);

  // Closing modal B restores focus to opener once.
  env.modal.close();
  assert.equal(env.modal.open, false);
  assert.equal(opener.focusedCount, initialFocusCount + 1);
  assert.equal(env.document.activeElement, opener);
});

test('openRespondModal switches WAI-ARIA mode tabs with IME guard and validates empty submissions', async () => {
  let fetchCalls = 0;
  fetchImpl = async () => {
    fetchCalls += 1;
    throw new Error('fetch must not be called on invalid input');
  };

  const item = {
    id: 'I0001',
    post_id: 'P0002',
    track: 'search',
    status: 'OPEN',
    version: 4,
    verified: false,
  };
  modals.openRespondModal({item, project: PROJECT, actor: 'alice'});

  const form = env.modal.querySelector('form');
  const tablist = form.querySelector('[role="tablist"][aria-label="Response mode"]');
  assert.ok(tablist);
  const [tabLink, tabNew] = tablist.querySelectorAll('[role="tab"]');
  assert.equal(tabLink.textContent, 'Link existing post');
  assert.equal(tabNew.textContent, 'Write new reply');

  const linkPane = findById(form, tabLink.getAttribute('aria-controls'));
  const newPane = findById(form, tabNew.getAttribute('aria-controls'));
  assert.ok(linkPane && newPane);
  assert.equal(linkPane.getAttribute('aria-labelledby'), tabLink.id);
  assert.equal(newPane.getAttribute('aria-labelledby'), tabNew.id);

  // Defaults to link mode.
  assert.equal(tabLink.getAttribute('aria-selected'), 'true');
  assert.equal(tabNew.getAttribute('aria-selected'), 'false');
  assert.equal(tabLink.tabIndex, 0);
  assert.equal(tabNew.tabIndex, -1);
  assert.equal(linkPane.hidden, false);
  assert.equal(newPane.hidden, true);

  // IME composition events are ignored.
  tablist.dispatchEvent({type: 'keydown', key: 'ArrowRight', isComposing: true});
  assert.equal(newPane.hidden, true);
  tablist.dispatchEvent({type: 'keydown', key: 'ArrowRight', keyCode: 229});
  assert.equal(newPane.hidden, true);

  // ArrowRight switches to Write new reply.
  const rightEv = {
    type: 'keydown',
    key: 'ArrowRight',
    defaultPrevented: false,
    preventDefault() {
      this.defaultPrevented = true;
    },
  };
  tablist.dispatchEvent(rightEv);
  assert.equal(rightEv.defaultPrevented, true);
  assert.equal(tabNew.getAttribute('aria-selected'), 'true');
  assert.equal(tabLink.getAttribute('aria-selected'), 'false');
  assert.equal(tabNew.tabIndex, 0);
  assert.equal(tabLink.tabIndex, -1);
  assert.equal(linkPane.hidden, true);
  assert.equal(newPane.hidden, false);

  // Empty new reply body rejected client-side.
  findButton(env.modal, 'Submit response').click();
  await flushMicrotasks();
  assert.equal(fetchCalls, 0);
  let errBox = form.querySelector('.conflict-box');
  assert.ok(errBox);
  assert.ok(errBox.textContent.includes('invalid'));
  assert.ok(errBox.textContent.includes('Write a reply body before submitting.'));

  // ArrowLeft switches back to Link existing post.
  tablist.dispatchEvent({type: 'keydown', key: 'ArrowLeft'});
  assert.equal(tabLink.getAttribute('aria-selected'), 'true');
  assert.equal(tabNew.getAttribute('aria-selected'), 'false');
  assert.equal(linkPane.hidden, false);
  assert.equal(newPane.hidden, true);

  // Empty link post ID + note rejected client-side.
  findButton(env.modal, 'Submit response').click();
  await flushMicrotasks();
  assert.equal(fetchCalls, 0);
  errBox = form.querySelector('.conflict-box');
  assert.ok(errBox);
  assert.ok(errBox.textContent.includes('invalid'));
  assert.ok(errBox.textContent.includes('Provide a post ID or a response note.'));
});

test('openRespondModal enforces 2-step partial-failure idempotency across retry, close/reopen, and discard', async () => {
  const item = {
    id: 'I0001',
    post_id: 'P0002',
    track: 'search',
    status: 'OPEN',
    version: 4,
    verified: false,
  };
  const slot = `respond:${item.id}`;
  const requests = [];
  const successes = [];

  // Phase 1: partial failure followed by Retry same request.
  let respondShouldFail = true;
  let respondDraftBeforeFetch = null;
  fetchImpl = async (url, opts) => {
    const payload = JSON.parse(opts.body);
    requests.push(payload);
    if (payload.op === 'reply') {
      return makeJsonResponse(200, {post: {id: 'P0009'}});
    }
    if (payload.op === 'respond') {
      if (!respondDraftBeforeFetch) {
        respondDraftBeforeFetch = drafts.loadDraft(PROJECT.id, 'alice', slot);
      }
      if (respondShouldFail) {
        return makeJsonResponse(500, {error: {code: 'internal', message: 'Temporary failure'}});
      }
      return makeJsonResponse(200, {item: {id: item.id, status: 'RESPONDED'}});
    }
    throw new Error(`Unexpected op: ${payload.op}`);
  };

  modals.openRespondModal({
    item,
    project: PROJECT,
    actor: 'alice',
    onSuccess: (res) => successes.push(res),
  });
  let form = env.modal.querySelector('form');
  let tablist = form.querySelector('[role="tablist"][aria-label="Response mode"]');
  let [, tabNew] = tablist.querySelectorAll('[role="tab"]');
  tabNew.click();

  let newPane = findById(form, tabNew.getAttribute('aria-controls'));
  dispatchInput(newPane.querySelector('textarea'), 'Detailed reply body');

  findButton(env.modal, 'Submit response').click();
  await flushMicrotasks();

  assert.equal(requests.length, 2);
  assert.equal(requests[0].op, 'reply');
  assert.equal(requests[1].op, 'respond');
  assert.equal(requests[1].post_id, 'P0009');
  assert.equal(requests[1].expected_version, 4);
  const firstRespondReqID = requests[1].request_id;
  assert.ok(firstRespondReqID);
  assert.equal(respondDraftBeforeFetch.respondRequestID, firstRespondReqID);
  assert.equal(respondDraftBeforeFetch.respondExpectedVersion, 4);

  const createdCopy = 'Reply P0009 was already created — submitting in Write new reply links it to this item without posting a duplicate.';
  let createdNotice = form.querySelector('.created-reply-notice');
  assert.ok(createdNotice.textContent.includes(createdCopy));
  const phase1Draft = drafts.loadDraft(PROJECT.id, 'alice', slot);
  assert.equal(phase1Draft.mode, 'respond');
  assert.equal(phase1Draft.respondMode, 'new');
  assert.equal(phase1Draft.createdReplyID, 'P0009');
  assert.equal(phase1Draft.replyRequestID, '');
  assert.equal(phase1Draft.respondRequestID, firstRespondReqID);
  assert.equal(phase1Draft.respondExpectedVersion, 4);

  // Unmodified retry succeeds with ONLY op: 'respond' and the exact same request_id.
  respondShouldFail = false;
  const retryBtn = findButton(form, 'Retry same request');
  assert.ok(retryBtn);
  retryBtn.click();
  await flushMicrotasks();

  assert.equal(requests.length, 3);
  assert.equal(requests.filter((r) => r.op === 'reply').length, 1);
  assert.equal(requests.filter((r) => r.op === 'respond').length, 2);
  assert.equal(requests[2].op, 'respond');
  assert.equal(requests[2].post_id, 'P0009');
  assert.equal(requests[2].request_id, firstRespondReqID);
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', slot), null);
  assert.equal(modals.isModalOpen(), false);
  assert.equal(successes.length, 1);

  // Phase 2: close and reopen recovery.
  const phase2Reqs = [];
  let phase2Fail = true;
  fetchImpl = async (url, opts) => {
    const payload = JSON.parse(opts.body);
    phase2Reqs.push(payload);
    if (payload.op === 'reply') {
      return makeJsonResponse(200, {post: {id: 'P0009'}});
    }
    if (payload.op === 'respond') {
      if (phase2Fail) {
        return makeJsonResponse(500, {error: {code: 'internal', message: 'Respond failed'}});
      }
      return makeJsonResponse(200, {item: {id: item.id, status: 'RESPONDED'}});
    }
    throw new Error(`Unexpected op: ${payload.op}`);
  };

  modals.openRespondModal({item, project: PROJECT, actor: 'alice'});
  form = env.modal.querySelector('form');
  tablist = form.querySelector('[role="tablist"][aria-label="Response mode"]');
  [, tabNew] = tablist.querySelectorAll('[role="tab"]');
  tabNew.click();
  newPane = findById(form, tabNew.getAttribute('aria-controls'));
  dispatchInput(newPane.querySelector('textarea'), 'Reply before reload');

  findButton(env.modal, 'Submit response').click();
  await flushMicrotasks();
  assert.equal(phase2Reqs.length, 2);
  const phase2RespondReqID = phase2Reqs[1].request_id;
  assert.ok(phase2RespondReqID);
  let phase2Draft = drafts.loadDraft(PROJECT.id, 'alice', slot);
  assert.equal(phase2Draft.createdReplyID, 'P0009');
  assert.equal(phase2Draft.replyRequestID, '');
  assert.equal(phase2Draft.respondRequestID, phase2RespondReqID);

  // Close and reopen modal: mode === 'new', notice, and respondRequestID must be restored.
  modals.closeModal();
  assert.equal(modals.isModalOpen(), false);

  modals.openRespondModal({item, project: PROJECT, actor: 'alice'});
  form = env.modal.querySelector('form');
  tablist = form.querySelector('[role="tablist"][aria-label="Response mode"]');
  const [reopenedLink, reopenedNew] = tablist.querySelectorAll('[role="tab"]');
  assert.equal(reopenedNew.getAttribute('aria-selected'), 'true');
  assert.equal(reopenedLink.getAttribute('aria-selected'), 'false');
  const reopenedNewPane = findById(form, reopenedNew.getAttribute('aria-controls'));
  assert.equal(findById(form, reopenedLink.getAttribute('aria-controls')).hidden, true);
  assert.equal(reopenedNewPane.hidden, false);
  assert.equal(reopenedNewPane.querySelector('textarea').value, 'Reply before reload');
  createdNotice = form.querySelector('.created-reply-notice');
  assert.ok(createdNotice.textContent.includes(createdCopy));

  // Re-submitting sends ONLY op: 'respond' with post_id: 'P0009' and the exact same request_id.
  phase2Reqs.length = 0;
  phase2Fail = false;
  findButton(env.modal, 'Submit response').click();
  await flushMicrotasks();
  assert.equal(phase2Reqs.length, 1);
  assert.equal(phase2Reqs[0].op, 'respond');
  assert.equal(phase2Reqs[0].post_id, 'P0009');
  assert.equal(phase2Reqs[0].expected_version, 4);
  assert.equal(phase2Reqs[0].request_id, phase2RespondReqID);
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', slot), null);
  assert.equal(modals.isModalOpen(), false);

  // Phase 3: Discard draft clears createdReplyID, notice, and localStorage entry.
  drafts.saveDraft(PROJECT.id, 'alice', slot, {
    mode: 'new',
    itemID: item.id,
    postID: item.post_id,
    replyBody: 'Stale reply text',
    createdReplyID: 'P0009',
  });
  modals.openRespondModal({item, project: PROJECT, actor: 'alice'});
  form = env.modal.querySelector('form');
  createdNotice = form.querySelector('.created-reply-notice');
  assert.ok(createdNotice.textContent.includes(createdCopy));

  findButton(form, 'Discard draft').click();
  assert.equal(createdNotice.textContent, '');
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', slot), null);
  assert.equal(env.localStorage.length, 0);

  // Submitting now rejects client-side (proving internal createdReplyID was cleared).
  let postDiscardFetch = 0;
  fetchImpl = async () => {
    postDiscardFetch += 1;
    throw new Error('fetch must not be called after discarding draft');
  };
  findButton(env.modal, 'Submit response').click();
  await flushMicrotasks();
  assert.equal(postDiscardFetch, 0);
  assert.ok(form.querySelector('.conflict-box').textContent.includes('Write a reply body before submitting.'));
});

test('openRespondModal persists replyRequestID before step-1 reply and reuses it across close/reopen', async () => {
  const item = {
    id: 'I0011',
    post_id: 'P0002',
    track: 'search',
    status: 'OPEN',
    version: 1,
    verified: false,
  };
  const slot = `respond:${item.id}`;
  const requests = [];
  let persistedBeforeFetch = null;
  let failReply = true;

  fetchImpl = async (url, opts) => {
    const payload = JSON.parse(opts.body);
    requests.push(payload);
    if (payload.op === 'reply' && failReply) {
      persistedBeforeFetch = drafts.loadDraft(PROJECT.id, 'alice', slot);
      throw new TypeError('Network failure');
    }
    if (payload.op === 'reply') {
      return makeJsonResponse(200, {post: {id: 'P0019'}});
    }
    if (payload.op === 'respond') {
      return makeJsonResponse(200, {item: {id: item.id, status: 'RESPONDED'}});
    }
    throw new Error(`Unexpected op: ${payload.op}`);
  };

  modals.openRespondModal({item, project: PROJECT, actor: 'alice'});
  let form = env.modal.querySelector('form');
  let tablist = form.querySelector('[role="tablist"][aria-label="Response mode"]');
  let [, tabNew] = tablist.querySelectorAll('[role="tab"]');
  tabNew.click();
  let newPane = findById(form, tabNew.getAttribute('aria-controls'));
  dispatchInput(newPane.querySelector('textarea'), 'Reply across reload');

  findButton(env.modal, 'Submit response').click();
  await flushMicrotasks();

  assert.equal(requests.length, 1);
  assert.equal(requests[0].op, 'reply');
  const firstReplyReqID = requests[0].request_id;
  assert.ok(firstReplyReqID);
  assert.equal(persistedBeforeFetch.replyRequestID, firstReplyReqID);
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', slot).replyRequestID, firstReplyReqID);
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', slot).createdReplyID, '');

  // Close and reopen modal, then submit again: must send the exact same replyRequestID.
  modals.closeModal();
  assert.equal(modals.isModalOpen(), false);

  failReply = false;
  modals.openRespondModal({item, project: PROJECT, actor: 'alice'});
  findButton(env.modal, 'Submit response').click();
  await flushMicrotasks();

  assert.equal(requests.length, 3);
  assert.equal(requests[1].op, 'reply');
  assert.equal(requests[1].request_id, firstReplyReqID);
  assert.equal(requests[2].op, 'respond');
  assert.equal(requests[2].post_id, 'P0019');
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', slot), null);
  assert.equal(modals.isModalOpen(), false);
});

test('openRespondModal handles step-2 409 conflict and switching to Link existing post sends chosen post ID with fresh request_id', async () => {
  const item = {
    id: 'I0012',
    post_id: 'P0002',
    track: 'search',
    status: 'OPEN',
    version: 3,
    verified: false,
  };
  const slot = `respond:${item.id}`;
  const requests = [];
  const inspected = [];
  let failRespond = true;

  fetchImpl = async (url, opts) => {
    const payload = JSON.parse(opts.body);
    requests.push(payload);
    if (payload.op === 'reply') {
      return makeJsonResponse(200, {post: {id: 'P0009'}});
    }
    if (payload.op === 'respond') {
      if (failRespond) {
        return makeJsonResponse(409, {
          error: {
            code: 'conflict',
            message: 'Item changed on server',
            current_version: 5,
            current_item: {
              id: item.id,
              status: 'CLAIMED',
              version: 5,
              claimant: 'codex',
              verified: false,
            },
          },
        });
      }
      return makeJsonResponse(200, {item: {id: item.id, status: 'RESPONDED'}});
    }
    throw new Error(`Unexpected op: ${payload.op}`);
  };

  modals.openRespondModal({
    item,
    project: PROJECT,
    actor: 'alice',
    onInspectItem: (id) => inspected.push(id),
  });
  const form = env.modal.querySelector('form');
  const tablist = form.querySelector('[role="tablist"][aria-label="Response mode"]');
  const [tabLink, tabNew] = tablist.querySelectorAll('[role="tab"]');
  tabNew.click();

  const newPane = findById(form, tabNew.getAttribute('aria-controls'));
  dispatchInput(newPane.querySelector('textarea'), 'Created reply before conflict');

  findButton(env.modal, 'Submit response').click();
  await flushMicrotasks();

  assert.equal(requests.length, 2);
  assert.equal(requests[0].op, 'reply');
  assert.equal(requests[1].op, 'respond');
  assert.equal(requests[1].post_id, 'P0009');
  const conflictRespondReqID = requests[1].request_id;
  assert.ok(conflictRespondReqID);

  // Modal remains open with conflict box, Inspect current button, and createdReplyID preserved.
  assert.equal(modals.isModalOpen(), true);
  const conflictBox = form.querySelector('.conflict-box');
  assert.ok(conflictBox);
  assert.ok(conflictBox.textContent.includes('Current item I0012: CLAIMED · v5 · claimant: codex · Unverified'));
  assert.ok(findButton(conflictBox, 'Inspect current'));
  const savedAfterConflict = drafts.loadDraft(PROJECT.id, 'alice', slot);
  assert.equal(savedAfterConflict.createdReplyID, 'P0009');
  assert.equal(savedAfterConflict.respondRequestID, conflictRespondReqID);

  // Switch to Link existing post: clears respondRequestID and validates link input instead of silently linking P0009.
  tabLink.click();
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', slot).respondRequestID, '');
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', slot).respondExpectedVersion, 0);
  findButton(env.modal, 'Submit response').click();
  await flushMicrotasks();
  assert.equal(requests.length, 2);
  assert.ok(form.querySelector('.conflict-box').textContent.includes('Provide a post ID or a response note.'));

  // Enter P0004 and submit: sends P0004 (not P0009) with a fresh request_id.
  const postIDInput = findFieldControl(form, 'Response post ID');
  dispatchInput(postIDInput, 'p0004');
  failRespond = false;
  findButton(env.modal, 'Submit response').click();
  await flushMicrotasks();

  assert.equal(requests.length, 3);
  assert.equal(requests[2].op, 'respond');
  assert.equal(requests[2].post_id, 'P0004');
  assert.notEqual(requests[2].request_id, conflictRespondReqID);
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', slot), null);
  assert.equal(modals.isModalOpen(), false);
  assert.deepEqual(inspected, []);
});

test('openRespondModal regenerates respondRequestID when item.version changes after reopen', async () => {
  const itemV4 = {
    id: 'I0013',
    post_id: 'P0002',
    track: 'search',
    status: 'OPEN',
    version: 4,
    verified: false,
  };
  const slot = `respond:${itemV4.id}`;
  const requests = [];
  let fail = true;

  fetchImpl = async (url, opts) => {
    const payload = JSON.parse(opts.body);
    requests.push(payload);
    if (fail) {
      return makeJsonResponse(409, {
        error: {
          code: 'conflict',
          message: 'Item changed on server',
          current_version: 5,
          current_item: {id: itemV4.id, status: 'CLAIMED', version: 5, claimant: 'codex', verified: false},
        },
      });
    }
    return makeJsonResponse(200, {item: {id: itemV4.id, status: 'RESPONDED'}});
  };

  modals.openRespondModal({item: itemV4, project: PROJECT, actor: 'alice'});
  let form = env.modal.querySelector('form');
  dispatchInput(findFieldControl(form, 'Response post ID'), 'P0007');
  findButton(env.modal, 'Submit response').click();
  await flushMicrotasks();

  assert.equal(requests.length, 1);
  const v4ReqID = requests[0].request_id;
  assert.ok(v4ReqID);
  const savedV4 = drafts.loadDraft(PROJECT.id, 'alice', slot);
  assert.equal(savedV4.respondRequestID, v4ReqID);
  assert.equal(savedV4.respondExpectedVersion, 4);

  // Reopen with incremented item version (e.g. after Inspect current / external update).
  modals.closeModal();
  fail = false;
  const itemV5 = {...itemV4, version: 5};
  modals.openRespondModal({item: itemV5, project: PROJECT, actor: 'alice'});
  findButton(env.modal, 'Submit response').click();
  await flushMicrotasks();

  assert.equal(requests.length, 2);
  assert.equal(requests[1].expected_version, 5);
  assert.notEqual(requests[1].request_id, v4ReqID);
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', slot), null);
});

test('openRespondModal persists mode/respondMode, clears IDs on edits, reuses link ID across reload, validates reply id, and disables controls inFlight', async () => {
  const item = {
    id: 'I0014',
    post_id: 'P0002',
    track: 'search',
    status: 'OPEN',
    version: 2,
    verified: false,
  };
  const slot = `respond:${item.id}`;
  const requests = [];
  let resolveFetch = null;
  let fetchMode = 'missing_reply_id';

  fetchImpl = async (url, opts) => {
    const payload = JSON.parse(opts.body);
    requests.push(payload);
    if (fetchMode === 'missing_reply_id') {
      return makeJsonResponse(200, {post: {}});
    }
    if (fetchMode === 'hang') {
      return new Promise((resolve) => {
        resolveFetch = resolve;
      });
    }
    return makeJsonResponse(200, {item: {id: item.id, status: 'RESPONDED'}});
  };

  modals.openRespondModal({item, project: PROJECT, actor: 'alice'});
  let form = env.modal.querySelector('form');
  let tablist = form.querySelector('[role="tablist"][aria-label="Response mode"]');
  let [tabLink, tabNew] = tablist.querySelectorAll('[role="tab"]');
  let discardBtn = findButton(form, 'Discard draft');

  // Switch to new mode and verify mode: 'respond' + respondMode: 'new'.
  tabNew.click();
  const newPane = findById(form, tabNew.getAttribute('aria-controls'));
  const replyTextarea = newPane.querySelector('textarea');
  dispatchInput(replyTextarea, 'Draft reply body');
  let saved = drafts.loadDraft(PROJECT.id, 'alice', slot);
  assert.equal(saved.mode, 'respond');
  assert.equal(saved.respondMode, 'new');

  // Step-1 reply returning no post.id throws and keeps replyRequestID without calling respond.
  findButton(env.modal, 'Submit response').click();
  await flushMicrotasks();
  assert.equal(requests.length, 1);
  assert.equal(requests[0].op, 'reply');
  const firstReplyID = requests[0].request_id;
  saved = drafts.loadDraft(PROJECT.id, 'alice', slot);
  assert.equal(saved.replyRequestID, firstReplyID);
  assert.equal(saved.createdReplyID, '');
  assert.ok(form.querySelector('.conflict-box').textContent.includes('Reply succeeded without returning a post ID.'));

  // Editing replyEditor when !createdReplyID clears replyRequestID.
  dispatchInput(replyTextarea, 'Updated reply body');
  saved = drafts.loadDraft(PROJECT.id, 'alice', slot);
  assert.equal(saved.replyRequestID, '');

  // Switch to link mode and verify mode: 'respond' + respondMode: 'link'.
  tabLink.click();
  const postIDInput = findFieldControl(form, 'Response post ID');
  const noteInput = findFieldControl(form, 'Note (optional)');
  dispatchInput(postIDInput, 'P0003');
  saved = drafts.loadDraft(PROJECT.id, 'alice', slot);
  assert.equal(saved.mode, 'respond');
  assert.equal(saved.respondMode, 'link');

  // Hang fetch to assert discardBtn/tabLink/tabNew are disabled and guarded while inFlight.
  fetchMode = 'hang';
  findButton(env.modal, 'Submit response').click();
  assert.equal(discardBtn.disabled, true);
  assert.equal(tabLink.disabled, true);
  assert.equal(tabNew.disabled, true);
  discardBtn.click();
  tabNew.click();
  tablist.dispatchEvent({type: 'keydown', key: 'ArrowRight'});
  assert.equal(tabLink.getAttribute('aria-selected'), 'true');
  assert.equal(requests.length, 2);
  const linkReqID = requests[1].request_id;
  assert.ok(linkReqID);
  saved = drafts.loadDraft(PROJECT.id, 'alice', slot);
  assert.equal(saved.respondRequestID, linkReqID);
  assert.equal(saved.respondExpectedVersion, 2);

  // Resolve with 500 error so controls re-enable and draft stays saved.
  resolveFetch(makeJsonResponse(500, {error: {code: 'internal', message: 'Server busy'}}));
  await flushMicrotasks();
  assert.equal(discardBtn.disabled, false);
  assert.equal(tabLink.disabled, false);
  assert.equal(tabNew.disabled, false);

  // Close/reopen in link mode with matching item.version reuses respondRequestID.
  modals.closeModal();
  fetchMode = 'ok';
  modals.openRespondModal({item, project: PROJECT, actor: 'alice'});
  form = env.modal.querySelector('form');
  findButton(env.modal, 'Submit response').click();
  await flushMicrotasks();
  assert.equal(requests.length, 3);
  assert.equal(requests[2].op, 'respond');
  assert.equal(requests[2].post_id, 'P0003');
  assert.equal(requests[2].request_id, linkReqID);
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', slot), null);

  // Verify input and change on postIDInput and noteInput clear respondRequestID + respondExpectedVersion.
  for (const [label, dispatchFn] of [
    ['Response post ID', dispatchInput],
    ['Response post ID', dispatchChange],
    ['Note (optional)', dispatchInput],
    ['Note (optional)', dispatchChange],
  ]) {
    drafts.saveDraft(PROJECT.id, 'alice', slot, {
      mode: 'respond',
      respondMode: 'link',
      itemID: item.id,
      postID: item.post_id,
      existingPostID: 'P0003',
      note: 'initial',
      respondRequestID: 'req_keep',
      respondExpectedVersion: item.version,
    });
    modals.openRespondModal({item, project: PROJECT, actor: 'alice'});
    form = env.modal.querySelector('form');
    dispatchFn(findFieldControl(form, label), label === 'Response post ID' ? 'P0008' : 'updated');
    const after = drafts.loadDraft(PROJECT.id, 'alice', slot);
    assert.equal(after.respondRequestID, '', `Expected respondRequestID cleared for ${label}`);
    assert.equal(after.respondExpectedVersion, 0, `Expected respondExpectedVersion cleared for ${label}`);
    modals.closeModal();
  }
});

test('openAskModal renders quote preview, updates Recipient scope chip, persists draft, validates, and submits', async () => {
  const post = {id: 'P0005', track: 'design'};
  const slot = `ask:${post.id}`;
  const requests = [];
  const successes = [];

  fetchImpl = async (url, opts) => {
    requests.push(JSON.parse(opts.body));
    return makeJsonResponse(200, {item: {id: 'I0007'}});
  };

  modals.openAskModal({
    post,
    quote: 'Latency must stay under 50ms',
    anchor: 'section-3',
    project: PROJECT,
    actor: 'alice',
    onSuccess: (res) => successes.push(res),
  });

  const form = env.modal.querySelector('form');
  const quoteBox = form.querySelector('.quote-preview');
  assert.ok(quoteBox);
  assert.ok(quoteBox.textContent.includes('Latency must stay under 50ms'));
  assert.ok(quoteBox.textContent.includes('(section-3)'));

  const getChips = () => form.querySelectorAll('.scope-chip').map((c) => c.textContent);
  assert.ok(!getChips().some((c) => c.startsWith('Recipient:')));

  const toInput = findFieldControl(form, 'Recipient (optional)');
  const kindSelect = findFieldControl(form, 'Kind');
  const bodyInput = findFieldControl(form, 'Request');
  assert.ok(toInput && kindSelect && bodyInput);

  dispatchInput(toInput, 'codex');
  assert.ok(getChips().includes('Recipient: codex'));
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', slot).to, 'codex');

  // Empty request body rejected client-side without calling fetch.
  findButton(env.modal, 'Create request').click();
  await flushMicrotasks();
  assert.equal(requests.length, 0);
  const errBox = form.querySelector('.conflict-box');
  assert.ok(errBox);
  assert.ok(errBox.textContent.includes('invalid'));
  assert.ok(errBox.textContent.includes('Request text is required.'));

  dispatchChange(kindSelect, 'question');
  dispatchInput(bodyInput, 'Can you confirm the p99 measurement?');
  const saved = drafts.loadDraft(PROJECT.id, 'alice', slot);
  assert.equal(saved.body, 'Can you confirm the p99 measurement?');
  assert.equal(saved.kind, 'question');
  assert.equal(saved.quote, 'Latency must stay under 50ms');
  assert.equal(saved.anchor, 'section-3');

  findButton(env.modal, 'Create request').click();
  await flushMicrotasks();

  assert.equal(requests.length, 1);
  assert.equal(requests[0].op, 'ask');
  assert.equal(requests[0].actor, 'alice');
  assert.equal(requests[0].target, 'P0005');
  assert.equal(requests[0].track, 'design');
  assert.equal(requests[0].to, 'codex');
  assert.equal(requests[0].kind, 'question');
  assert.equal(requests[0].quote, 'Latency must stay under 50ms');
  assert.equal(requests[0].anchor, 'section-3');
  assert.equal(requests[0].body, 'Can you confirm the p99 measurement?');
  assert.ok(requests[0].request_id);
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', slot), null);
  assert.equal(modals.isModalOpen(), false);
  assert.equal(successes.length, 1);
});

test('openClaimModal handles unclaimed and claimed-by-actor states', async () => {
  const requests = [];
  fetchImpl = async (url, opts) => {
    requests.push(JSON.parse(opts.body));
    return makeJsonResponse(200, {item: {id: 'I0002', status: 'CLAIMED'}});
  };

  // Unclaimed item: release disabled, handoff reveals toInput and validates blank.
  modals.openClaimModal({
    item: {id: 'I0002', status: 'OPEN', version: 2, claimant: '', verified: false},
    project: PROJECT,
    actor: 'alice',
  });
  let form = env.modal.querySelector('form');
  let selfRadio = findRadioByValue(form, 'self');
  let handoffRadio = findRadioByValue(form, 'handoff');
  let releaseRadio = findRadioByValue(form, 'release');
  let toInput = findFieldControl(form, 'Hand off to');
  let toField = toInput.closest('.field');

  assert.equal(releaseRadio.disabled, true);
  assert.equal(selfRadio.checked, true);
  assert.equal(toField.hidden, true);

  handoffRadio.click();
  assert.equal(handoffRadio.checked, true);
  assert.equal(selfRadio.checked, false);
  assert.equal(toField.hidden, false);

  findButton(env.modal, 'Update claim').click();
  await flushMicrotasks();
  assert.equal(requests.length, 0);
  assert.ok(form.querySelector('.conflict-box').textContent.includes('Enter a recipient to hand off to.'));

  selfRadio.click();
  assert.equal(selfRadio.checked, true);
  assert.equal(toField.hidden, true);

  findButton(env.modal, 'Update claim').click();
  await flushMicrotasks();
  assert.equal(requests.length, 1);
  assert.equal(requests[0].op, 'claim');
  assert.equal(requests[0].actor, 'alice');
  assert.equal(requests[0].target, 'I0002');
  assert.equal(requests[0].expected_version, 2);
  assert.equal(requests[0].release, undefined);
  assert.equal(requests[0].to, undefined);
  assert.ok(requests[0].request_id);
  assert.equal(modals.isModalOpen(), false);

  // Claimed by actor: defaults to handoff, release enabled.
  modals.openClaimModal({
    item: {id: 'I0003', status: 'CLAIMED', version: 5, claimant: 'alice', verified: false},
    project: PROJECT,
    actor: 'alice',
  });
  form = env.modal.querySelector('form');
  handoffRadio = findRadioByValue(form, 'handoff');
  releaseRadio = findRadioByValue(form, 'release');
  toInput = findFieldControl(form, 'Hand off to');
  toField = toInput.closest('.field');

  assert.equal(handoffRadio.checked, true);
  assert.equal(releaseRadio.disabled, false);
  assert.equal(toField.hidden, false);

  releaseRadio.click();
  assert.equal(releaseRadio.checked, true);
  assert.equal(handoffRadio.checked, false);
  assert.equal(toField.hidden, true);

  findButton(env.modal, 'Update claim').click();
  await flushMicrotasks();
  assert.equal(requests.length, 2);
  assert.equal(requests[1].op, 'claim');
  assert.equal(requests[1].actor, 'alice');
  assert.equal(requests[1].release, true);
  assert.equal(requests[1].target, 'I0003');
  assert.equal(requests[1].expected_version, 5);
  assert.equal(requests[1].to, undefined);
  assert.ok(requests[1].request_id);
  assert.equal(modals.isModalOpen(), false);

  // Valid handoff submission sends req.to and closes the modal.
  modals.openClaimModal({
    item: {id: 'I0003', status: 'CLAIMED', version: 5, claimant: 'alice', verified: false},
    project: PROJECT,
    actor: 'alice',
  });
  form = env.modal.querySelector('form');
  toInput = findFieldControl(form, 'Hand off to');
  dispatchInput(toInput, 'bob');
  findButton(env.modal, 'Update claim').click();
  await flushMicrotasks();
  assert.equal(requests.length, 3);
  assert.equal(requests[2].op, 'claim');
  assert.equal(requests[2].actor, 'alice');
  assert.equal(requests[2].target, 'I0003');
  assert.equal(requests[2].expected_version, 5);
  assert.equal(requests[2].to, 'bob');
  assert.equal(requests[2].release, undefined);
  assert.ok(requests[2].request_id);
  assert.equal(modals.isModalOpen(), false);

  // Claimed by another actor: release disabled.
  modals.openClaimModal({
    item: {id: 'I0004', status: 'CLAIMED', version: 3, claimant: 'bob', verified: false},
    project: PROJECT,
    actor: 'alice',
  });
  form = env.modal.querySelector('form');
  assert.equal(findRadioByValue(form, 'release').disabled, true);
  assert.equal(findRadioByValue(form, 'self').checked, true);
});

test('openImplementModal pre-fills evidence and openVerifyModal rejects blank evidence before submitting', async () => {
  const requests = [];
  fetchImpl = async (url, opts) => {
    const payload = JSON.parse(opts.body);
    requests.push(payload);
    return makeJsonResponse(200, {item: {id: payload.target}});
  };

  modals.openImplementModal({
    item: {
      id: 'I0005',
      status: 'CLAIMED',
      version: 3,
      implemented_evidence: 'commit abc123',
      verified: false,
    },
    project: PROJECT,
    actor: 'alice',
  });
  let form = env.modal.querySelector('form');
  let evidenceInput = findFieldControl(form, 'Evidence (post ID or ref)');
  let noteInput = findFieldControl(form, 'Note (optional)');
  assert.equal(evidenceInput.value, 'commit abc123');
  dispatchInput(noteInput, 'Implemented handler');

  findButton(env.modal, 'Mark Implemented').click();
  await flushMicrotasks();
  assert.equal(requests.length, 1);
  assert.equal(requests[0].op, 'implement');
  assert.equal(requests[0].target, 'I0005');
  assert.equal(requests[0].evidence, 'commit abc123');
  assert.equal(requests[0].note, 'Implemented handler');
  assert.equal(requests[0].expected_version, 3);
  assert.equal(modals.isModalOpen(), false);

  modals.openVerifyModal({
    item: {id: 'I0005', status: 'IMPLEMENTED', version: 4, verified: false},
    project: PROJECT,
    actor: 'alice',
  });
  form = env.modal.querySelector('form');
  evidenceInput = findFieldControl(form, 'Evidence (required post ID or ref)');
  noteInput = findFieldControl(form, 'Note (optional)');

  // Blank evidence rejected client-side without calling fetch.
  dispatchInput(evidenceInput, '   ');
  findButton(env.modal, 'Mark Verified').click();
  await flushMicrotasks();
  assert.equal(requests.length, 1);
  const errBox = form.querySelector('.conflict-box');
  assert.ok(errBox);
  assert.ok(errBox.textContent.includes('invalid'));
  assert.ok(errBox.textContent.includes('Evidence is required to verify an item.'));

  dispatchInput(evidenceInput, 'P0010');
  dispatchInput(noteInput, 'Verified with race tests');
  findButton(env.modal, 'Mark Verified').click();
  await flushMicrotasks();
  assert.equal(requests.length, 2);
  assert.equal(requests[1].op, 'verify');
  assert.equal(requests[1].target, 'I0005');
  assert.equal(requests[1].evidence, 'P0010');
  assert.equal(requests[1].note, 'Verified with race tests');
  assert.equal(requests[1].expected_version, 4);
  assert.equal(modals.isModalOpen(), false);
});

test('openResolveModal warns when unverified and submits CHALLENGE; openReopenModal submits reopen', async () => {
  const requests = [];
  fetchImpl = async (url, opts) => {
    const payload = JSON.parse(opts.body);
    requests.push(payload);
    return makeJsonResponse(200, {item: {id: payload.target}});
  };

  // Unverified item shows warning callout.
  modals.openResolveModal({
    item: {id: 'I0006', status: 'RESPONDED', version: 7, verified: false},
    project: PROJECT,
    actor: 'alice',
  });
  let form = env.modal.querySelector('form');
  const fieldset = form.querySelector('fieldset.radio-group');
  assert.ok(fieldset);
  assert.equal(fieldset.querySelector('legend').textContent, 'Disposition');
  const warning = form.querySelector('.callout.warning');
  assert.ok(warning);
  assert.ok(warning.textContent.includes('Still unverified'));

  const challengeRadio = findRadioByValue(form, 'CHALLENGE');
  assert.ok(challengeRadio);
  challengeRadio.click();
  assert.equal(challengeRadio.checked, true);
  dispatchInput(findFieldControl(form, 'Note (optional)'), 'Keeping disagreement recorded');

  findButton(env.modal, 'Resolve item').click();
  await flushMicrotasks();
  assert.equal(requests.length, 1);
  assert.equal(requests[0].op, 'resolve');
  assert.equal(requests[0].actor, 'alice');
  assert.equal(requests[0].target, 'I0006');
  assert.equal(requests[0].disposition, 'CHALLENGE');
  assert.equal(requests[0].note, 'Keeping disagreement recorded');
  assert.equal(requests[0].expected_version, 7);
  assert.ok(requests[0].request_id);
  assert.equal(modals.isModalOpen(), false);

  // Verified item omits warning callout.
  modals.openResolveModal({
    item: {id: 'I0006', status: 'VERIFIED', version: 8, verified: true},
    project: PROJECT,
    actor: 'alice',
  });
  form = env.modal.querySelector('form');
  assert.equal(form.querySelector('.callout.warning'), null);
  assert.ok(!form.textContent.includes('Still unverified'));

  // Regression-reopened item shows Needs re-verify warning callout.
  modals.openResolveModal({
    item: {
      id: 'I0006',
      status: 'OPEN',
      version: 8,
      verified: false,
      verified_by: 'bob',
      evidence_id: 'P0002',
    },
    project: PROJECT,
    actor: 'alice',
  });
  form = env.modal.querySelector('form');
  const reverifyWarning = form.querySelector('.callout.warning');
  assert.ok(reverifyWarning);
  assert.ok(reverifyWarning.textContent.includes('Needs re-verify'));
  assert.ok(reverifyWarning.textContent.includes('Resolving without re-verifying keeps this item unverified.'));
  assert.ok(!reverifyWarning.textContent.includes('Needs re-verification'));

  // Reopen on never-verified item uses unverified-accurate descriptions.
  modals.openReopenModal({
    item: {id: 'I0006', status: 'RESOLVED', version: 8, verified: false},
    project: PROJECT,
    actor: 'alice',
  });
  form = env.modal.querySelector('form');
  assert.ok(form.textContent.includes('Reopens to track a regression; item remains unverified until verified.'));
  assert.ok(form.textContent.includes('Reopens for follow-up discussion without changing verification state.'));
  assert.ok(!form.textContent.includes('Clears current Verified status'));
  modals.closeModal();

  // Reopen defaults to regression reason, focuses primary radio, and submits op: 'reopen' with reason, note, expected_version.
  modals.openReopenModal({
    item: {id: 'I0006', status: 'RESOLVED', version: 9, verified: true, verified_by: 'bob', evidence_id: 'P0002'},
    project: PROJECT,
    actor: 'alice',
  });
  form = env.modal.querySelector('form');
  const reopenFieldset = form.querySelector('fieldset.radio-group');
  assert.ok(reopenFieldset);
  assert.equal(reopenFieldset.querySelector('legend').textContent, 'Reopen reason');
  const regRadio = findRadioByValue(form, 'regression');
  const followRadio = findRadioByValue(form, 'followup');
  assert.ok(regRadio && followRadio);
  assert.equal(regRadio.checked, true);
  assert.equal(followRadio.checked, false);
  await new Promise((resolve) => setTimeout(resolve, 10));
  assert.equal(env.document.activeElement, regRadio);
  assert.ok(form.textContent.includes('Clears current Verified status'));
  dispatchInput(findFieldControl(form, 'Note (optional)'), 'New edge case found');
  findButton(env.modal, 'Reopen item').click();
  await flushMicrotasks();
  assert.equal(requests.length, 2);
  assert.equal(requests[1].op, 'reopen');
  assert.equal(requests[1].target, 'I0006');
  assert.equal(requests[1].reason, 'regression');
  assert.equal(requests[1].note, 'New edge case found');
  assert.equal(requests[1].expected_version, 9);
  assert.equal(modals.isModalOpen(), false);

  // Changing reopen reason radio resets pendingRequestID and submits followup.
  let failOnce = true;
  fetchImpl = async (url, opts) => {
    const payload = JSON.parse(opts.body);
    requests.push(payload);
    if (failOnce) {
      failOnce = false;
      return makeJsonResponse(500, {error: {code: 'internal', message: 'Temporary error'}});
    }
    return makeJsonResponse(200, {item: {id: payload.target}});
  };
  modals.openReopenModal({
    item: {id: 'I0006', status: 'RESOLVED', version: 10, verified: true},
    project: PROJECT,
    actor: 'alice',
  });
  form = env.modal.querySelector('form');
  findButton(env.modal, 'Reopen item').click();
  await flushMicrotasks();
  assert.equal(requests.length, 3);
  const firstReopenReqID = requests[2].request_id;
  assert.equal(requests[2].reason, 'regression');
  findRadioByValue(form, 'followup').click();
  findButton(env.modal, 'Reopen item').click();
  await flushMicrotasks();
  assert.equal(requests.length, 4);
  assert.equal(requests[3].reason, 'followup');
  assert.notEqual(requests[3].request_id, firstReopenReqID);
  assert.equal(modals.isModalOpen(), false);
});

test('openTrackModal handles create validation and edit pre-population', async () => {
  const requests = [];
  const successes = [];
  fetchImpl = async (url, opts) => {
    const payload = JSON.parse(opts.body);
    requests.push(payload);
    return makeJsonResponse(200, {track: {name: payload.track}});
  };

  // Create mode.
  modals.openTrackModal({
    track: null,
    project: PROJECT,
    actor: 'alice',
    onSuccess: (res, name) => successes.push({res, name}),
  });
  let form = env.modal.querySelector('form');
  let nameInput = findFieldControl(form, 'Track name');
  let headlineInput = findFieldControl(form, 'Headline');
  let nextStepInput = findFieldControl(form, 'Next step');
  let stateInput = findFieldControl(form, 'State');

  assert.equal(nameInput.readOnly, false);

  // Blank name rejected client-side without calling fetch.
  dispatchInput(nameInput, '   ');
  findButton(env.modal, 'Create track').click();
  await flushMicrotasks();
  assert.equal(requests.length, 0);
  const errBox = form.querySelector('.conflict-box');
  assert.ok(errBox);
  assert.ok(errBox.textContent.includes('invalid'));
  assert.ok(errBox.textContent.includes('Track name is required.'));

  dispatchInput(nameInput, 'perf');
  dispatchInput(headlineInput, 'Reduce p99 latency');
  dispatchInput(nextStepInput, 'Profile hot path');
  dispatchInput(stateInput, 'active');
  findButton(env.modal, 'Create track').click();
  await flushMicrotasks();

  assert.equal(requests.length, 1);
  assert.equal(requests[0].op, 'set_track');
  assert.equal(requests[0].actor, 'alice');
  assert.equal(requests[0].track, 'perf');
  assert.equal(requests[0].headline, 'Reduce p99 latency');
  assert.equal(requests[0].next_step, 'Profile hot path');
  assert.equal(requests[0].state, 'active');
  assert.ok(requests[0].request_id);
  assert.equal(modals.isModalOpen(), false);
  assert.equal(successes.length, 1);
  assert.equal(successes[0].name, 'perf');

  // Edit mode.
  modals.openTrackModal({
    track: {
      name: 'search',
      headline: 'Ranking quality',
      next_step: 'Tune BM25 weights',
      state: 'active',
    },
    project: PROJECT,
    actor: 'alice',
    onSuccess: (res, name) => successes.push({res, name}),
  });
  form = env.modal.querySelector('form');
  nameInput = findFieldControl(form, 'Track name');
  headlineInput = findFieldControl(form, 'Headline');
  nextStepInput = findFieldControl(form, 'Next step');
  stateInput = findFieldControl(form, 'State');

  assert.equal(nameInput.readOnly, true);
  assert.equal(nameInput.value, 'search');
  assert.equal(headlineInput.value, 'Ranking quality');
  assert.equal(nextStepInput.value, 'Tune BM25 weights');
  assert.equal(stateInput.value, 'active');

  dispatchInput(headlineInput, 'Ranking quality v2');
  findButton(env.modal, 'Save track').click();
  await flushMicrotasks();

  assert.equal(requests.length, 2);
  assert.equal(requests[1].op, 'set_track');
  assert.equal(requests[1].actor, 'alice');
  assert.equal(requests[1].track, 'search');
  assert.equal(requests[1].headline, 'Ranking quality v2');
  assert.equal(requests[1].next_step, 'Tune BM25 weights');
  assert.equal(requests[1].state, 'active');
  assert.ok(requests[1].request_id);
  assert.equal(modals.isModalOpen(), false);
  assert.equal(successes.length, 2);
  assert.equal(successes[1].name, 'search');
});

test('openComposeModal (post) persists pendingRequestID before fetch, reuses on reopen after 500, clears on edit, and disables discard while inFlight', async () => {
  const slot = 'post:new';
  const requests = [];
  const draftSnapshots = [];
  let discardDisabledInFlight = null;
  let discardClickIgnored = false;
  let releaseFetch = null;

  fetchImpl = async (url, opts) => {
    const payload = JSON.parse(opts.body);
    requests.push(payload);
    draftSnapshots.push(drafts.loadDraft(PROJECT.id, 'alice', slot));
    if (requests.length === 1) {
      const form = env.modal.querySelector('form');
      const discardBtn = findButton(form, 'Discard draft');
      discardDisabledInFlight = discardBtn.disabled;
      // Even if a click handler fires directly while inFlight, draft must remain.
      discardBtn.click();
      discardClickIgnored = drafts.loadDraft(PROJECT.id, 'alice', slot) !== null;
      await new Promise((resolve) => {
        releaseFetch = resolve;
      });
      return makeJsonResponse(500, {error: {code: 'internal', message: 'Temporary failure'}});
    }
    if (requests.length === 2) {
      return makeJsonResponse(500, {error: {code: 'internal', message: 'Still failing'}});
    }
    return makeJsonResponse(200, {post: {id: 'P0042'}});
  };

  modals.openComposeModal({mode: 'post', project: PROJECT, actor: 'alice'});
  let form = env.modal.querySelector('form');
  let titleInput = findFieldControl(form, 'Title');
  let textarea = form.querySelector('textarea');
  dispatchInput(titleInput, 'Crash recovery post');
  dispatchInput(textarea, 'Body persisted before fetch');

  // Typing alone must not mint a request_id.
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', slot).pendingRequestID, '');

  findButton(env.modal, 'Publish post').click();
  // Wait for fetch to start (and pause inside it).
  await flushMicrotasks();
  assert.equal(requests.length, 1);
  assert.ok(requests[0].request_id);
  assert.equal(draftSnapshots[0].pendingRequestID, requests[0].request_id);
  assert.equal(discardDisabledInFlight, true);
  assert.equal(discardClickIgnored, true);

  releaseFetch();
  await flushMicrotasks();
  assert.equal(findButton(form, 'Discard draft').disabled, false);

  // Close and reopen; exact same request_id must be reused.
  modals.closeModal();
  modals.openComposeModal({mode: 'post', project: PROJECT, actor: 'alice'});
  form = env.modal.querySelector('form');
  findButton(env.modal, 'Publish post').click();
  await flushMicrotasks();

  assert.equal(requests.length, 2);
  assert.equal(requests[1].request_id, requests[0].request_id);
  assert.equal(draftSnapshots[1].pendingRequestID, requests[0].request_id);

  // Editing any field clears pendingRequestID so the next submit generates a new one.
  titleInput = findFieldControl(form, 'Title');
  dispatchInput(titleInput, 'Crash recovery post (edited)');
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', slot).pendingRequestID, '');

  findButton(env.modal, 'Publish post').click();
  await flushMicrotasks();
  assert.equal(requests.length, 3);
  assert.notEqual(requests[2].request_id, requests[0].request_id);
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', slot), null);
  assert.equal(modals.isModalOpen(), false);
});

test('revising a decision leaves obsolete title and summary out of the new request', async () => {
  const targetPost = {id: 'P0042', version: 1, kind: 'decision', title: 'Start', summary: 'Proceed', body: 'Go'};
  const options = {mode: 'revise', targetPost, project: PROJECT, actor: 'alice'};
  let request;
  fetchImpl = async (url, opts) => {
    request = JSON.parse(opts.body);
    return makeJsonResponse(200, {post: {id: 'P0043', version: 2}});
  };
  modals.openComposeModal(options);
  const form = env.modal.querySelector('form');
  assert.equal(findFieldControl(form, 'Title').value, '');
  assert.equal(findFieldControl(form, 'Summary').value, '');
  assert.equal(form.querySelector('textarea').value, 'Go');
  dispatchInput(findFieldControl(form, 'Title'), 'Discard this edit');
  findButton(form, 'Discard draft').click();
  assert.equal(findFieldControl(form, 'Title').value, '');
  assert.equal(findFieldControl(form, 'Summary').value, '');
  dispatchInput(form.querySelector('textarea'), 'Stop');
  findButton(env.modal, 'Publish revision').click();
  await flushMicrotasks();
  assert.equal(request.title, '');
  assert.equal(request.summary, '');
  assert.equal(request.body, 'Stop');
});

test('openComposeModal (revise) binds pendingRequestID to pendingExpectedVersion across close/reopen', async () => {
  const slot = 'revise:P0010';
  const requests = [];
  const draftSnapshots = [];

  fetchImpl = async (url, opts) => {
    const payload = JSON.parse(opts.body);
    requests.push(payload);
    draftSnapshots.push(drafts.loadDraft(PROJECT.id, 'alice', slot));
    if (requests.length < 3) {
      return makeJsonResponse(500, {error: {code: 'internal', message: 'Temporary failure'}});
    }
    return makeJsonResponse(200, {post: {id: 'P0010', version: 3}});
  };

  const targetV1 = {
    id: 'P0010',
    version: 1,
    title: 'Original title',
    track: 'inbox',
    kind: 'note',
    summary: 'Original summary',
    body: 'Original body',
  };

  modals.openComposeModal({
    mode: 'revise',
    targetPost: targetV1,
    project: PROJECT,
    actor: 'alice',
  });
  let form = env.modal.querySelector('form');
  dispatchInput(form.querySelector('textarea'), 'Revised body v1');
  findButton(env.modal, 'Publish revision').click();
  await flushMicrotasks();

  assert.equal(requests.length, 1);
  assert.equal(requests[0].expected_version, 1);
  assert.ok(requests[0].request_id);
  assert.equal(draftSnapshots[0].pendingRequestID, requests[0].request_id);
  assert.equal(draftSnapshots[0].pendingExpectedVersion, 1);

  // Close and reopen at the same version (v1) -> reuses exact same request_id.
  modals.closeModal();
  modals.openComposeModal({
    mode: 'revise',
    targetPost: targetV1,
    project: PROJECT,
    actor: 'alice',
  });
  findButton(env.modal, 'Publish revision').click();
  await flushMicrotasks();

  assert.equal(requests.length, 2);
  assert.equal(requests[1].expected_version, 1);
  assert.equal(requests[1].request_id, requests[0].request_id);
  assert.equal(draftSnapshots[1].pendingRequestID, requests[0].request_id);
  assert.equal(draftSnapshots[1].pendingExpectedVersion, 1);

  // Close and reopen after targetPost increments v1 -> v2 -> regenerates request_id.
  modals.closeModal();
  const targetV2 = {...targetV1, version: 2};
  modals.openComposeModal({
    mode: 'revise',
    targetPost: targetV2,
    project: PROJECT,
    actor: 'alice',
  });
  findButton(env.modal, 'Publish revision').click();
  await flushMicrotasks();

  assert.equal(requests.length, 3);
  assert.equal(requests[2].expected_version, 2);
  assert.notEqual(requests[2].request_id, requests[0].request_id);
  assert.equal(draftSnapshots[2].pendingRequestID, requests[2].request_id);
  assert.equal(draftSnapshots[2].pendingExpectedVersion, 2);
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', slot), null);
  assert.equal(modals.isModalOpen(), false);
});

test('openAskModal persists pendingRequestID before fetch, reuses on reopen after 500, and clears on edit', async () => {
  const post = {id: 'P0020', track: 'search'};
  const slot = 'ask:P0020';
  const requests = [];
  const draftSnapshots = [];

  fetchImpl = async (url, opts) => {
    const payload = JSON.parse(opts.body);
    requests.push(payload);
    draftSnapshots.push(drafts.loadDraft(PROJECT.id, 'alice', slot));
    if (requests.length < 3) {
      return makeJsonResponse(500, {error: {code: 'internal', message: 'Temporary failure'}});
    }
    return makeJsonResponse(200, {item: {id: 'I0020'}});
  };

  modals.openAskModal({post, project: PROJECT, actor: 'alice'});
  let form = env.modal.querySelector('form');
  dispatchInput(findFieldControl(form, 'Recipient (optional)'), 'codex');
  dispatchInput(findFieldControl(form, 'Request'), 'Please verify edge cases');

  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', slot).pendingRequestID, '');

  findButton(env.modal, 'Create request').click();
  await flushMicrotasks();

  assert.equal(requests.length, 1);
  assert.equal(requests[0].op, 'ask');
  assert.ok(requests[0].request_id);
  assert.equal(draftSnapshots[0].pendingRequestID, requests[0].request_id);

  // Close and reopen -> reuses exact same request_id.
  modals.closeModal();
  modals.openAskModal({post, project: PROJECT, actor: 'alice'});
  form = env.modal.querySelector('form');
  findButton(env.modal, 'Create request').click();
  await flushMicrotasks();

  assert.equal(requests.length, 2);
  assert.equal(requests[1].request_id, requests[0].request_id);
  assert.equal(draftSnapshots[1].pendingRequestID, requests[0].request_id);

  // Editing clears pendingRequestID so the next submit mints a fresh one.
  dispatchInput(findFieldControl(form, 'Request'), 'Please verify edge cases and perf');
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', slot).pendingRequestID, '');

  findButton(env.modal, 'Create request').click();
  await flushMicrotasks();

  assert.equal(requests.length, 3);
  assert.notEqual(requests[2].request_id, requests[0].request_id);
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', slot), null);
  assert.equal(modals.isModalOpen(), false);
});

test('openAskModal does not inherit old anchor or reuse request_id on new quote, and preserves newer mid-flight draft', async () => {
  const post = {id: 'P0021', track: 'search'};
  const slot = 'ask:P0021';
  const requests = [];
  let failNext = true;
  let releaseMidFlight = null;

  fetchImpl = async (url, opts) => {
    const payload = JSON.parse(opts.body);
    requests.push(payload);
    if (failNext) {
      return makeJsonResponse(500, {error: {code: 'internal', message: 'Temporary failure'}});
    }
    if (releaseMidFlight === 'wait') {
      await new Promise((resolve) => {
        releaseMidFlight = resolve;
      });
    }
    return makeJsonResponse(200, {item: {id: 'I0021'}});
  };

  modals.openAskModal({
    post,
    quote: 'Quote A',
    anchor: 'sec-1',
    project: PROJECT,
    actor: 'alice',
  });
  let form = env.modal.querySelector('form');
  dispatchInput(findFieldControl(form, 'Request'), 'Check Quote A');
  findButton(env.modal, 'Create request').click();
  await flushMicrotasks();

  assert.equal(requests.length, 1);
  assert.equal(requests[0].quote, 'Quote A');
  assert.equal(requests[0].anchor, 'sec-1');
  const quoteAReqID = requests[0].request_id;
  assert.ok(quoteAReqID);

  // Reopen with the exact same quote/anchor -> reuses request_id.
  modals.closeModal();
  modals.openAskModal({
    post,
    quote: 'Quote A',
    anchor: 'sec-1',
    project: PROJECT,
    actor: 'alice',
  });
  findButton(env.modal, 'Create request').click();
  await flushMicrotasks();

  assert.equal(requests.length, 2);
  assert.equal(requests[1].quote, 'Quote A');
  assert.equal(requests[1].anchor, 'sec-1');
  assert.equal(requests[1].request_id, quoteAReqID);

  // Reopen with a new explicit quote and empty anchor -> must NOT inherit sec-1
  // and must mint a fresh request_id.
  modals.closeModal();
  modals.openAskModal({
    post,
    quote: 'Quote B',
    anchor: '',
    project: PROJECT,
    actor: 'alice',
  });
  form = env.modal.querySelector('form');
  const quoteBox = form.querySelector('.quote-preview');
  assert.ok(quoteBox);
  assert.ok(quoteBox.textContent.includes('Quote B'));
  assert.ok(!quoteBox.textContent.includes('sec-1'));

  failNext = false;
  releaseMidFlight = 'wait';
  findButton(env.modal, 'Create request').click();
  await flushMicrotasks();

  assert.equal(requests.length, 3);
  assert.equal(requests[2].quote, 'Quote B');
  assert.equal(requests[2].anchor, '');
  assert.notEqual(requests[2].request_id, quoteAReqID);

  // Edit mid-flight before the request resolves; success must not wipe newer draft.
  dispatchInput(findFieldControl(form, 'Request'), 'Newer mid-flight ask');
  releaseMidFlight();
  await flushMicrotasks();

  const remaining = drafts.loadDraft(PROJECT.id, 'alice', slot);
  assert.ok(remaining);
  assert.equal(remaining.body, 'Newer mid-flight ask');
  assert.equal(remaining.pendingRequestID, '');
});

test('openComposeModal discard resets all fields to defaults and mid-flight edits survive success', async () => {
  // Post mode discard resets track, kind, refs, cites, supports, challenges.
  modals.openComposeModal({
    mode: 'post',
    project: PROJECT,
    actor: 'alice',
    tracks: [{name: 'inbox'}, {name: 'search'}],
    defaultTrack: 'search',
  });
  let form = env.modal.querySelector('form');
  dispatchInput(findFieldControl(form, 'Title'), 'Temp title');
  dispatchInput(findFieldControl(form, 'Track'), 'inbox');
  dispatchChange(findFieldControl(form, 'Kind'), 'proposal');
  dispatchInput(findFieldControl(form, 'Summary'), 'Temp summary');
  dispatchInput(form.querySelector('textarea'), 'Temp body');
  dispatchInput(findFieldControl(form, 'Refs (comma-separated)'), 'docs/a.md');
  dispatchInput(findFieldControl(form, 'Cites'), 'P0001');
  dispatchInput(findFieldControl(form, 'Supports'), 'P0002');
  dispatchInput(findFieldControl(form, 'Challenges'), 'P0003');

  findButton(form, 'Discard draft').click();
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', 'post:new'), null);
  assert.equal(findFieldControl(form, 'Title').value, '');
  assert.equal(findFieldControl(form, 'Track').value, 'search');
  assert.equal(findFieldControl(form, 'Kind').value, 'note');
  assert.equal(findFieldControl(form, 'Summary').value, '');
  assert.equal(form.querySelector('textarea').value, '');
  assert.equal(findFieldControl(form, 'Refs (comma-separated)').value, '');
  assert.equal(findFieldControl(form, 'Cites').value, '');
  assert.equal(findFieldControl(form, 'Supports').value, '');
  assert.equal(findFieldControl(form, 'Challenges').value, '');

  // Reply mode discard resets track to targetPost.track and relation back to reply.
  modals.openComposeModal({
    mode: 'reply',
    targetPost: {id: 'P0005', track: 'search'},
    project: PROJECT,
    actor: 'alice',
    tracks: [{name: 'inbox'}, {name: 'search'}],
    defaultTrack: 'inbox',
  });
  form = env.modal.querySelector('form');
  dispatchInput(findFieldControl(form, 'Track'), 'custom');
  dispatchChange(findFieldControl(form, 'Kind'), 'review');
  dispatchChange(findFieldControl(form, 'Relation'), 'challenges');
  dispatchInput(form.querySelector('textarea'), 'Reply text');
  findButton(form, 'Discard draft').click();
  assert.equal(findFieldControl(form, 'Track').value, 'search');
  assert.equal(findFieldControl(form, 'Kind').value, 'note');
  assert.equal(findFieldControl(form, 'Relation').value, 'reply');
  assert.equal(form.querySelector('textarea').value, '');

  // Revise mode discard resets all fields back to targetPost defaults.
  const target = {
    id: 'P0009',
    version: 2,
    title: 'Base title',
    summary: 'Base summary',
    body: 'Base body',
    track: 'search',
    kind: 'evidence',
    refs: ['docs/spec.md', 'abc123'],
  };
  modals.openComposeModal({
    mode: 'revise',
    targetPost: target,
    project: PROJECT,
    actor: 'alice',
    tracks: [{name: 'inbox'}, {name: 'search'}],
  });
  form = env.modal.querySelector('form');
  dispatchInput(findFieldControl(form, 'Title'), 'Edited title');
  dispatchInput(findFieldControl(form, 'Track'), 'inbox');
  dispatchChange(findFieldControl(form, 'Kind'), 'handoff');
  dispatchInput(findFieldControl(form, 'Summary'), 'Edited summary');
  dispatchInput(form.querySelector('textarea'), 'Edited body');
  dispatchInput(findFieldControl(form, 'Refs (comma-separated)'), 'other.md');
  dispatchInput(findFieldControl(form, 'Cites'), 'P0001');
  dispatchInput(findFieldControl(form, 'Supports'), 'P0002');
  dispatchInput(findFieldControl(form, 'Challenges'), 'P0003');

  findButton(form, 'Discard draft').click();
  assert.equal(findFieldControl(form, 'Title').value, 'Base title');
  assert.equal(findFieldControl(form, 'Track').value, 'search');
  assert.equal(findFieldControl(form, 'Kind').value, 'evidence');
  assert.equal(findFieldControl(form, 'Summary').value, 'Base summary');
  assert.equal(form.querySelector('textarea').value, 'Base body');
  assert.equal(findFieldControl(form, 'Refs (comma-separated)').value, 'docs/spec.md, abc123');
  assert.equal(findFieldControl(form, 'Cites').value, '');
  assert.equal(findFieldControl(form, 'Supports').value, '');
  assert.equal(findFieldControl(form, 'Challenges').value, '');

  // Editing mid-flight in openComposeModal prevents the old successful request
  // from wiping the newer draft.
  let releaseFetch = null;
  fetchImpl = async () => {
    await new Promise((resolve) => {
      releaseFetch = resolve;
    });
    return makeJsonResponse(200, {post: {id: 'P0099'}});
  };

  modals.openComposeModal({
    mode: 'post',
    project: PROJECT,
    actor: 'alice',
  });
  form = env.modal.querySelector('form');
  dispatchInput(form.querySelector('textarea'), 'Submitted body v1');
  findButton(env.modal, 'Publish post').click();
  await flushMicrotasks();

  dispatchInput(form.querySelector('textarea'), 'Newer draft body v2');
  releaseFetch();
  await flushMicrotasks();

  const savedAfter = drafts.loadDraft(PROJECT.id, 'alice', 'post:new');
  assert.ok(savedAfter);
  assert.equal(savedAfter.body, 'Newer draft body v2');
  assert.equal(savedAfter.pendingRequestID, '');
});

test('openComposeModal (revise) requires positive integer targetPost.version to reuse pendingRequestID', async () => {
  const slot = 'revise:P0030';
  const requests = [];
  fetchImpl = async (url, opts) => {
    requests.push(JSON.parse(opts.body));
    return makeJsonResponse(200, {post: {id: 'P0030', version: 1}});
  };

  for (const badVersion of [0, undefined, null, -1, 1.5]) {
    drafts.saveDraft(PROJECT.id, 'alice', slot, {
      mode: 'revise',
      targetID: 'P0030',
      body: 'Saved body',
      pendingRequestID: 'req_stale',
      pendingExpectedVersion: badVersion,
    });
    modals.openComposeModal({
      mode: 'revise',
      targetPost: {id: 'P0030', version: badVersion, body: 'Saved body'},
      project: PROJECT,
      actor: 'alice',
    });
    findButton(env.modal, 'Publish revision').click();
    await flushMicrotasks();
    const last = requests[requests.length - 1];
    assert.notEqual(
      last.request_id,
      'req_stale',
      `expected fresh request_id for bad version=${String(badVersion)}`,
    );
    modals.closeModal();
  }
});

test('openRespondModal does not wipe newer mid-flight draft when older respond resolves', async () => {
  const item = {
    id: 'I0099',
    post_id: 'P0002',
    track: 'search',
    status: 'OPEN',
    version: 3,
    verified: false,
  };
  const slot = `respond:${item.id}`;
  const requests = [];
  let releaseRespond = null;

  fetchImpl = async (url, opts) => {
    const payload = JSON.parse(opts.body);
    requests.push(payload);
    await new Promise((resolve) => {
      releaseRespond = resolve;
    });
    return makeJsonResponse(200, {item: {id: item.id, status: 'RESPONDED'}});
  };

  modals.openRespondModal({item, project: PROJECT, actor: 'alice'});
  const form = env.modal.querySelector('form');
  dispatchInput(findFieldControl(form, 'Response post ID'), 'P0007');
  findButton(env.modal, 'Submit response').click();
  await flushMicrotasks();

  assert.equal(requests.length, 1);
  assert.equal(requests[0].op, 'respond');
  const firstReqID = requests[0].request_id;
  assert.ok(firstReqID);
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', slot).respondRequestID, firstReqID);

  // Simulate a mid-flight edit in another tab/instance changing respondRequestID.
  drafts.saveDraft(PROJECT.id, 'alice', slot, {
    mode: 'respond',
    respondMode: 'link',
    itemID: item.id,
    postID: item.post_id,
    existingPostID: 'P0012',
    note: 'Edited in another tab',
    respondRequestID: 'req_newer_mid_flight',
    respondExpectedVersion: item.version,
  });

  releaseRespond();
  await flushMicrotasks();

  const remaining = drafts.loadDraft(PROJECT.id, 'alice', slot);
  assert.ok(remaining, 'Expected newer mid-flight draft to survive older respond resolution');
  assert.equal(remaining.existingPostID, 'P0012');
  assert.equal(remaining.note, 'Edited in another tab');
  assert.equal(remaining.respondRequestID, 'req_newer_mid_flight');
});

test('openRespondModal (new) disables inputs inFlight, preserves mid-flight edits, avoids closing unrelated modals, restores legacy createdReplyID mode, and requires positive item.version', async () => {
  const item = {
    id: 'I0105',
    post_id: 'P0002',
    track: 'search',
    status: 'OPEN',
    version: 3,
    verified: false,
  };
  const slot = `respond:${item.id}`;

  // 1. Legacy draft with mode: 'respond', no respondMode, and createdReplyID opens in 'new' mode.
  drafts.saveDraft(PROJECT.id, 'alice', slot, {
    mode: 'respond',
    itemID: item.id,
    postID: item.post_id,
    replyBody: 'Legacy created reply',
    createdReplyID: 'P0009',
  });
  modals.openRespondModal({item, project: PROJECT, actor: 'alice'});
  let form = env.modal.querySelector('form');
  let tablist = form.querySelector('[role="tablist"][aria-label="Response mode"]');
  let [tabLink, tabNew] = tablist.querySelectorAll('[role="tab"]');
  assert.equal(tabNew.getAttribute('aria-selected'), 'true');
  assert.equal(tabLink.getAttribute('aria-selected'), 'false');
  assert.equal(findById(form, tabNew.getAttribute('aria-controls')).hidden, false);
  assert.equal(findById(form, tabLink.getAttribute('aria-controls')).hidden, true);
  modals.closeModal();

  // 2. Non-positive item.version (0) does NOT reuse respondRequestID.
  const versionReqs = [];
  fetchImpl = async (url, opts) => {
    versionReqs.push(JSON.parse(opts.body));
    return makeJsonResponse(200, {item: {id: item.id, status: 'RESPONDED'}});
  };
  drafts.saveDraft(PROJECT.id, 'alice', slot, {
    mode: 'respond',
    respondMode: 'link',
    itemID: item.id,
    postID: item.post_id,
    existingPostID: 'P0007',
    respondRequestID: 'req_zero_ver',
    respondExpectedVersion: 0,
  });
  modals.openRespondModal({item: {...item, version: 0}, project: PROJECT, actor: 'alice'});
  findButton(env.modal, 'Submit response').click();
  await flushMicrotasks();
  assert.equal(versionReqs.length, 1);
  assert.notEqual(versionReqs[0].request_id, 'req_zero_ver');
  modals.closeModal();

  // 3. While inFlight in mode === 'new':
  //    - replyEditor.textarea, noteInput, and postIDInput are disabled.
  //    - replyEditor onChange clears respondRequestID so older respond resolution keeps newer draft.
  //    - Replacing the dialog with openSettingsModal before older respond resolves does NOT close it.
  const requests = [];
  let releaseRespond = null;
  fetchImpl = async (url, opts) => {
    const payload = JSON.parse(opts.body);
    requests.push(payload);
    if (payload.op === 'reply') {
      return makeJsonResponse(200, {post: {id: 'P0055'}});
    }
    if (payload.op === 'respond') {
      return new Promise((resolve) => {
        releaseRespond = resolve;
      });
    }
    throw new Error(`Unexpected op: ${payload.op}`);
  };

  modals.openRespondModal({item, project: PROJECT, actor: 'alice'});
  form = env.modal.querySelector('form');
  tablist = form.querySelector('[role="tablist"][aria-label="Response mode"]');
  [tabLink, tabNew] = tablist.querySelectorAll('[role="tab"]');
  tabNew.click();

  const newPane = findById(form, tabNew.getAttribute('aria-controls'));
  const replyTextarea = newPane.querySelector('textarea');
  const noteInput = findFieldControl(form, 'Note (optional)');
  const postIDInput = findFieldControl(form, 'Response post ID');
  dispatchInput(replyTextarea, 'Initial reply text');

  findButton(env.modal, 'Submit response').click();
  await flushMicrotasks();

  assert.equal(requests.length, 2);
  assert.equal(requests[0].op, 'reply');
  assert.equal(requests[1].op, 'respond');
  assert.equal(replyTextarea.disabled, true);
  assert.equal(noteInput.disabled, true);
  assert.equal(postIDInput.disabled, true);

  // Trigger replyEditor onChange mid-flight to clear respondRequestID while keeping createdReplyID.
  dispatchInput(replyTextarea, 'Newer reply edit while pending');
  const midFlightDraft = drafts.loadDraft(PROJECT.id, 'alice', slot);
  assert.equal(midFlightDraft.respondRequestID, '');
  assert.equal(midFlightDraft.respondExpectedVersion, 0);
  assert.equal(midFlightDraft.createdReplyID, 'P0055');

  // Close respond modal and open unrelated settings modal before older respond resolves.
  modals.closeModal();
  modals.openSettingsModal({
    session: {project: PROJECT, ephemeral: false},
    actor: 'alice',
    theme: 'system',
  });
  assert.equal(modals.isModalOpen(), true);
  assert.equal(env.modal.querySelector('.modal-title').textContent, 'Project & author settings');

  releaseRespond(makeJsonResponse(200, {item: {id: item.id, status: 'RESPONDED'}}));
  await flushMicrotasks();

  // Unrelated settings modal must stay open, and newer draft must survive.
  assert.equal(modals.isModalOpen(), true);
  assert.equal(env.modal.querySelector('.modal-title').textContent, 'Project & author settings');
  const surviving = drafts.loadDraft(PROJECT.id, 'alice', slot);
  assert.ok(surviving);
  assert.equal(surviving.replyBody, 'Newer reply edit while pending');
  assert.equal(surviving.createdReplyID, 'P0055');
  assert.equal(surviving.respondRequestID, '');
});

test('openComposeModal and openAskModal lock inputs while inFlight, re-enable after 500, and skip closing unrelated modal', async () => {
  const openSettings = () => {
    modals.openSettingsModal({
      session: {project: PROJECT, ephemeral: false},
      actor: 'alice',
      theme: 'system',
    });
  };
  const assertSettingsOpen = () => {
    assert.equal(modals.isModalOpen(), true);
    assert.equal(env.modal.querySelector('.modal-title').textContent, 'Project & author settings');
  };

  // openComposeModal (reply mode so relationSelect is also exercised).
  let composeFetchCalls = 0;
  let releaseCompose = null;
  fetchImpl = async () => new Promise((resolve) => {
    composeFetchCalls += 1;
    releaseCompose = resolve;
  });

  modals.openComposeModal({
    mode: 'reply',
    targetPost: {id: 'P0002', track: 'search'},
    tracks: [{name: 'search'}],
    project: PROJECT,
    actor: 'alice',
  });
  let form = env.modal.querySelector('form');
  const composeControls = [
    findFieldControl(form, 'Title'),
    findFieldControl(form, 'Track'),
    findFieldControl(form, 'Kind'),
    findFieldControl(form, 'Relation'),
    findFieldControl(form, 'Summary'),
    form.querySelector('textarea'),
    findFieldControl(form, 'Refs (comma-separated)'),
    findFieldControl(form, 'Cites'),
    findFieldControl(form, 'Supports'),
    findFieldControl(form, 'Challenges'),
    findButton(form, 'Discard draft'),
  ];
  const composeSubmitBtn = findButton(env.modal, 'Post reply');
  assert.ok(composeControls.every(Boolean));
  assert.ok(composeSubmitBtn);
  dispatchInput(form.querySelector('textarea'), 'Slow reply body');

  composeSubmitBtn.click();
  await flushMicrotasks();
  assert.equal(composeFetchCalls, 1);
  assert.equal(typeof releaseCompose, 'function');
  assert.equal(composeSubmitBtn.disabled, true);
  assert.ok(composeControls.every((c) => c.disabled === true));

  releaseCompose(makeJsonResponse(500, {error: {code: 'internal', message: 'Boom'}}));
  await flushMicrotasks();
  assert.equal(composeSubmitBtn.disabled, false);
  assert.ok(composeControls.every((c) => c.disabled === false));

  // Late success after switching to settings modal must not close it.
  releaseCompose = null;
  composeSubmitBtn.click();
  await flushMicrotasks();
  assert.equal(composeFetchCalls, 2);
  assert.equal(typeof releaseCompose, 'function');
  assert.equal(composeSubmitBtn.disabled, true);
  openSettings();
  assertSettingsOpen();
  releaseCompose(makeJsonResponse(200, {post: {id: 'P0077'}}));
  await flushMicrotasks();
  assertSettingsOpen();

  // openAskModal.
  let askFetchCalls = 0;
  let releaseAsk = null;
  fetchImpl = async () => new Promise((resolve) => {
    askFetchCalls += 1;
    releaseAsk = resolve;
  });

  modals.openAskModal({
    post: {id: 'P0002', track: 'search'},
    project: PROJECT,
    actor: 'alice',
  });
  form = env.modal.querySelector('form');
  const askControls = [
    findFieldControl(form, 'Recipient (optional)'),
    findFieldControl(form, 'Kind'),
    findFieldControl(form, 'Request'),
  ];
  const askSubmitBtn = findButton(env.modal, 'Create request');
  assert.ok(askControls.every(Boolean));
  assert.ok(askSubmitBtn);
  dispatchInput(findFieldControl(form, 'Request'), 'Please check slow path');

  askSubmitBtn.click();
  await flushMicrotasks();
  assert.equal(askFetchCalls, 1);
  assert.equal(typeof releaseAsk, 'function');
  assert.equal(askSubmitBtn.disabled, true);
  assert.ok(askControls.every((c) => c.disabled === true));

  releaseAsk(makeJsonResponse(500, {error: {code: 'internal', message: 'Boom'}}));
  await flushMicrotasks();
  assert.equal(askSubmitBtn.disabled, false);
  assert.ok(askControls.every((c) => c.disabled === false));

  releaseAsk = null;
  askSubmitBtn.click();
  await flushMicrotasks();
  assert.equal(askFetchCalls, 2);
  assert.equal(typeof releaseAsk, 'function');
  assert.equal(askSubmitBtn.disabled, true);
  openSettings();
  assertSettingsOpen();
  releaseAsk(makeJsonResponse(200, {item: {id: 'I0077'}}));
  await flushMicrotasks();
  assertSettingsOpen();
});

test('openClaimModal preserves release radio disabled state across 500 responses and skips closing unrelated modal', async () => {
  const baseItem = {
    id: 'I0201',
    post_id: 'P0002',
    track: 'search',
    status: 'OPEN',
    claimant: '',
    version: 2,
    verified: false,
  };
  let fetchCalls = 0;
  let releaseClaim = null;
  fetchImpl = async () => new Promise((resolve) => {
    fetchCalls += 1;
    releaseClaim = resolve;
  });

  // Unclaimed item: release radio stays disabled after HTTP 500.
  modals.openClaimModal({item: baseItem, project: PROJECT, actor: 'alice'});
  let form = env.modal.querySelector('form');
  let selfRadio = findRadioByValue(form, 'self');
  let handoffRadio = findRadioByValue(form, 'handoff');
  let releaseRadio = findRadioByValue(form, 'release');
  let toInput = findFieldControl(form, 'Hand off to');
  let submitBtn = findButton(env.modal, 'Update claim');
  assert.ok(submitBtn);
  assert.equal(releaseRadio.disabled, true);

  submitBtn.click();
  await flushMicrotasks();
  assert.equal(fetchCalls, 1);
  assert.equal(typeof releaseClaim, 'function');
  assert.equal(submitBtn.disabled, true);
  assert.equal(selfRadio.disabled, true);
  assert.equal(handoffRadio.disabled, true);
  assert.equal(releaseRadio.disabled, true);
  assert.equal(toInput.disabled, true);

  releaseClaim(makeJsonResponse(500, {error: {code: 'internal', message: 'Boom'}}));
  await flushMicrotasks();
  assert.equal(submitBtn.disabled, false);
  assert.equal(selfRadio.disabled, false);
  assert.equal(handoffRadio.disabled, false);
  assert.equal(toInput.disabled, false);
  assert.equal(releaseRadio.disabled, true);

  // Late success after switching to settings modal must not close it.
  releaseClaim = null;
  submitBtn.click();
  await flushMicrotasks();
  assert.equal(fetchCalls, 2);
  assert.equal(typeof releaseClaim, 'function');
  assert.equal(submitBtn.disabled, true);
  modals.openSettingsModal({
    session: {project: PROJECT, ephemeral: false},
    actor: 'alice',
    theme: 'system',
  });
  assert.equal(modals.isModalOpen(), true);
  assert.equal(env.modal.querySelector('.modal-title').textContent, 'Project & author settings');

  releaseClaim(makeJsonResponse(200, {item: {...baseItem, status: 'CLAIMED', claimant: 'alice'}}));
  await flushMicrotasks();
  assert.equal(modals.isModalOpen(), true);
  assert.equal(env.modal.querySelector('.modal-title').textContent, 'Project & author settings');

  // Claimed by actor (alice): release radio disables inFlight and re-enables after HTTP 500.
  releaseClaim = null;
  modals.openClaimModal({
    item: {...baseItem, status: 'CLAIMED', claimant: 'alice'},
    project: PROJECT,
    actor: 'alice',
  });
  form = env.modal.querySelector('form');
  selfRadio = findRadioByValue(form, 'self');
  handoffRadio = findRadioByValue(form, 'handoff');
  releaseRadio = findRadioByValue(form, 'release');
  toInput = findFieldControl(form, 'Hand off to');
  submitBtn = findButton(env.modal, 'Update claim');
  assert.equal(releaseRadio.disabled, false);
  dispatchInput(toInput, 'bob');

  submitBtn.click();
  await flushMicrotasks();
  assert.equal(fetchCalls, 3);
  assert.equal(typeof releaseClaim, 'function');
  assert.equal(submitBtn.disabled, true);
  assert.equal(selfRadio.disabled, true);
  assert.equal(handoffRadio.disabled, true);
  assert.equal(releaseRadio.disabled, true);
  assert.equal(toInput.disabled, true);

  releaseClaim(makeJsonResponse(500, {error: {code: 'internal', message: 'Boom'}}));
  await flushMicrotasks();
  assert.equal(submitBtn.disabled, false);
  assert.equal(selfRadio.disabled, false);
  assert.equal(handoffRadio.disabled, false);
  assert.equal(toInput.disabled, false);
  assert.equal(releaseRadio.disabled, false);

  // Claimed by someone else (bob): release radio stays disabled after HTTP 500.
  releaseClaim = null;
  modals.openClaimModal({
    item: {...baseItem, status: 'CLAIMED', claimant: 'bob'},
    project: PROJECT,
    actor: 'alice',
  });
  form = env.modal.querySelector('form');
  selfRadio = findRadioByValue(form, 'self');
  handoffRadio = findRadioByValue(form, 'handoff');
  releaseRadio = findRadioByValue(form, 'release');
  toInput = findFieldControl(form, 'Hand off to');
  submitBtn = findButton(env.modal, 'Update claim');
  assert.equal(releaseRadio.disabled, true);

  submitBtn.click();
  await flushMicrotasks();
  assert.equal(fetchCalls, 4);
  assert.equal(typeof releaseClaim, 'function');
  assert.equal(submitBtn.disabled, true);
  assert.equal(selfRadio.disabled, true);
  assert.equal(handoffRadio.disabled, true);
  assert.equal(releaseRadio.disabled, true);
  assert.equal(toInput.disabled, true);

  releaseClaim(makeJsonResponse(500, {error: {code: 'internal', message: 'Boom'}}));
  await flushMicrotasks();
  assert.equal(submitBtn.disabled, false);
  assert.equal(selfRadio.disabled, false);
  assert.equal(handoffRadio.disabled, false);
  assert.equal(toInput.disabled, false);
  assert.equal(releaseRadio.disabled, true);
});

test('openImplementModal, openVerifyModal, openResolveModal, openReopenModal, and openTrackModal lock inputs inFlight, re-enable after 500, and skip closing unrelated modal', async () => {
  const item = {
    id: 'I0301',
    post_id: 'P0002',
    track: 'search',
    status: 'RESPONDED',
    version: 5,
    verified: false,
  };
  const cases = [
    {
      name: 'openImplementModal',
      open: () => modals.openImplementModal({item, project: PROJECT, actor: 'alice'}),
      submitLabel: 'Mark Implemented',
      getControls: (form) => [
        findFieldControl(form, 'Evidence (post ID or ref)'),
        findFieldControl(form, 'Note (optional)'),
      ],
      prepare: (form) => {
        dispatchInput(findFieldControl(form, 'Evidence (post ID or ref)'), 'P0010');
      },
      okBody: {item: {...item, implemented: true}},
    },
    {
      name: 'openVerifyModal',
      open: () => modals.openVerifyModal({item, project: PROJECT, actor: 'alice'}),
      submitLabel: 'Mark Verified',
      getControls: (form) => [
        findFieldControl(form, 'Evidence (required post ID or ref)'),
        findFieldControl(form, 'Note (optional)'),
      ],
      prepare: (form) => {
        dispatchInput(findFieldControl(form, 'Evidence (required post ID or ref)'), 'P0011');
      },
      okBody: {item: {...item, verified: true}},
    },
    {
      name: 'openResolveModal',
      open: () => modals.openResolveModal({item, project: PROJECT, actor: 'alice'}),
      submitLabel: 'Resolve item',
      getControls: (form) => [
        findRadioByValue(form, 'ACCEPT'),
        findRadioByValue(form, 'CHALLENGE'),
        findRadioByValue(form, 'DEFER'),
        findRadioByValue(form, 'DECLINE'),
        findFieldControl(form, 'Note (optional)'),
      ],
      prepare: () => {},
      okBody: {item: {...item, status: 'RESOLVED'}},
    },
    {
      name: 'openReopenModal',
      open: () => modals.openReopenModal({item: {...item, status: 'RESOLVED'}, project: PROJECT, actor: 'alice'}),
      submitLabel: 'Reopen item',
      getControls: (form) => [
        findRadioByValue(form, 'regression'),
        findRadioByValue(form, 'followup'),
        findFieldControl(form, 'Note (optional)'),
      ],
      prepare: () => {},
      okBody: {item: {...item, status: 'OPEN'}},
    },
    {
      name: 'openTrackModal',
      open: () => modals.openTrackModal({
        track: {name: 'search', headline: 'Search', next_step: 'Tune', state: 'active'},
        project: PROJECT,
        actor: 'alice',
      }),
      submitLabel: 'Save track',
      getControls: (form) => [
        findFieldControl(form, 'Track name'),
        findFieldControl(form, 'Headline'),
        findFieldControl(form, 'Next step'),
        findFieldControl(form, 'State'),
      ],
      prepare: () => {},
      assertAfter: (controls) => {
        assert.equal(controls[0].readOnly, true);
      },
      okBody: {track: {name: 'search'}},
    },
  ];

  for (const tc of cases) {
    let fetchCalls = 0;
    let release = null;
    fetchImpl = async () => new Promise((resolve) => {
      fetchCalls += 1;
      release = resolve;
    });

    tc.open();
    const form = env.modal.querySelector('form');
    const controls = tc.getControls(form);
    const submitBtn = findButton(env.modal, tc.submitLabel);
    assert.ok(controls.every(Boolean), `${tc.name}: expected all controls to exist`);
    assert.ok(submitBtn, `${tc.name}: expected submit button to exist`);
    tc.prepare(form);

    submitBtn.click();
    await flushMicrotasks();
    assert.equal(fetchCalls, 1, `${tc.name}: expected first fetch call`);
    assert.equal(typeof release, 'function', `${tc.name}: expected first fetch resolver`);
    assert.equal(submitBtn.disabled, true, `${tc.name}: submitBtn must be disabled inFlight`);
    assert.ok(controls.every((c) => c.disabled === true), `${tc.name}: controls must be disabled inFlight`);

    release(makeJsonResponse(500, {error: {code: 'internal', message: 'Temporary error'}}));
    await flushMicrotasks();
    assert.equal(submitBtn.disabled, false, `${tc.name}: submitBtn must re-enable after 500`);
    assert.ok(controls.every((c) => c.disabled === false), `${tc.name}: controls must re-enable after 500`);
    if (tc.assertAfter) tc.assertAfter(controls);

    // Late success after switching to settings modal must not close it.
    release = null;
    submitBtn.click();
    await flushMicrotasks();
    assert.equal(fetchCalls, 2, `${tc.name}: expected second fetch call`);
    assert.equal(typeof release, 'function', `${tc.name}: expected second fetch resolver`);
    assert.equal(submitBtn.disabled, true, `${tc.name}: submitBtn must be disabled on second submit`);
    modals.openSettingsModal({
      session: {project: PROJECT, ephemeral: false},
      actor: 'alice',
      theme: 'system',
    });
    assert.equal(modals.isModalOpen(), true, `${tc.name}: settings modal must be open`);
    assert.equal(env.modal.querySelector('.modal-title').textContent, 'Project & author settings');

    release(makeJsonResponse(200, tc.okBody));
    await flushMicrotasks();
    assert.equal(modals.isModalOpen(), true, `${tc.name}: late resolve must not close settings modal`);
    assert.equal(env.modal.querySelector('.modal-title').textContent, 'Project & author settings');
  }
});

test('openComposeModal reply mode Discard draft resets trackInput to targetPost.track', () => {
  const targetPost = {
    id: 'P0042',
    version: 1,
    track: 'backend',
    kind: 'proposal',
    title: 'Backend proposal',
    body: 'Body text',
  };
  modals.openComposeModal({
    mode: 'reply',
    targetPost,
    tracks: [{name: 'inbox'}, {name: 'backend'}, {name: 'frontend'}],
    project: PROJECT,
    actor: 'alice',
    defaultTrack: 'inbox',
  });

  const form = env.modal.querySelector('form');
  const trackInput = findFieldControl(form, 'Track');
  const titleInput = findFieldControl(form, 'Title');
  const textarea = form.querySelector('textarea');
  assert.equal(trackInput.value, 'backend');

  // Modify track and draft content, then discard.
  dispatchInput(trackInput, 'frontend');
  dispatchInput(titleInput, 'Temp reply title');
  dispatchInput(textarea, 'Temp reply body');
  assert.ok(drafts.loadDraft(PROJECT.id, 'alice', 'reply:P0042'));

  findButton(form, 'Discard draft').click();
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', 'reply:P0042'), null);
  assert.equal(trackInput.value, 'backend');
  assert.equal(titleInput.value, '');
  assert.equal(textarea.value, '');
});

test('openComposeModal reply mode Discard draft falls back to defaultTrack when targetPost.track is empty or targetPost is missing', () => {
  const cases = [
    {
      label: 'empty targetPost.track',
      targetPost: {
        id: 'P0043',
        version: 1,
        track: '',
        kind: 'note',
        title: 'Untracked post',
        body: 'Body text',
      },
      defaultTrack: 'research',
      expectedSlot: 'reply:P0043',
      expectedTrack: 'research',
    },
    {
      label: 'missing/null targetPost',
      targetPost: null,
      defaultTrack: 'ops',
      expectedSlot: 'post:new',
      expectedTrack: 'ops',
    },
  ];

  for (const tc of cases) {
    modals.openComposeModal({
      mode: 'reply',
      targetPost: tc.targetPost,
      tracks: [{name: 'inbox'}, {name: 'research'}, {name: 'ops'}, {name: 'frontend'}],
      project: PROJECT,
      actor: 'alice',
      defaultTrack: tc.defaultTrack,
    });

    const form = env.modal.querySelector('form');
    const trackInput = findFieldControl(form, 'Track');
    const titleInput = findFieldControl(form, 'Title');
    const textarea = form.querySelector('textarea');
    assert.equal(trackInput.value, tc.expectedTrack, tc.label);

    dispatchInput(trackInput, 'frontend');
    dispatchInput(titleInput, 'Temp reply title');
    dispatchInput(textarea, 'Temp reply body');
    assert.ok(drafts.loadDraft(PROJECT.id, 'alice', tc.expectedSlot), tc.label);

    findButton(form, 'Discard draft').click();
    assert.equal(drafts.loadDraft(PROJECT.id, 'alice', tc.expectedSlot), null, tc.label);
    assert.equal(trackInput.value, tc.expectedTrack, tc.label);
    assert.equal(titleInput.value, '', tc.label);
    assert.equal(textarea.value, '', tc.label);
  }
});

test('openAskModal Discard draft clears quote, draft, and prevents re-save; disabled while inFlight', async () => {
  const post = {id: 'P0050', track: 'inbox', title: 'Ask target'};
  modals.openAskModal({
    post,
    quote: 'Exact quoted excerpt',
    anchor: 'offset:0:20',
    project: PROJECT,
    actor: 'alice',
  });

  const form = env.modal.querySelector('form');
  const toInput = findFieldControl(form, 'Recipient (optional)');
  const bodyInput = findFieldControl(form, 'Request');
  const discardBtn = findButton(form, 'Discard draft');
  assert.ok(discardBtn);
  assert.ok(form.querySelector('.quote-preview'));

  dispatchInput(toInput, 'codex');
  dispatchInput(bodyInput, 'Please review this paragraph');
  assert.ok(drafts.loadDraft(PROJECT.id, 'alice', 'ask:P0050'));

  discardBtn.click();
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', 'ask:P0050'), null);
  assert.equal(toInput.value, '');
  assert.equal(bodyInput.value, '');
  assert.equal(form.querySelector('.quote-preview'), null);

  // Editing and clearing again must not silently re-save the discarded quote.
  dispatchInput(bodyInput, 'temp');
  dispatchInput(bodyInput, '');
  assert.equal(drafts.loadDraft(PROJECT.id, 'alice', 'ask:P0050'), null);

  // Discard button is disabled while submission is in flight.
  let release;
  fetchImpl = async () => new Promise((resolve) => {
    release = resolve;
  });
  dispatchInput(bodyInput, 'Check this');
  findButton(env.modal, 'Create request').click();
  await flushMicrotasks();
  assert.equal(discardBtn.disabled, true);
  release(makeJsonResponse(500, {error: {code: 'internal', message: 'Boom'}}));
  await flushMicrotasks();
  assert.equal(discardBtn.disabled, false);
});

test('openClaimModal uses fieldset and legend semantics for claim action radios', () => {
  modals.openClaimModal({
    item: {id: 'I0050', status: 'OPEN', version: 1, post_id: 'P0050'},
    project: PROJECT,
    actor: 'alice',
  });
  const form = env.modal.querySelector('form');
  const fieldset = form.querySelector('fieldset.radio-group');
  assert.ok(fieldset, 'expected fieldset.radio-group in openClaimModal');
  const legend = fieldset.querySelector('legend');
  assert.ok(legend, 'expected legend in openClaimModal fieldset');
  assert.equal(legend.textContent, 'Claim action');
});

test('all write and settings modal forms set noValidate = true', () => {
  const post = {id: 'P0060', version: 1, track: 'inbox', title: 'T', body: 'B'};
  const item = {id: 'I0060', version: 1, status: 'OPEN', post_id: 'P0060', track: 'inbox'};
  const openers = [
    ['compose', () => modals.openComposeModal({project: PROJECT, actor: 'alice'})],
    ['ask', () => modals.openAskModal({post, project: PROJECT, actor: 'alice'})],
    ['claim', () => modals.openClaimModal({item, project: PROJECT, actor: 'alice'})],
    ['respond', () => modals.openRespondModal({item, project: PROJECT, actor: 'alice'})],
    ['implement', () => modals.openImplementModal({item, project: PROJECT, actor: 'alice'})],
    ['verify', () => modals.openVerifyModal({item, project: PROJECT, actor: 'alice'})],
    ['resolve', () => modals.openResolveModal({item, project: PROJECT, actor: 'alice'})],
    ['reopen', () => modals.openReopenModal({item, project: PROJECT, actor: 'alice'})],
    ['track', () => modals.openTrackModal({project: PROJECT, actor: 'alice'})],
    ['settings', () => modals.openSettingsModal({session: {project: PROJECT, ephemeral: false}, actor: 'alice'})],
  ];
  for (const [name, open] of openers) {
    open();
    const form = env.modal.querySelector('form');
    assert.ok(form, `${name}: expected form`);
    assert.equal(form.noValidate, true, `${name}: expected form.noValidate = true`);
  }
});

test('write modal skips onSuccess and announce when isSessionCurrent becomes false mid-flight', async () => {
  let active = true;
  let called = 0;
  let release;
  fetchImpl = async () => new Promise((resolve) => {
    release = resolve;
  });

  modals.openTrackModal({
    project: PROJECT,
    actor: 'alice',
    isSessionCurrent: () => active,
    onSuccess: () => {
      called += 1;
    },
  });
  const form = env.modal.querySelector('form');
  dispatchInput(findFieldControl(form, 'Track name'), 'stale-track');
  findButton(env.modal, 'Create track').click();
  await flushMicrotasks();

  active = false;
  release(makeJsonResponse(200, {tracks: [{name: 'stale-track'}]}));
  await flushMicrotasks();
  assert.equal(called, 0);
  assert.equal(env.notice.textContent, '');
});

test('openRespondModal preserves newer draft when isSessionCurrent flips false before step-1 reply resolves', async () => {
  const item = {
    id: 'I0401',
    post_id: 'P0401',
    track: 'inbox',
    status: 'OPEN',
    version: 1,
    verified: false,
  };
  const slot = `respond:${item.id}`;
  const requests = [];
  let active = true;
  let releaseReply = null;
  let succeeded = 0;

  fetchImpl = async (url, opts) => {
    const payload = JSON.parse(opts.body);
    requests.push(payload);
    if (payload.op === 'reply') {
      return new Promise((resolve) => {
        releaseReply = resolve;
      });
    }
    throw new Error(`Unexpected op: ${payload.op}`);
  };

  modals.openRespondModal({
    item,
    project: PROJECT,
    actor: 'alice',
    isSessionCurrent: () => active,
    onSuccess: () => {
      succeeded += 1;
    },
  });

  const form = env.modal.querySelector('form');
  const tablist = form.querySelector('[role="tablist"][aria-label="Response mode"]');
  const [, tabNew] = tablist.querySelectorAll('[role="tab"]');
  tabNew.click();
  const newPane = findById(form, tabNew.getAttribute('aria-controls'));
  dispatchInput(newPane.querySelector('textarea'), 'Stale reply from old session');

  findButton(env.modal, 'Submit response').click();
  await flushMicrotasks();
  assert.equal(requests.length, 1);
  assert.equal(requests[0].op, 'reply');
  assert.equal(typeof releaseReply, 'function');

  // Simulate signing out, signing back into the same project/actor, and saving a newer draft.
  active = false;
  drafts.saveDraft(PROJECT.id, 'alice', slot, {
    mode: 'respond',
    respondMode: 'new',
    itemID: item.id,
    postID: item.post_id,
    existingPostID: '',
    replyBody: 'Newer reply typed after re-sign-in',
    note: 'Newer note',
    replyRequestID: 'req_newer_reply',
    respondRequestID: '',
    respondExpectedVersion: 0,
    createdReplyID: '',
  });

  releaseReply(makeJsonResponse(200, {post: {id: 'P0499'}}));
  await flushMicrotasks();

  // Only step 1 should have run; step 2 must not fire and onSuccess must not run.
  assert.equal(requests.length, 1);
  assert.equal(succeeded, 0);

  const merged = drafts.loadDraft(PROJECT.id, 'alice', slot);
  assert.ok(merged);
  assert.equal(merged.replyBody, 'Newer reply typed after re-sign-in');
  assert.equal(merged.note, 'Newer note');
  assert.equal(merged.createdReplyID, 'P0499');
  assert.equal(merged.replyRequestID, '');
});

test('openRespondModal switches replyEditor back to write tab and focuses textarea on blank submit from Preview', async () => {
  const item = {
    id: 'I0402',
    post_id: 'P0402',
    track: 'inbox',
    status: 'OPEN',
    version: 1,
    verified: false,
  };
  let fetchCalls = 0;
  fetchImpl = async () => {
    fetchCalls += 1;
    throw new Error('fetch must not be called on blank body');
  };

  modals.openRespondModal({item, project: PROJECT, actor: 'alice'});
  const form = env.modal.querySelector('form');
  const modeTabs = form.querySelector('[role="tablist"][aria-label="Response mode"]');
  const [, tabNew] = modeTabs.querySelectorAll('[role="tab"]');
  tabNew.click();

  const editor = form.querySelector('.body-editor');
  const [writeTab, previewTab] = editor.querySelectorAll('[role="tab"]');
  const [writePane, previewPane] = editor.querySelectorAll('[role="tabpanel"]');
  const textarea = editor.querySelector('textarea');

  previewTab.click();
  assert.equal(previewTab.getAttribute('aria-selected'), 'true');
  assert.equal(writePane.hidden, true);
  assert.equal(previewPane.hidden, false);

  findButton(env.modal, 'Submit response').click();
  await flushMicrotasks();

  assert.equal(fetchCalls, 0);
  assert.equal(writeTab.getAttribute('aria-selected'), 'true');
  assert.equal(previewTab.getAttribute('aria-selected'), 'false');
  assert.equal(writePane.hidden, false);
  assert.equal(previewPane.hidden, true);
  assert.equal(env.document.activeElement, textarea);
  assert.ok(textarea.focusedCount >= 1);
  assert.ok(form.querySelector('.conflict-box')?.textContent.includes('Write a reply body before submitting.'));
});

test('the editor distinguishes failed saves, failed deletions and recovery', () => {
  modals.openComposeModal({mode: 'post', project: PROJECT, actor: 'alice'});
  const form = env.modal.querySelector('form');
  const text = form.querySelector('textarea');
  const note = env.modal.querySelector('.modal-foot').querySelector('.field-hint');
  const storage = env.localStorage;
  assert.equal(note.getAttribute('role'), 'status');
  const unavailable = () => { throw new Error('Storage full'); };
  try {
    storage.setItem = unavailable;
    dispatchInput(text, 'Do not lose my text');
    assert.match(note.textContent, /not saved/);
    assert.equal(note.classList.contains('error'), true);
    delete storage.setItem;
    dispatchInput(text, 'Recovered text');
    assert.match(note.textContent, /saved locally/);
    assert.equal(note.classList.contains('error'), false);
    storage.removeItem = unavailable;
    findButton(form, 'Discard draft').click();
    assert.match(note.textContent, /Could not clear/);
    assert.equal(text.value, 'Recovered text');
    assert.equal(drafts.loadDraft(PROJECT.id, 'alice', 'post:new').body, 'Recovered text');
    delete storage.removeItem;
    findButton(form, 'Discard draft').click();
    assert.match(note.textContent, /cleared/);
    assert.equal(text.value, '');
  } finally {
    delete storage.setItem;
    delete storage.removeItem;
  }
});

test('a failed draft cleanup does not turn a confirmed post into a failed write', async () => {
  let posted;
  modals.openComposeModal({
    mode: 'post', project: PROJECT, actor: 'alice',
    onSuccess: (res) => { posted = res.post; },
  });
  dispatchInput(env.modal.querySelector('textarea'), 'One copy');
  fetchImpl = async () => makeJsonResponse(200, {post: {id: 'P0017'}});
  env.localStorage.removeItem = () => { throw new Error('Read-only'); };
  try {
    findButton(env.modal, 'Publish post').click();
    await flushMicrotasks();
    assert.equal(posted.id, 'P0017');
    assert.equal(modals.isModalOpen(), false);
    assert.match(env.notice.textContent, /Published P0017.+Could not remove/);
    assert.ok(drafts.loadDraft(PROJECT.id, 'alice', 'post:new').pendingRequestID);
  } finally {
    delete env.localStorage.removeItem;
  }
});
