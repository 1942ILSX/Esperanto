import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import {after, afterEach, before, test} from 'node:test';
import {fileURLToPath} from 'node:url';

import {installDomGlobals, mockHost} from './dom_stub.mjs';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const INDEX_HTML_PATH = path.resolve(__dirname, '../static/index.html');
const INDEX_HTML = fs.readFileSync(INDEX_HTML_PATH, 'utf8');

let env;
let app;
let drafts;
let preferences;

let savedNoAutoBootDesc;
let savedFetchDesc;
let savedSetIntervalDesc;
let savedClearIntervalDesc;
let savedSetTimeoutDesc;
let savedClearTimeoutDesc;

let nextTimerId = 1;
const activeIntervals = new Map();
const activeTimeouts = new Map();
let fetchImpl = async () => {
  throw new Error('Unexpected fetch call');
};
const fetchCalls = [];
const mediaQueries = new Map();

function createEl(tag, id = '', attrs = {}) {
  const node = env.document.createElement(tag);
  if (id) {
    node.id = id;
    env.elementsById.set(id, node);
  }
  for (const [k, v] of Object.entries(attrs)) {
    if (v === true) {
      node.setAttribute(k, '');
    } else if (v !== false && v != null) {
      node.setAttribute(k, String(v));
    }
  }
  return node;
}

/**
 * Hydrates the fake document tree with every element ID and key selector
 * declared in ui/static/index.html that app.js reads.
 */
function hydrateIndexDom() {
  // Entrance & sign-in
  const entrance = createEl('section', 'entrance', {class: 'entrance'});
  const loading = createEl('p', 'loading', {hidden: true});
  const signIn = createEl('form', 'sign-in', {hidden: true});
  const signInTitle = createEl('h1', 'sign-in-title');
  const signInHint = createEl('p', 'sign-in-hint');
  const token = createEl('input', 'token', {type: 'password', name: 'token', required: true});
  const showToken = createEl('button', 'show-token', {type: 'button'});
  const signInError = createEl('p', 'sign-in-error', {role: 'alert'});
  const signInSubmit = createEl('button', '', {type: 'submit', class: 'primary'});
  signInSubmit.append(createEl('span', '', {'data-icon': 'next'}));
  signIn.append(signInTitle, signInHint, token, showToken, signInError, signInSubmit);
  const host = createEl('p', 'host');
  entrance.append(loading, signIn, host);

  // Workspace shell
  const workspace = createEl('div', 'workspace', {hidden: true});
  const skip = createEl('button', 'skip', {type: 'button', class: 'skip'});
  const railSlot = createEl('div', 'rail-slot');
  const rail = createEl('aside', 'rail', {class: 'rail'});
  const closeMenu = createEl('button', 'close-menu', {type: 'button', 'data-icon': 'close'});
  const projectBtn = createEl('button', 'project', {type: 'button', class: 'project plain'});
  projectBtn.append(
    createEl('span', '', {'data-icon': 'project'}),
    createEl('span', 'project-name', {class: 'ellipsis'}),
    createEl('span', '', {'data-icon': 'settings'}),
  );
  const newPostBtn = createEl('button', 'new-post', {type: 'button', class: 'primary new-post'});
  newPostBtn.append(createEl('span', '', {'data-icon': 'compose'}));
  const sections = createEl('nav', 'sections');
  const tracks = createEl('nav', 'tracks');
  const saved = createEl('nav', 'saved');
  const account = createEl('button', 'account', {type: 'button', class: 'account plain'});
  const help = createEl('button', 'help', {type: 'button', 'data-icon': 'keyboard'});
  rail.append(closeMenu, projectBtn, newPostBtn, sections, tracks, saved, account, help);
  railSlot.append(rail);

  // Feed column
  const feed = createEl('section', 'feed');
  const openMenu = createEl('button', 'open-menu', {type: 'button', 'data-icon': 'menu'});
  const mobileProject = createEl('span', 'mobile-project');
  const viewTitle = createEl('h1', 'view-title', {tabindex: '-1'});
  const refresh = createEl('button', 'refresh', {type: 'button', 'data-icon': 'refresh'});
  const appearance = createEl('button', 'appearance', {type: 'button'});
  const mobilePost = createEl('button', 'mobile-post', {type: 'button'});
  mobilePost.append(createEl('span', '', {'data-icon': 'compose'}));
  const searchForm = createEl('form', 'search-form');
  const searchSubmit = createEl('button', '', {type: 'submit', 'data-icon': 'search'});
  const searchQuery = createEl('input', 'search-query', {type: 'search', name: 'query'});
  const clearSearch = createEl('button', 'clear-search', {
    type: 'button',
    'data-icon': 'close',
    hidden: true,
  });
  searchForm.append(searchSubmit, searchQuery, clearSearch);
  const filters = createEl('div', 'filters');
  const rows = createEl('div', 'rows');
  feed.append(openMenu, mobileProject, viewTitle, refresh, appearance, mobilePost, searchForm, filters, rows);

  // Reader column
  const reader = createEl('section', 'reader');
  const goBack = createEl('button', 'go-back', {type: 'button', 'data-icon': 'back'});
  const detailTitle = createEl('h2', 'detail-title', {tabindex: '-1'});
  const refreshDetail = createEl('button', 'refresh-detail', {type: 'button', 'data-icon': 'refresh'});
  const tools = createEl('div', 'tools');
  const reading = createEl('div', 'reading');
  reader.append(goBack, detailTitle, refreshDetail, tools, reading);

  // Sync banner
  const syncMessage = createEl('div', 'sync-message', {hidden: true});
  const syncLabel = createEl('span', 'sync-label', {role: 'alert'});
  const retrySync = createEl('button', 'retry-sync', {type: 'button'});
  syncMessage.append(syncLabel, retrySync);

  workspace.append(skip, railSlot, feed, reader, syncMessage);

  // Navigation drawer dialog (notice & modal already live in body via installDomGlobals)
  const navigation = createEl('dialog', 'navigation');

  env.document.body.prepend?.(entrance, workspace);
  if (!entrance.parentNode) {
    env.document.body.append(entrance, workspace);
  }
  env.document.body.append(navigation);

  // Guard against drift between index.html and this test fixture.
  for (const match of INDEX_HTML.matchAll(/\bid="([^"]+)"/g)) {
    const id = match[1];
    assert.ok(env.elementsById.has(id), `Missing hydrated element #${id} from index.html`);
  }
}

function jsonResponse(status, body) {
  return {
    ok: status >= 200 && status < 300,
    status,
    async json() {
      return body;
    },
  };
}

// Finish all pending promise chains, including the host's response envelope.
function flushAsync() {
  return new Promise((resolve) => setImmediate(resolve));
}

function makeKeyEvent(target, key, overrides = {}) {
  const event = {
    type: 'keydown',
    target,
    key,
    isComposing: false,
    keyCode: 0,
    metaKey: false,
    ctrlKey: false,
    altKey: false,
    defaultPrevented: false,
    preventDefault() {
      this.defaultPrevented = true;
    },
    ...overrides,
  };
  return event;
}

function makeBriefPayload() {
  return {
    tracks: [{name: 'core', count: 2, open_items: 1}],
    pending: 2,
    needs_you: [
      {
        id: 'I001',
        post_id: 'P0001',
        kind: 'review',
        status: 'OPEN',
        body: 'Verify retry behavior',
        author: 'agent',
        recipient: 'human',
        updated_at: '2026-12-24T12:00:00Z',
      },
    ],
    waiting: [
      {
        id: 'I002',
        post_id: 'P0001',
        kind: 'review',
        status: 'CLAIMED',
        body: 'Confirm docs wording',
        author: 'human',
        claimant: 'agent',
        updated_at: '2026-12-24T12:05:00Z',
      },
    ],
    recent_decisions: [
      {
        id: 'P0001',
        kind: 'decision',
        track: 'core',
        title: 'Keep vanilla ES modules',
        summary: 'Zero build step and strict CSP.',
        author: 'human',
        replies: 1,
        created_at: '2026-12-24T11:00:00Z',
      },
    ],
  };
}

function makeCatchupPayload({events, cursor = 'cur-1', ackedSeq = 0, latest = 1} = {}) {
  const evs = events ?? [
    {
      op: 'post',
      target: 'P0001',
      detail: 'Created decision post',
      actor: 'agent',
      created_at: '2026-12-24T11:00:00Z',
    },
  ];
  return {
    cursor,
    acked_seq: ackedSeq,
    latest,
    events: evs,
    needs_you: [],
    waiting: [],
    pending: 2,
  };
}

function findButtonByText(root, text) {
  return root.querySelectorAll('button').find((b) => b.textContent.includes(text)) || null;
}

before(async () => {
  savedNoAutoBootDesc = Object.getOwnPropertyDescriptor(globalThis, '__ESPERANTO_NO_AUTO_BOOT__');
  savedFetchDesc = Object.getOwnPropertyDescriptor(globalThis, 'fetch');
  savedSetIntervalDesc = Object.getOwnPropertyDescriptor(globalThis, 'setInterval');
  savedClearIntervalDesc = Object.getOwnPropertyDescriptor(globalThis, 'clearInterval');
  savedSetTimeoutDesc = Object.getOwnPropertyDescriptor(globalThis, 'setTimeout');
  savedClearTimeoutDesc = Object.getOwnPropertyDescriptor(globalThis, 'clearTimeout');

  Object.defineProperty(globalThis, '__ESPERANTO_NO_AUTO_BOOT__', {
    value: true,
    configurable: true,
    writable: true,
  });

  Object.defineProperty(globalThis, 'fetch', {
    value: mockHost(async (url, options = {}) => {
      const parsedBody = typeof options.body === 'string' ? JSON.parse(options.body) : null;
      fetchCalls.push({url, method: options.method || 'GET', body: parsedBody});
      return fetchImpl(url, options, parsedBody);
    }),
    configurable: true,
    writable: true,
  });

  Object.defineProperty(globalThis, 'setInterval', {
    value: (fn, ms) => {
      const id = nextTimerId++;
      activeIntervals.set(id, {fn, ms});
      return id;
    },
    configurable: true,
    writable: true,
  });

  Object.defineProperty(globalThis, 'clearInterval', {
    value: (id) => {
      activeIntervals.delete(id);
    },
    configurable: true,
    writable: true,
  });

  Object.defineProperty(globalThis, 'setTimeout', {
    value: (fn, ms) => {
      const id = nextTimerId++;
      activeTimeouts.set(id, {fn, ms});
      return id;
    },
    configurable: true,
    writable: true,
  });

  Object.defineProperty(globalThis, 'clearTimeout', {
    value: (id) => {
      activeTimeouts.delete(id);
    },
    configurable: true,
    writable: true,
  });

  env = installDomGlobals();
  env.window.matchMedia = (query) => {
    if (!mediaQueries.has(query)) {
      const listeners = new Set();
      mediaQueries.set(query, {
        matches: false,
        media: query,
        addEventListener(type, fn) {
          if (type === 'change' && typeof fn === 'function') listeners.add(fn);
        },
        removeEventListener(type, fn) {
          if (type === 'change') listeners.delete(fn);
        },
        dispatch(matches) {
          this.matches = matches;
          for (const fn of listeners) fn({matches, media: query});
        },
      });
    }
    return mediaQueries.get(query);
  };
  hydrateIndexDom();

  drafts = await import('../static/drafts.js');
  preferences = await import('../static/preferences.js');
  app = await import('../static/app.js');
});

afterEach(() => {
  if (env?.modal?.open) {
    env.modal.close();
  }
  env?.localStorage?.clear();
});

after(() => {
  activeIntervals.clear();
  activeTimeouts.clear();

  const restoreGlobal = (key, desc) => {
    if (desc) {
      Object.defineProperty(globalThis, key, desc);
    } else {
      delete globalThis[key];
    }
  };
  restoreGlobal('__ESPERANTO_NO_AUTO_BOOT__', savedNoAutoBootDesc);
  restoreGlobal('fetch', savedFetchDesc);
  restoreGlobal('setInterval', savedSetIntervalDesc);
  restoreGlobal('clearInterval', savedClearIntervalDesc);
  restoreGlobal('setTimeout', savedSetTimeoutDesc);
  restoreGlobal('clearTimeout', savedClearTimeoutDesc);

  env?.restore();
});

test('parseHash handles routes, percent-encoding, casing, malformed escapes, and fallbacks', () => {
  assert.deepEqual(app.parseHash(''), {view: 'overview', arg: ''});
  assert.deepEqual(app.parseHash('#overview'), {view: 'overview', arg: ''});
  assert.deepEqual(app.parseHash('#posts'), {view: 'posts', arg: ''});
  assert.deepEqual(app.parseHash('#reviews'), {view: 'reviews', arg: ''});
  assert.deepEqual(app.parseHash('#reviews/p0001'), {view: 'reviews', arg: 'P0001'});
  assert.deepEqual(app.parseHash('#catchup'), {view: 'catchup', arg: ''});
  assert.deepEqual(app.parseHash('#drafts'), {view: 'drafts', arg: ''});
  assert.deepEqual(app.parseHash('#track/search%20v2'), {view: 'track', arg: 'search v2'});
  assert.deepEqual(app.parseHash('#search/%E4%B8%AD%E6%96%87'), {view: 'search', arg: '中文'});
  assert.deepEqual(app.parseHash('#project/scope%2FA/post/p0001'),
      {view: 'post', arg: 'P0001', projectID: 'scope/A'});
  assert.deepEqual(app.parseHash('#project/scope/item/I001'),
      {view: 'item', arg: 'I001', projectID: 'scope'});
  for (const broken of ['#project//post/P0001', '#project/%/item/I001', '#project/a/post/i001']) {
    assert.equal(app.parseHash(broken).view, 'invalid-link');
  }
  assert.deepEqual(app.parseHash('#post/p0001'), {view: 'post', arg: 'P0001'});
  assert.deepEqual(app.parseHash('#item/i001'), {view: 'item', arg: 'I001'});
  assert.deepEqual(app.parseHash('#track/%ZZ'), {view: 'track', arg: '%ZZ'});
  assert.deepEqual(app.parseHash('#unknown/route'), {view: 'overview', arg: ''});
  assert.deepEqual(app.parseHash('#post/'), {view: 'overview', arg: ''});
  assert.deepEqual(app.parseHash('#not-a-route'), {view: 'overview', arg: ''});
});

test('isEditableTarget detects editable elements and ignores non-editable/non-Element targets', () => {
  const input = env.document.createElement('input');
  const textarea = env.document.createElement('textarea');
  const select = env.document.createElement('select');
  const lowerInput = env.document.createElement('input');
  lowerInput.tagName = 'input';

  const editableDiv = env.document.createElement('div');
  editableDiv.isContentEditable = true;
  const plainDiv = env.document.createElement('div');
  const button = env.document.createElement('button');

  assert.equal(app.isEditableTarget(input), true);
  assert.equal(app.isEditableTarget(textarea), true);
  assert.equal(app.isEditableTarget(select), true);
  assert.equal(app.isEditableTarget(lowerInput), true);
  assert.equal(app.isEditableTarget(editableDiv), true);

  assert.equal(app.isEditableTarget(plainDiv), false);
  assert.equal(app.isEditableTarget(button), false);
  assert.equal(app.isEditableTarget({tagName: 'INPUT', isContentEditable: true}), false);
  assert.equal(app.isEditableTarget(null), false);
  assert.equal(app.isEditableTarget(undefined), false);
});

test('applyTheme sets light/dark dataset attribute and deletes it for system or unknown', () => {
  const root = env.document.documentElement;

  app.applyTheme('light');
  assert.equal(root.dataset.theme, 'light');

  app.applyTheme('dark');
  assert.equal(root.dataset.theme, 'dark');

  app.applyTheme('system');
  assert.equal('theme' in root.dataset, false);

  app.applyTheme('dark');
  assert.equal(root.dataset.theme, 'dark');
  app.applyTheme('solarized');
  assert.equal('theme' in root.dataset, false);
});

test('boot signs in, renders overview, and retries ACK with identical request_id', async () => {
  fetchCalls.length = 0;

  await app.boot();

  assert.equal(env.elementsById.get('host').textContent, '127.0.0.1:8080');
  assert.equal(env.elementsById.get('loading').hidden, true);
  assert.equal(env.elementsById.get('sign-in').hidden, false);
  assert.equal(env.document.activeElement, env.elementsById.get('token'));

  // All [data-icon] elements should now contain a hydrated SVG child.
  const iconNodes = env.document.querySelectorAll('[data-icon]');
  assert.ok(iconNodes.length >= 6);
  for (const node of iconNodes) {
    assert.equal(node.children.length, 1);
    assert.equal(node.children[0].tagName, 'svg');
  }

  let ackAttempt = 0;
  fetchImpl = async (url, options, body) => {
    if (url === '/api/v1/session' && options.method === 'POST') {
      assert.equal(body.token, 'test-code');
      return jsonResponse(200, {
        session_token: 'sess-123',
        project: {id: 'proj-1', name: 'Esperanto'},
        ephemeral: true,
      });
    }
    if (url === '/api/v1/execute' && body.op === 'brief') {
      return jsonResponse(200, makeBriefPayload());
    }
    if (url === '/api/v1/execute' && body.op === 'catchup') {
      return jsonResponse(200, makeCatchupPayload(
        ackAttempt >= 2 ? {events: [], cursor: 'cur-1', ackedSeq: 1, latest: 1} : {},
      ));
    }
    if (url === '/api/v1/execute' && body.op === 'ack') {
      ackAttempt += 1;
      if (ackAttempt === 1) {
        return jsonResponse(500, {error: {code: 'internal', message: 'disk busy'}});
      }
      return jsonResponse(200, {ok: true});
    }
    throw new Error(`Unexpected request: ${options.method} ${url} ${JSON.stringify(body)}`);
  };

  env.elementsById.get('token').value = 'test-code';
  env.elementsById.get('sign-in').dispatchEvent({type: 'submit'});
  await flushAsync();

  assert.equal(env.elementsById.get('entrance').hidden, true);
  assert.equal(env.elementsById.get('workspace').hidden, false);
  assert.equal(env.elementsById.get('project-name').textContent, 'Esperanto');
  assert.equal(env.elementsById.get('view-title').textContent, 'Overview');
  assert.equal(activeIntervals.size, 1);

  const rowsEl = env.elementsById.get('rows');
  assert.equal(rowsEl.querySelectorAll('.row-card').length, 3);

  // Overview is only a preview. Its cursor must never be acknowledged here.
  assert.equal(findButtonByText(rowsEl, 'Mark changes read (ACK)'), null);
  findButtonByText(rowsEl, 'Open Catchup').click();
  assert.equal(env.location.hash, '#catchup');
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();

  // First ACK fails with HTTP 500 -> banner visible.
  const ackBtn1 = findButtonByText(rowsEl, 'Mark changes read (ACK)');
  assert.ok(ackBtn1, 'Expected ACK button in Catchup');
  assert.equal(ackBtn1.disabled, false);
  ackBtn1.click();
  await flushAsync();

  assert.equal(env.elementsById.get('sync-message').hidden, false);
  assert.match(env.elementsById.get('sync-label').textContent, /disk busy/);

  // Retry ACK -> MUST send the exact same request_id and succeed.
  const ackBtn2 = findButtonByText(rowsEl, 'Mark changes read (ACK)');
  assert.ok(ackBtn2, 'Expected ACK button still present after failure');
  ackBtn2.click();
  await flushAsync();

  const ackCalls = fetchCalls.filter((c) => c.body?.op === 'ack');
  assert.equal(ackCalls.length, 2);
  assert.ok(ackCalls[0].body.request_id, 'First ACK should include request_id');
  assert.equal(
    ackCalls[1].body.request_id,
    ackCalls[0].body.request_id,
    'Retry ACK must reuse the exact same request_id for idempotency',
  );
  assert.equal(env.elementsById.get('sync-message').hidden, true);
  assert.equal(env.elementsById.get('sync-label').textContent, '');
  env.location.hash = '#overview';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();
});

test('keyboard shortcuts handle j/k, /, Escape in search, ?, and IME/target/overlay guards', () => {
  const rowsEl = env.elementsById.get('rows');
  const searchInput = env.elementsById.get('search-query');
  const nav = env.elementsById.get('navigation');
  const cards = rowsEl.querySelectorAll('.row-card');
  assert.ok(cards.length >= 2);

  // Ignored during IME composition (isComposing and keyCode 229).
  const composingEvt = makeKeyEvent(env.document.body, '?', {isComposing: true});
  env.document.dispatchEvent(composingEvt);
  assert.equal(env.modal.open, false);
  assert.equal(composingEvt.defaultPrevented, false);

  const ime229Evt = makeKeyEvent(env.document.body, '?', {keyCode: 229});
  env.document.dispatchEvent(ime229Evt);
  assert.equal(env.modal.open, false);
  assert.equal(ime229Evt.defaultPrevented, false);

  // Ignored when targeting <input> or <textarea>.
  const textarea = env.document.createElement('textarea');
  env.document.dispatchEvent(makeKeyEvent(searchInput, '?'));
  env.document.dispatchEvent(makeKeyEvent(textarea, '?'));
  assert.equal(env.modal.open, false);

  // Ignored while #navigation drawer is open.
  nav.open = true;
  env.document.dispatchEvent(makeKeyEvent(env.document.body, '?'));
  assert.equal(env.modal.open, false);
  nav.open = false;

  // j / k move .keyboard-focus across .row-card elements.
  env.document.dispatchEvent(makeKeyEvent(env.document.body, 'j'));
  assert.equal(cards[0].classList.contains('keyboard-focus'), true);
  assert.equal(cards[1].classList.contains('keyboard-focus'), false);
  assert.equal(cards[0].scrollIntoViewCount, 1);

  env.document.dispatchEvent(makeKeyEvent(env.document.body, 'j'));
  assert.equal(cards[0].classList.contains('keyboard-focus'), false);
  assert.equal(cards[1].classList.contains('keyboard-focus'), true);

  env.document.dispatchEvent(makeKeyEvent(env.document.body, 'k'));
  assert.equal(cards[0].classList.contains('keyboard-focus'), true);
  assert.equal(cards[1].classList.contains('keyboard-focus'), false);

  // '/' focuses #search-query.
  const slashEvt = makeKeyEvent(env.document.body, '/');
  env.document.dispatchEvent(slashEvt);
  assert.equal(slashEvt.defaultPrevented, true);
  assert.equal(env.document.activeElement, searchInput);

  // Escape inside #search-query blurs input while preserving query and preventing default.
  searchInput.value = '保留中文 query';
  const escEvt = makeKeyEvent(searchInput, 'Escape');
  searchInput.dispatchEvent(escEvt);
  assert.equal(escEvt.defaultPrevented, true);
  assert.equal(searchInput.blurredCount, 1);
  assert.equal(env.document.activeElement, null);
  assert.equal(searchInput.value, '保留中文 query');

  // '?' opens shortcuts modal.
  const helpEvt = makeKeyEvent(env.document.body, '?');
  env.document.dispatchEvent(helpEvt);
  assert.equal(helpEvt.defaultPrevented, true);
  assert.equal(env.modal.open, true);

  // Shortcuts ignored while #modal is open.
  const blockedSlash = makeKeyEvent(env.document.body, '/');
  env.document.dispatchEvent(blockedSlash);
  assert.equal(blockedSlash.defaultPrevented, false);
  assert.notEqual(env.document.activeElement, searchInput);

  env.modal.close();
  assert.equal(env.modal.open, false);
});

test('drafts view defers refresh while modal is open and renders after modal closes', async () => {
  env.location.hash = '#drafts';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();

  const rowsEl = env.elementsById.get('rows');
  assert.equal(env.elementsById.get('view-title').textContent, 'Drafts');
  assert.equal(rowsEl.querySelectorAll('.draft-card').length, 0);

  env.modal.showModal();
  assert.equal(env.modal.open, true);

  drafts.saveDraft('proj-1', 'human', 'post:new', {
    mode: 'post',
    title: 'Deferred draft title',
    body: 'Saved while modal was open',
  });
  await flushAsync();

  // Must NOT re-render the list while modal is open.
  assert.equal(rowsEl.querySelectorAll('.draft-card').length, 0);

  env.modal.close();
  await flushAsync();

  // After modal close, deferred refresh runs via microtask.
  const cards = rowsEl.querySelectorAll('.draft-card');
  assert.equal(cards.length, 1);
  assert.match(cards[0].textContent, /Deferred draft title/);
});

test('drafts view Resume opens respond modal for new and legacy respond drafts with replyBody snippet', async () => {
  drafts.clearDraft('proj-1', 'human', 'post:new');

  const showTargets = [];
  fetchImpl = async (url, options, body) => {
    if (url === '/api/v1/execute' && body.op === 'show') {
      showTargets.push(body.target);
      return jsonResponse(200, {
        item: {
          id: body.target,
          post_id: 'P0001',
          track: 'core',
          status: 'OPEN',
          version: 3,
          verified: false,
        },
      });
    }
    throw new Error(`Unexpected request: ${options.method} ${url} ${JSON.stringify(body)}`);
  };

  for (const [label, draftData] of [
    ['new format', {
      mode: 'respond',
      respondMode: 'new',
      itemID: 'I0020',
      postID: 'P0001',
      replyBody: 'New format reply snippet',
    }],
    ['legacy format', {
      mode: 'new',
      itemID: 'I0021',
      postID: 'P0001',
      replyBody: 'Legacy format reply snippet',
    }],
  ]) {
    drafts.saveDraft('proj-1', 'human', `respond:${draftData.itemID}`, draftData);
    env.location.hash = '#drafts';
    env.window.dispatchEvent({type: 'hashchange'});
    await flushAsync();

    const rowsEl = env.elementsById.get('rows');
    const card = rowsEl.querySelectorAll('.draft-card').find(
      (c) => c.textContent.includes(draftData.itemID),
    );
    assert.ok(card, `Expected draft card for ${label}`);
    assert.ok(card.textContent.includes(draftData.replyBody), `Expected replyBody snippet for ${label}`);
    assert.equal(card.querySelector('.tag.kind').textContent, 'respond', `Expected normalized respond tag for ${label}`);

    const resumeBtn = findButtonByText(card, 'Resume');
    assert.ok(resumeBtn);
    resumeBtn.click();
    await flushAsync();

    assert.equal(env.modal.open, true, `Expected respond modal open for ${label}`);
    assert.match(env.modal.querySelector('.modal-title').textContent, new RegExp(`Respond to ${draftData.itemID}`));
    const tablist = env.modal.querySelector('[role="tablist"][aria-label="Response mode"]');
    const [, tabNew] = tablist.querySelectorAll('[role="tab"]');
    const newPane = env.modal.querySelectorAll('*').find((el) => el.id === tabNew.getAttribute('aria-controls'));
    assert.equal(tabNew.getAttribute('aria-selected'), 'true', `Expected Write new reply selected for ${label}`);
    assert.equal(newPane.hidden, false, `Expected Write new reply panel visible for ${label}`);
    assert.equal(env.modal.querySelector('textarea').value, draftData.replyBody);
    env.modal.close();
    await flushAsync();
    drafts.clearDraft('proj-1', 'human', `respond:${draftData.itemID}`);
  }

  assert.deepEqual(showTargets, ['I0020', 'I0021']);

  // Whitespace-only replyBody falls back to draft.note in the snippet.
  drafts.saveDraft('proj-1', 'human', 'respond:I0022', {
    mode: 'respond',
    respondMode: 'new',
    itemID: 'I0022',
    postID: 'P0001',
    replyBody: '   \n\t  ',
    note: 'Fallback note snippet',
  });
  // Missing itemID on a mode: 'respond' draft shows #sync-message error instead of opening compose modal.
  drafts.saveDraft('proj-1', 'human', 'broken:slot', {
    mode: 'respond',
    note: 'Orphan respond draft',
  });

  env.location.hash = '#drafts';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();

  const rowsEl = env.elementsById.get('rows');
  const noteCard = rowsEl.querySelectorAll('.draft-card').find((c) => c.textContent.includes('I0022'));
  assert.ok(noteCard);
  assert.ok(noteCard.textContent.includes('Fallback note snippet'));

  const orphanCard = rowsEl.querySelectorAll('.draft-card').find((c) => c.textContent.includes('Orphan respond draft'));
  assert.ok(orphanCard);
  findButtonByText(orphanCard, 'Resume').click();
  await flushAsync();
  assert.equal(env.modal.open, false);
  assert.equal(env.elementsById.get('sync-message').hidden, false);
  assert.match(env.elementsById.get('sync-label').textContent, /missing its item ID/i);
});

test('posts view toggles Active/Include superseded chips and shows page controls', async () => {
  fetchCalls.length = 0;
  fetchImpl = async (url, options, body) => {
    if (url === '/api/v1/execute' && body.op === 'list_posts') {
      const includeHistory = Boolean(body.include_history);
      return jsonResponse(200, {
        pending: 1,
        more: true,
        total: 120,
        posts: [
          {
            id: includeHistory ? 'P0002' : 'P0001',
            kind: 'note',
            track: 'core',
            title: includeHistory ? 'Historical post' : 'Active post',
            author: 'human',
            superseded_by: includeHistory ? 'P0003' : '',
            created_at: '2026-12-24T12:00:00Z',
          },
        ],
      });
    }
    throw new Error(`Unexpected request: ${options.method} ${url} ${JSON.stringify(body)}`);
  };

  env.location.hash = '#posts';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();

  const filtersEl = env.elementsById.get('filters');
  const rowsEl = env.elementsById.get('rows');
  assert.equal(env.elementsById.get('view-title').textContent, 'Posts');

  const activeChip = findButtonByText(filtersEl, 'Active');
  const supersededChip = findButtonByText(filtersEl, 'Include superseded');
  assert.ok(activeChip && supersededChip);
  assert.equal(activeChip.getAttribute('aria-pressed'), 'true');
  assert.equal(supersededChip.getAttribute('aria-pressed'), 'false');
  assert.equal(filtersEl.querySelector('.page-range').textContent, '1–1 of 120');

  supersededChip.click();
  await flushAsync();

  const listCalls = fetchCalls.filter((c) => c.body?.op === 'list_posts');
  assert.equal(listCalls.length, 2);
  assert.equal(listCalls[0].body.include_history, false);
  assert.equal(listCalls[1].body.include_history, true);
  assert.equal(findButtonByText(filtersEl, 'Include superseded').getAttribute('aria-pressed'), 'true');
  assert.equal(findButtonByText(filtersEl, 'Active').getAttribute('aria-pressed'), 'false');
  assert.match(rowsEl.textContent, /Historical post/);
  assert.equal(filtersEl.querySelector('.page-range').textContent, '1–1 of 120');

  const arrows = () => filtersEl.querySelector('.pagination').querySelectorAll('button');
  assert.equal(arrows()[0].disabled, true);
  arrows()[1].click();
  await flushAsync();
  assert.equal(filtersEl.querySelector('.page-range').textContent, '2–2 of 120');
  assert.equal(arrows()[0].disabled, false);
  assert.equal(filtersEl.querySelectorAll('.pagination').length, 1);

  // Changing the filter resets the offset.
  findButtonByText(filtersEl, 'Active').click();
  await flushAsync();
  const listCallsAfter = fetchCalls.filter((c) => c.body?.op === 'list_posts');
  assert.equal(listCallsAfter.length, 4);
  assert.equal(listCallsAfter[2].body.offset, 1);
  assert.equal(listCallsAfter[2].body.include_history, true);
  assert.equal(listCallsAfter[3].body.offset, 0);
  assert.equal(listCallsAfter[3].body.include_history, false);
});

function chooseReviewView(filters, id) {
  const select = filters.querySelector('select');
  select.value = id;
  select.dispatchEvent({type: 'change'});
}

test('reviews view applies filter chips and offers a next page when more is true', async () => {
  fetchCalls.length = 0;
  fetchImpl = async (url, options, body) => {
    if (url === '/api/v1/execute' && body.op === 'list_items') {
      return jsonResponse(200, {
        pending: 3,
        more: true,
        total: 250,
        items: [
          {
            id: 'I0101',
            post_id: 'P0001',
            kind: 'review',
            status: body.status || 'OPEN',
            body: `Filtered item (${body.filter || body.status})`,
            author: 'agent',
            verified: false,
            ...(body.filter === 'unverified' ? {verified_by: 'human', evidence_id: 'P0002'} : {}),
            updated_at: '2026-12-24T12:00:00Z',
          },
        ],
      });
    }
    throw new Error(`Unexpected request: ${options.method} ${url} ${JSON.stringify(body)}`);
  };

  env.location.hash = '#reviews';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();

  const filtersEl = env.elementsById.get('filters');
  const rowsEl = env.elementsById.get('rows');
  assert.equal(env.elementsById.get('view-title').textContent, 'Reviews');
  assert.equal(filtersEl.querySelector('.page-range').textContent, '1–1 of 250');

  chooseReviewView(filtersEl, 'unverified');
  await flushAsync();
  const reverifyTag = rowsEl.querySelector('.tag.reverify');
  assert.ok(reverifyTag, 'expected tag.reverify for previously verified item under Unverified filter');
  assert.equal(reverifyTag.textContent, 'Needs re-verify');

  chooseReviewView(filtersEl, 'CLAIMED');
  await flushAsync();

  chooseReviewView(filtersEl, 'RESOLVED');
  await flushAsync();

  findButtonByText(filtersEl, 'All open').click();
  await flushAsync();

  const itemCalls = fetchCalls.filter((c) => c.body?.op === 'list_items').map((c) => c.body);
  assert.equal(itemCalls.length, 5);
  assert.equal(itemCalls[0].filter, 'open');
  assert.equal(itemCalls[0].status, undefined);
  assert.equal(itemCalls[1].filter, 'unverified');
  assert.equal(itemCalls[1].status, undefined);
  assert.equal(itemCalls[2].status, 'CLAIMED');
  assert.equal(itemCalls[2].filter, undefined);
  assert.equal(itemCalls[3].status, 'RESOLVED');
  assert.equal(itemCalls[3].filter, undefined);
  assert.equal(itemCalls[4].filter, 'open');
  assert.equal(itemCalls[4].status, undefined);
});

test('catchup view shows truncated banner and disables ACK button when events are empty', async () => {
  let catchupEvents = [];
  fetchImpl = async (url, options, body) => {
    if (url === '/api/v1/execute' && body.op === 'catchup') {
      return jsonResponse(200, {
        cursor: 'cur-2',
        acked_seq: 5,
        latest: 9,
        truncated: true,
        omitted: 7,
        more: true,
        events: catchupEvents,
        needs_you: [],
        waiting: [],
        pending: 0,
      });
    }
    throw new Error(`Unexpected request: ${options.method} ${url} ${JSON.stringify(body)}`);
  };

  env.location.hash = '#catchup';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();

  const rowsEl = env.elementsById.get('rows');
  assert.equal(env.elementsById.get('view-title').textContent, 'Catchup');
  assert.match(rowsEl.textContent, /Response truncated \(7 omitted\)/);

  const emptyAckBtn = findButtonByText(rowsEl, 'No events shown');
  assert.ok(emptyAckBtn, 'A truncated event page must not report All caught up');
  assert.equal(emptyAckBtn.disabled, true);

  // Now return non-empty events: ACK button must switch label and be enabled.
  catchupEvents = [
    {
      op: 'post',
      target: 'P0009',
      detail: 'New post event',
      actor: 'agent',
      created_at: '2026-12-24T12:10:00Z',
    },
  ];
  env.elementsById.get('refresh').click();
  await flushAsync();

  const activeAckBtn = findButtonByText(rowsEl, 'Mark changes read (ACK)');
  assert.ok(activeAckBtn, 'Expected enabled ACK button when events are non-empty');
  assert.equal(activeAckBtn.disabled, false);
  assert.match(rowsEl.textContent, /Response truncated \(7 omitted\)/);
});

test('the next page can be acknowledged immediately after a successful ACK', async () => {
  const cursors = [];
  fetchImpl = async (url, options, body) => {
    if (body.op === 'ack') {
      cursors.push(body.cursor);
      return jsonResponse(200, {ok: true});
    }
    assert.equal(body.op, 'catchup');
    return jsonResponse(200, {
      events: cursors.length < 2 ? [{op: 'post', target: 'P0001'}] : [],
      cursor: 'cursor-' + cursors.length,
      more: cursors.length === 0,
    });
  };

  env.location.hash = '#catchup';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();
  const rows = env.elementsById.get('rows');
  for (let i = 0; i < 2; i++) {
    const ack = findButtonByText(rows, 'Mark changes read (ACK)');
    assert.equal(ack.disabled, false);
    ack.click();
    await flushAsync();
  }
  assert.deepEqual(cursors, ['cursor-0', 'cursor-1']);
  assert.equal(findButtonByText(rows, 'All caught up').disabled, true);
});

test('track view toggles Active/Include superseded/Items chips and Edit track opens track modal', async () => {
  fetchCalls.length = 0;
  fetchImpl = async (url, options, body) => {
    if (url === '/api/v1/execute' && body.op === 'list_tracks') {
      return jsonResponse(200, {
        pending: 1,
        tracks: [
          {
            name: 'core',
            headline: 'Core architecture',
            next_step: 'Ship tests',
            state: 'active',
            count: 2,
            open_items: 1,
          },
        ],
      });
    }
    if (url === '/api/v1/execute' && body.op === 'list_posts') {
      return jsonResponse(200, {
        posts: [
          {
            id: 'P0001',
            kind: 'note',
            track: body.track,
            title: body.include_history ? 'Track history post' : 'Track active post',
            author: 'human',
            created_at: '2026-12-24T12:00:00Z',
          },
        ],
      });
    }
    if (url === '/api/v1/execute' && body.op === 'list_items') {
      return jsonResponse(200, {
        items: [
          {
            id: 'I0201',
            post_id: 'P0001',
            kind: 'action',
            status: 'OPEN',
            body: 'Track review item',
            author: 'agent',
            verified: false,
            updated_at: '2026-12-24T12:00:00Z',
          },
        ],
      });
    }
    throw new Error(`Unexpected request: ${options.method} ${url} ${JSON.stringify(body)}`);
  };

  env.location.hash = '#track/core';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();

  const filtersEl = env.elementsById.get('filters');
  const rowsEl = env.elementsById.get('rows');
  assert.equal(env.elementsById.get('view-title').textContent, '#core');
  assert.match(rowsEl.textContent, /Core architecture/);
  assert.match(rowsEl.textContent, /Track active post/);

  findButtonByText(filtersEl, 'Include superseded').click();
  await flushAsync();
  assert.match(rowsEl.textContent, /Track history post/);

  findButtonByText(filtersEl, 'Items').click();
  await flushAsync();
  assert.match(rowsEl.textContent, /Track review item/);

  findButtonByText(filtersEl, 'Active').click();
  await flushAsync();
  assert.match(rowsEl.textContent, /Track active post/);

  const postCalls = fetchCalls.filter((c) => c.body?.op === 'list_posts');
  const itemCalls = fetchCalls.filter((c) => c.body?.op === 'list_items');
  assert.equal(postCalls.length, 3);
  assert.equal(postCalls[0].body.track, 'core');
  assert.equal(postCalls[0].body.include_history, false);
  assert.equal(postCalls[1].body.include_history, true);
  assert.equal(postCalls[2].body.include_history, false);
  assert.equal(itemCalls.length, 1);
  assert.equal(itemCalls[0].body.track, 'core');

  // Edit track opens openTrackModal pre-populated with track metadata.
  const editBtn = findButtonByText(rowsEl, 'Edit track');
  assert.ok(editBtn);
  editBtn.click();
  assert.equal(env.modal.open, true);
  assert.match(env.modal.querySelector('.modal-title').textContent, /Edit track #core/i);
  env.modal.close();
  await flushAsync();
});

test('search view saves/removes search in sidebar #saved and clear-search returns to overview', async () => {
  fetchCalls.length = 0;
  fetchImpl = async (url, options, body) => {
    if (url === '/api/v1/execute' && body.op === 'search') {
      return jsonResponse(200, {
        total: 1,
        posts: [
          {
            id: 'P0003',
            kind: 'note',
            track: 'core',
            title: `Match for ${body.query}`,
            author: 'human',
            created_at: '2026-12-24T12:00:00Z',
          },
        ],
      });
    }
    if (url === '/api/v1/execute' && body.op === 'brief') {
      return jsonResponse(200, makeBriefPayload());
    }
    if (url === '/api/v1/execute' && body.op === 'catchup') {
      return jsonResponse(200, makeCatchupPayload({events: []}));
    }
    throw new Error(`Unexpected request: ${options.method} ${url} ${JSON.stringify(body)}`);
  };

  env.location.hash = '#search/idempotency';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();

  const filtersEl = env.elementsById.get('filters');
  const savedEl = env.elementsById.get('saved');
  const searchInput = env.elementsById.get('search-query');
  const clearBtn = env.elementsById.get('clear-search');

  assert.equal(env.elementsById.get('view-title').textContent, 'Search: idempotency');
  assert.equal(searchInput.value, 'idempotency');
  assert.equal(clearBtn.hidden, false);

  // Include history chip sends include_history: true.
  const historyChip = findButtonByText(filtersEl, 'Include history');
  assert.ok(historyChip);
  historyChip.click();
  await flushAsync();
  const searchCalls = fetchCalls.filter((c) => c.body?.op === 'search');
  assert.equal(searchCalls.length, 2);
  assert.equal(searchCalls[0].body.include_history, false);
  assert.equal(searchCalls[1].body.include_history, true);
  assert.equal(findButtonByText(filtersEl, 'Include history').getAttribute('aria-pressed'), 'true');
  findButtonByText(filtersEl, 'Current').click();
  await flushAsync();

  // Save search updates sidebar #saved and toggles chip to Saved.
  const saveChip = findButtonByText(filtersEl, 'Save search');
  assert.ok(saveChip);
  saveChip.click();
  await flushAsync();

  assert.equal(findButtonByText(filtersEl, 'Saved').getAttribute('aria-pressed'), 'true');
  assert.match(savedEl.textContent, /Saved searches/);
  assert.match(savedEl.textContent, /idempotency/);

  // Clicking the remove saved-search × button clears it from #saved and resets chip.
  const rmBtn = savedEl.querySelector('button[aria-label="Remove saved search idempotency"]');
  assert.ok(rmBtn);
  let stopped = false;
  rmBtn.dispatchEvent({
    type: 'click',
    target: rmBtn,
    stopPropagation() {
      stopped = true;
    },
  });
  await flushAsync();
  assert.equal(stopped, true);

  assert.equal(savedEl.textContent, '');
  assert.ok(findButtonByText(filtersEl, 'Save search'));
  assert.equal(findButtonByText(filtersEl, 'Save search').getAttribute('aria-pressed'), 'false');

  // Clicking #clear-search clears input, hides button, and navigates back to #overview.
  clearBtn.click();
  assert.equal(searchInput.value, '');
  assert.equal(clearBtn.hidden, true);
  assert.equal(env.location.hash, '#overview');
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();
  assert.equal(env.elementsById.get('view-title').textContent, 'Overview');
});

test('mobile drawer moves #rail into #navigation on open and restores to #rail-slot on close', () => {
  const nav = env.elementsById.get('navigation');
  const rail = env.elementsById.get('rail');
  const slot = env.elementsById.get('rail-slot');

  assert.equal(rail.parentElement, slot);
  assert.equal(nav.open, false);

  env.elementsById.get('open-menu').click();
  assert.equal(nav.open, true);
  assert.equal(rail.parentElement, nav);

  env.elementsById.get('close-menu').click();
  assert.equal(nav.open, false);
  assert.equal(rail.parentElement, slot);
});

test('401 API response returns to sign-in, stops heartbeat, and hides workspace', async () => {
  assert.equal(activeIntervals.size, 1);
  assert.equal(env.elementsById.get('workspace').hidden, false);

  fetchImpl = async () => jsonResponse(401, {
    error: {code: 'unauthorized', message: 'Session expired'},
  });
  env.location.hash = '#overview';
  env.window.dispatchEvent({type: 'hashchange'});

  await flushAsync();

  assert.equal(activeIntervals.size, 0);
  assert.equal(env.elementsById.get('workspace').hidden, true);
  assert.equal(env.elementsById.get('entrance').hidden, false);
  assert.equal(env.elementsById.get('sign-in').hidden, false);
  assert.match(env.elementsById.get('sign-in-error').textContent, /session expired/i);
  assert.equal(env.elementsById.get('token').value, '');
  assert.equal(env.document.activeElement, env.elementsById.get('token'));
});

test('401 on show when resuming a revise draft triggers returnToSignIn instead of opening compose modal', async () => {
  fetchImpl = async (url, options, body) => {
    if (url === '/api/v1/session' && options.method === 'POST') {
      return jsonResponse(200, {
        session_token: 'sess-revise-401',
        project: {id: 'proj-1', name: 'Esperanto'},
        ephemeral: true,
      });
    }
    if (url === '/api/v1/execute' && body.op === 'brief') {
      return jsonResponse(200, makeBriefPayload());
    }
    if (url === '/api/v1/execute' && body.op === 'catchup') {
      return jsonResponse(200, makeCatchupPayload({events: []}));
    }
    if (url === '/api/v1/execute' && body.op === 'show') {
      return jsonResponse(401, {error: {code: 'unauthorized', message: 'Session expired'}});
    }
    throw new Error(`Unexpected request: ${options.method} ${url} ${JSON.stringify(body)}`);
  };

  env.elementsById.get('token').value = 'test-code';
  env.elementsById.get('sign-in').dispatchEvent({type: 'submit'});
  await flushAsync();
  assert.equal(env.elementsById.get('workspace').hidden, false);

  drafts.saveDraft('proj-1', 'human', 'revise:P0044', {
    mode: 'revise',
    targetID: 'P0044',
    title: 'Revised title',
    body: 'Revised body',
    pendingExpectedVersion: 2,
  });
  env.location.hash = '#drafts';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();

  const card = env.elementsById.get('rows').querySelectorAll('.draft-card').find(
    (c) => c.textContent.includes('P0044'),
  );
  assert.ok(card);
  findButtonByText(card, 'Resume').click();
  await flushAsync();

  assert.equal(env.modal.open, false);
  assert.equal(activeIntervals.size, 0);
  assert.equal(env.elementsById.get('workspace').hidden, true);
  assert.equal(env.elementsById.get('entrance').hidden, false);
  assert.match(env.elementsById.get('sign-in-error').textContent, /session expired/i);
});

async function signInWithDefaultOverview(sessionToken = 'sess-detail-test') {
  fetchImpl = async (url, options, body) => {
    if (url === '/api/v1/session' && options.method === 'POST') {
      return jsonResponse(200, {
        session_token: sessionToken,
        project: {id: 'proj-1', name: 'Esperanto'},
        ephemeral: true,
      });
    }
    if (url === '/api/v1/execute' && body.op === 'brief') {
      return jsonResponse(200, makeBriefPayload());
    }
    if (url === '/api/v1/execute' && body.op === 'catchup') {
      return jsonResponse(200, makeCatchupPayload({events: []}));
    }
    throw new Error(`Unexpected request: ${options.method} ${url} ${JSON.stringify(body)}`);
  };
  env.location.hash = '#overview';
  env.elementsById.get('token').value = 'test-code';
  env.elementsById.get('sign-in').dispatchEvent({type: 'submit'});
  await flushAsync();
  assert.equal(env.elementsById.get('workspace').hidden, false);
}

test('post detail view (#post/P0001) loads show + thread and toggles full history', async () => {
  await signInWithDefaultOverview('sess-post-detail');
  fetchCalls.length = 0;

  fetchImpl = async (url, options, body) => {
    if (url === '/api/v1/execute' && body.op === 'show' && body.target === 'P0001') {
      return jsonResponse(200, {
        pending: 1,
        post: {
          id: 'P0001',
          kind: 'decision',
          track: 'core',
          title: 'Keep vanilla ES modules',
          summary: 'Zero build step and strict CSP.',
          body: 'We chose **vanilla** ES modules with strict CSP.',
          author: 'human',
          version: 2,
          created_at: '2026-12-24T11:00:00Z',
        },
        relations: [],
        items: [],
        backlinks: [],
      });
    }
    if (url === '/api/v1/execute' && body.op === 'thread' && body.target === 'P0001') {
      const posts = [
        {
          id: 'P0002',
          kind: 'reply',
          track: 'core',
          title: 'Follow-up reply',
          author: 'agent',
          created_at: '2026-12-24T11:30:00Z',
        },
      ];
      if (body.include_history) {
        posts.push({
          id: 'P0000',
          kind: 'note',
          track: 'core',
          title: 'Superseded earlier draft',
          superseded_by: 'P0001',
          author: 'human',
          created_at: '2026-12-24T10:00:00Z',
        });
      }
      return jsonResponse(200, {
        posts,
        more: false,
        omitted: 0,
      });
    }
    throw new Error(`Unexpected request: ${options.method} ${url} ${JSON.stringify(body)}`);
  };

  env.location.hash = '#project/another/post/P0001';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();
  assert.match(env.elementsById.get('reading').textContent, /another project/);
  assert.equal(env.elementsById.get('tools').children.length, 0);
  assert.equal(fetchCalls.filter(c => c.body?.op === 'show').length, 0);

  env.location.hash = '#project/proj-1/post/P0001';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();

  const workspace = env.elementsById.get('workspace');
  const tools = env.elementsById.get('tools');
  const reading = env.elementsById.get('reading');

  assert.equal(workspace.dataset.view, 'detail');
  assert.equal(env.elementsById.get('detail-title').textContent, 'P0001 · Keep vanilla ES modules');

  assert.ok(findButtonByText(tools, 'Reply'));
  assert.ok(findButtonByText(tools, 'Request review'));
  assert.ok(findButtonByText(tools, 'Revise'));
  assert.ok(findButtonByText(tools, 'Copy link'));

  assert.match(reading.textContent, /Keep vanilla ES modules/);
  assert.match(reading.textContent, /Follow-up reply/);

  const showCalls = fetchCalls.filter((c) => c.body?.op === 'show');
  const threadCalls = fetchCalls.filter((c) => c.body?.op === 'thread');
  assert.equal(showCalls.length, 1);
  assert.equal(showCalls[0].body.target, 'P0001');
  assert.equal(threadCalls.length, 1);
  assert.equal(threadCalls[0].body.target, 'P0001');
  assert.equal(threadCalls[0].body.include_history, false);

  const historyBtn = findButtonByText(reading, 'Show full history');
  assert.ok(historyBtn, 'Expected Show full history button in reading pane');
  historyBtn.click();
  await flushAsync();

  const threadCallsAfter = fetchCalls.filter((c) => c.body?.op === 'thread');
  assert.equal(threadCallsAfter.length, 2);
  assert.equal(threadCallsAfter[1].body.include_history, true);
  assert.ok(findButtonByText(reading, 'Showing full history'));
  assert.match(reading.textContent, /Superseded earlier draft/);
});

test('item detail view (#item/I001) loads show and renders item detail', async () => {
  fetchCalls.length = 0;

  fetchImpl = async (url, options, body) => {
    if (url === '/api/v1/execute' && body.op === 'show' && body.target === 'I001') {
      return jsonResponse(200, {
        pending: 1,
        item: {
          id: 'I001',
          post_id: 'P0001',
          track: 'core',
          kind: 'review',
          status: 'OPEN',
          version: 3,
          body: 'Verify retry behavior',
          author: 'agent',
          recipient: 'human',
          verified: false,
          created_at: '2026-12-24T12:00:00Z',
          updated_at: '2026-12-24T12:05:00Z',
        },
        post: {
          id: 'P0001',
          title: 'Keep vanilla ES modules',
        },
      });
    }
    throw new Error(`Unexpected request: ${options.method} ${url} ${JSON.stringify(body)}`);
  };

  env.location.hash = '#item/I001';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();

  const workspace = env.elementsById.get('workspace');
  const tools = env.elementsById.get('tools');
  const reading = env.elementsById.get('reading');

  assert.equal(workspace.dataset.view, 'detail');
  assert.equal(env.elementsById.get('detail-title').textContent, 'I001 · Review');
  assert.ok(findButtonByText(tools, 'Open P0001'));
  assert.ok(findButtonByText(tools, 'Copy link'));

  assert.match(reading.textContent, /Verify retry behavior/);
  assert.match(reading.textContent, /Source post:/);
  assert.match(reading.textContent, /Keep vanilla ES modules/);
  assert.ok(findButtonByText(reading, 'Claim'));
  assert.ok(findButtonByText(reading, 'Respond'));
  assert.ok(findButtonByText(reading, 'Resolve'));

  const showCalls = fetchCalls.filter((c) => c.body?.op === 'show');
  assert.equal(showCalls.length, 1);
  assert.equal(showCalls[0].body.target, 'I001');
});

test('a newer review refreshes its list once even if the first list read finishes last', async () => {
  let release;
  const firstRead = new Promise((resolve) => { release = resolve; });
  let listReads = 0;
  const item = {id: 'I001', post_id: 'P0001', track: 'core', kind: 'review', body: 'Check', version: 1};
  const responded = {...item, status: 'RESPONDED', version: 2};
  fetchImpl = async (url, options, body) => {
    if (body.op === 'list_items') {
      if (++listReads === 1) return firstRead;
      return jsonResponse(200, {latest: 21, pending: 1, items: [responded]});
    }
    if (body.op === 'show') return jsonResponse(200, {latest: 21, pending: 1, item: responded});
    throw new Error('Unexpected request ' + body.op);
  };
  const navigate = async (hash) => {
    env.location.hash = hash;
    env.window.dispatchEvent({type: 'hashchange'});
    await flushAsync();
  };
  await navigate('#reviews');
  await navigate('#item/I001');
  assert.equal(listReads, 1);
  release(jsonResponse(200, {latest: 20, pending: 3, items: [{...item, status: 'OPEN'}]}));
  await flushAsync();
  assert.equal(listReads, 2);
  assert.match(env.elementsById.get('rows').textContent, /Responded/);
  assert.match(env.elementsById.get('reading').textContent, /Responded/);
  await navigate('#item/I001');
  assert.equal(listReads, 2);
});

test('reader shortcuts still work with a hidden list and rapid navigation', async () => {
  const narrow = env.window.matchMedia('(max-width: 900px)');
  narrow.dispatch(true);
  const items = ['I001', 'I002'].map((id) => ({
    id, post_id: 'P0001', kind: 'review', status: 'OPEN', body: id, track: 'core', version: 1,
  }));
  fetchImpl = async (url, options, body) => {
    if (body.op === 'list_items') return jsonResponse(200, {items, latest: 24});
    if (body.op === 'show') return jsonResponse(200, {item: items[0], latest: 24});
    throw new Error('Unexpected request ' + body.op);
  };
  const changed = async () => {
    env.window.dispatchEvent({type: 'hashchange'});
    await flushAsync();
  };
  const press = (key) => env.document.dispatchEvent(makeKeyEvent(env.document.body, key));
  try {
    env.location.hash = '#reviews';
    await changed();
    env.location.hash = '#item/I001';
    await changed();
    // Both keys arrive before the next browser hashchange.
    press('j');
    assert.equal(env.location.hash, '#item/I002');
    press('k');
    assert.equal(env.location.hash, '#item/I001');
    await changed();
    press('/');
    assert.equal(env.location.hash, '#reviews');
    await changed();
    assert.equal(env.document.activeElement, env.elementsById.get('search-query'));
    env.document.activeElement.blur();
    env.location.hash = '#item/I001';
    await changed();
    press('Escape');
    await changed();
    assert.equal(env.location.hash, '#reviews');
    assert.equal(env.document.activeElement.dataset.id, 'I001');
  } finally {
    narrow.dispatch(false);
  }
});

test('mobile #go-back returns from detail view to track, search, and overview', async () => {
  fetchImpl = async (url, options, body) => {
    if (url === '/api/v1/execute' && body.op === 'list_tracks') {
      return jsonResponse(200, {
        tracks: [{name: 'core', headline: 'Core track', count: 1, open_items: 1}],
      });
    }
    if (url === '/api/v1/execute' && body.op === 'list_posts') {
      return jsonResponse(200, {posts: []});
    }
    if (url === '/api/v1/execute' && body.op === 'search') {
      return jsonResponse(200, {total: 0, posts: []});
    }
    if (url === '/api/v1/execute' && body.op === 'brief') {
      return jsonResponse(200, makeBriefPayload());
    }
    if (url === '/api/v1/execute' && body.op === 'catchup') {
      return jsonResponse(200, makeCatchupPayload({events: []}));
    }
    if (url === '/api/v1/execute' && body.op === 'show') {
      if (body.target === 'P0001') {
        return jsonResponse(200, {
          post: {id: 'P0001', kind: 'note', track: 'core', title: 'Detail post', version: 1, body: 'Hi'},
          relations: [],
          items: [],
          backlinks: [],
        });
      }
      return jsonResponse(200, {
        item: {id: 'I001', post_id: 'P0001', track: 'core', kind: 'review', status: 'OPEN', version: 1, body: 'Check'},
      });
    }
    if (url === '/api/v1/execute' && body.op === 'thread') {
      return jsonResponse(200, {posts: [], more: false, omitted: 0});
    }
    throw new Error(`Unexpected request: ${options.method} ${url} ${JSON.stringify(body)}`);
  };

  const workspace = env.elementsById.get('workspace');
  const viewTitle = env.elementsById.get('view-title');
  const goBack = env.elementsById.get('go-back');

  for (const {listHash, detailHash, expectedTitle} of [
    {listHash: '#track/core', detailHash: '#post/P0001', expectedTitle: '#core'},
    {listHash: '#search/idempotency', detailHash: '#item/I001', expectedTitle: 'Search: idempotency'},
    {listHash: '#overview', detailHash: '#post/P0001', expectedTitle: 'Overview'},
  ]) {
    env.location.hash = listHash;
    env.window.dispatchEvent({type: 'hashchange'});
    await flushAsync();
    assert.equal(workspace.dataset.view, 'list');

    env.location.hash = detailHash;
    env.window.dispatchEvent({type: 'hashchange'});
    await flushAsync();
    assert.equal(workspace.dataset.view, 'detail');

    goBack.click();
    assert.equal(workspace.dataset.view, 'list');
    assert.equal(env.location.hash, listHash);
    assert.equal(env.document.activeElement, viewTitle);

    env.window.dispatchEvent({type: 'hashchange'});
    await flushAsync();
    assert.equal(viewTitle.textContent, expectedTitle);
  }
});

test('settings via #account handles actor change, theme change, sign out, and 2-step quit', async () => {
  fetchCalls.length = 0;
  fetchImpl = async (url, options, body) => {
    if (url === '/api/v1/execute' && body.op === 'brief') {
      return jsonResponse(200, makeBriefPayload());
    }
    if (url === '/api/v1/execute' && body.op === 'catchup') {
      return jsonResponse(200, makeCatchupPayload({events: []}));
    }
    if (url === '/api/v1/session' && options.method === 'DELETE') {
      return jsonResponse(200, {ok: true});
    }
    if (url === '/api/v1/session' && options.method === 'POST') {
      return jsonResponse(200, {
        session_token: 'sess-quit-test',
        project: {id: 'proj-1', name: 'Esperanto'},
        ephemeral: true,
      });
    }
    if (url === '/api/v1/quit' && options.method === 'POST') {
      return jsonResponse(200, {ok: true});
    }
    throw new Error(`Unexpected request: ${options.method} ${url} ${JSON.stringify(body)}`);
  };

  const accountBtn = env.elementsById.get('account');
  const root = env.document.documentElement;

  // 1. onActorChange persists new actor, updates #account, refreshes view.
  accountBtn.click();
  assert.equal(env.modal.open, true);
  assert.match(env.modal.querySelector('.modal-title').textContent, /Project & author settings/i);

  const actorInput = env.modal.querySelector('input');
  actorInput.value = 'alice';
  findButtonByText(env.modal, 'Save author name').click();
  await flushAsync();

  assert.equal(env.modal.open, false);
  assert.equal(preferences.getActor('proj-1'), 'alice');
  assert.match(accountBtn.textContent, /alice/);
  const refreshedBrief = fetchCalls.filter((c) => c.body?.op === 'brief').at(-1);
  assert.ok(refreshedBrief, 'Expected view refresh brief call after actor change');
  assert.equal(refreshedBrief.body.actor, 'alice');

  // 2. onThemeChange updates document.documentElement.dataset.theme.
  accountBtn.click();
  findButtonByText(env.modal, 'Dark').click();
  assert.equal(root.dataset.theme, 'dark');
  assert.equal(preferences.getTheme(), 'dark');
  findButtonByText(env.modal, 'Light').click();
  assert.equal(root.dataset.theme, 'light');
  assert.equal(preferences.getTheme(), 'light');
  findButtonByText(env.modal, 'System').click();
  assert.equal('theme' in root.dataset, false);
  assert.equal(preferences.getTheme(), 'system');
  findButtonByText(env.modal, 'Done').click();
  assert.equal(env.modal.open, false);

  // 3. onSignOut calls DELETE /api/v1/session and returns to #sign-in.
  fetchCalls.length = 0;
  accountBtn.click();
  findButtonByText(env.modal, 'Sign out').click();
  await flushAsync();

  assert.ok(fetchCalls.some((c) => c.url === '/api/v1/session' && c.method === 'DELETE'));
  assert.equal(activeIntervals.size, 0);
  assert.equal(env.elementsById.get('workspace').hidden, true);
  assert.equal(env.elementsById.get('entrance').hidden, false);
  assert.equal(env.elementsById.get('sign-in').hidden, false);
  assert.equal(env.elementsById.get('sign-in-error').textContent, 'Signed out.');

  // 4. onQuitUI uses 2-step confirmation, calls POST /api/v1/quit, and shows stopped message.
  env.elementsById.get('token').value = 'test-code';
  env.elementsById.get('sign-in').dispatchEvent({type: 'submit'});
  await flushAsync();
  assert.equal(env.elementsById.get('workspace').hidden, false);

  fetchCalls.length = 0;
  accountBtn.click();
  const quitBtn = findButtonByText(env.modal, 'Quit local UI server');
  assert.ok(quitBtn, 'Expected Quit local UI server button for ephemeral session');

  // Step 1 arms confirmation without calling /api/v1/quit.
  quitBtn.click();
  await flushAsync();
  assert.equal(env.modal.open, true);
  assert.equal(quitBtn.textContent, 'Confirm quit local UI server');
  assert.equal(fetchCalls.some((c) => c.url === '/api/v1/quit'), false);

  // Step 2 calls POST /api/v1/quit and returns to #sign-in.
  quitBtn.click();
  await flushAsync();
  assert.ok(fetchCalls.some((c) => c.url === '/api/v1/quit' && c.method === 'POST'));
  assert.equal(activeIntervals.size, 0);
  assert.equal(env.elementsById.get('workspace').hidden, true);
  assert.equal(env.elementsById.get('entrance').hidden, false);
  assert.equal(env.elementsById.get('sign-in').hidden, false);
  assert.equal(
    env.elementsById.get('sign-in-error').textContent,
    'Local UI server stopped. You can close this tab.',
  );
});

test('navigating from #post/P0001 to #overview and signing out clean up reader selectionchange listener and reset state', async () => {
  await signInWithDefaultOverview('sess-cleanup-test');

  const threadHistoryFlags = [];
  let activeProject = {id: 'proj-1', name: 'Esperanto'};
  let briefPending = 5;

  fetchImpl = async (url, options, body) => {
    if (url === '/api/v1/session' && options.method === 'POST') {
      return jsonResponse(200, {
        session_token: `sess-${activeProject.id}`,
        project: activeProject,
        ephemeral: true,
      });
    }
    if (url === '/api/v1/execute' && body.op === 'show' && body.target === 'P0001') {
      return jsonResponse(200, {
        pending: briefPending,
        post: {
          id: 'P0001',
          kind: 'note',
          track: 'core',
          title: 'Listener cleanup post',
          body: 'Selectable body text for review.',
          author: 'human',
          version: 1,
          created_at: '2026-12-24T11:00:00Z',
        },
        relations: [],
        items: [],
        backlinks: [],
      });
    }
    if (url === '/api/v1/execute' && body.op === 'thread' && body.target === 'P0001') {
      threadHistoryFlags.push(Boolean(body.include_history));
      return jsonResponse(200, {posts: [], more: false, omitted: 0});
    }
    if (url === '/api/v1/execute' && body.op === 'list_posts') {
      return jsonResponse(200, {
        pending: briefPending,
        posts: [
          {id: 'P0001', kind: 'note', track: 'core', title: 'First post', author: 'human', created_at: '2026-12-24T11:00:00Z'},
          {id: 'P0002', kind: 'note', track: 'core', title: 'Second post', author: 'human', created_at: '2026-12-24T11:01:00Z'},
        ],
      });
    }
    if (url === '/api/v1/execute' && body.op === 'brief') {
      const payload = makeBriefPayload();
      if (briefPending === undefined) {
        delete payload.pending;
      } else {
        payload.pending = briefPending;
      }
      return jsonResponse(200, payload);
    }
    if (url === '/api/v1/execute' && body.op === 'catchup') {
      return jsonResponse(200, makeCatchupPayload({events: []}));
    }
    if (url === '/api/v1/session' && options.method === 'DELETE') {
      return jsonResponse(200, {ok: true});
    }
    throw new Error(`Unexpected request: ${options.method} ${url} ${JSON.stringify(body)}`);
  };

  const makeSelectionFor = (proseEl, text) => {
    const startContainer = proseEl.querySelector('p')?.firstChild || proseEl;
    const range = {
      commonAncestorContainer: startContainer,
      startContainer,
      startOffset: 0,
      cloneRange: () => ({
        selectNodeContents() {},
        setEnd() {},
        toString: () => '',
      }),
      toString: () => text,
    };
    return () => ({
      isCollapsed: false,
      rangeCount: 1,
      getRangeAt: () => range,
      removeAllRanges() {},
    });
  };

  const reading = env.elementsById.get('reading');
  const rows = env.elementsById.get('rows');
  const filters = env.elementsById.get('filters');
  const sections = env.elementsById.get('sections');

  // 1. Open #posts (populates #filters and #rows, sets pending=5), press 'j' twice (activeRowIndex=1).
  env.location.hash = '#posts';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();
  assert.ok(filters.children.length > 0);
  assert.ok(rows.children.length > 0);
  env.document.dispatchEvent(makeKeyEvent(env.document.body, 'j'));
  env.document.dispatchEvent(makeKeyEvent(env.document.body, 'j'));
  assert.equal(rows.querySelectorAll('.row-card')[1].classList.contains('keyboard-focus'), true);

  // 2. Open #post/P0001 -> selectionchange listener is active and reveals selectionBar.
  env.location.hash = '#post/P0001';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();
  assert.equal('_selectionAbort' in reading, false);
  const prose1 = reading.querySelector('.prose');
  const bar1 = reading.querySelector('.selection-bar');
  env.window.getSelection = makeSelectionFor(prose1, 'Selectable');
  env.document.dispatchEvent({type: 'selectionchange'});
  assert.equal(bar1.hidden, false);

  // Toggle full history so state.detailHistory becomes true.
  findButtonByText(reading, 'Show full history').click();
  await flushAsync();
  assert.deepEqual(threadHistoryFlags, [false, true]);

  // 3. Navigate to #overview -> clearReader cleans up listener.
  bar1.hidden = true;
  env.location.hash = '#overview';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();
  env.document.dispatchEvent({type: 'selectionchange'});
  assert.equal(bar1.hidden, true);
  assert.equal(reading.textContent, '');

  // 4. Re-open #post/P0001, then sign out -> returnToSignIn cleans up listener and clears DOM + state.
  env.location.hash = '#post/P0001';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();
  const prose2 = reading.querySelector('.prose');
  const bar2 = reading.querySelector('.selection-bar');
  env.window.getSelection = makeSelectionFor(prose2, 'Selectable');
  env.document.dispatchEvent({type: 'selectionchange'});
  assert.equal(bar2.hidden, false);

  bar2.hidden = true;
  env.elementsById.get('account').click();
  findButtonByText(env.modal, 'Sign out').click();
  await flushAsync();
  env.document.dispatchEvent({type: 'selectionchange'});
  assert.equal(bar2.hidden, true);
  assert.equal(reading.children.length, 0);
  assert.equal(rows.children.length, 0);
  assert.equal(filters.children.length, 0);
  assert.equal(env.elementsById.get('workspace').hidden, true);
  assert.equal(env.elementsById.get('entrance').hidden, false);

  // 5. Re-enter workspace with a second project:
  //    - location.hash was cleared on sign-out so Project Two starts on Overview
  //    - pendingCount was reset -> Reviews nav has no stale count badge of 5
  //    - detailHistory & route were reset -> navigating to #post/P0001 sends include_history: false
  //    - activeRowIndex was reset -> first 'j' press focuses row 0
  assert.equal(env.location.hash, '');
  activeProject = {id: 'proj-2', name: 'Project Two'};
  briefPending = undefined;
  threadHistoryFlags.length = 0;
  env.elementsById.get('token').value = 'test-code';
  env.elementsById.get('sign-in').dispatchEvent({type: 'submit'});
  await flushAsync();

  assert.equal(env.elementsById.get('project-name').textContent, 'Project Two');
  assert.equal(env.elementsById.get('view-title').textContent, 'Overview');
  const reviewsNav = findButtonByText(sections, 'Reviews');
  assert.equal(reviewsNav.querySelector('.nav-count'), null);

  env.document.dispatchEvent(makeKeyEvent(env.document.body, 'j'));
  assert.equal(rows.querySelectorAll('.row-card')[0].classList.contains('keyboard-focus'), true);

  env.location.hash = '#post/P0001';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();
  assert.deepEqual(threadHistoryFlags, [false]);
});

test('sign out resets cross-session listView, listArg, and all filter toggles before signing into Project B', async () => {
  let activeProject = {id: 'proj-a', name: 'Project A'};

  fetchImpl = async (url, options, body) => {
    if (url === '/api/v1/session' && options.method === 'POST') {
      return jsonResponse(200, {
        session_token: `sess-${activeProject.id}`,
        project: activeProject,
        ephemeral: true,
      });
    }
    if (url === '/api/v1/session' && options.method === 'DELETE') {
      return jsonResponse(200, {ok: true});
    }
    if (url === '/api/v1/execute' && body.op === 'brief') {
      return jsonResponse(200, makeBriefPayload());
    }
    if (url === '/api/v1/execute' && body.op === 'catchup') {
      return jsonResponse(200, makeCatchupPayload({events: []}));
    }
    if (url === '/api/v1/execute' && body.op === 'list_tracks') {
      return jsonResponse(200, {
        tracks: [{name: body.track || 'public-track', headline: 'Track', count: 1, open_items: 0}],
      });
    }
    if (url === '/api/v1/execute' && body.op === 'list_posts') {
      return jsonResponse(200, {posts: []});
    }
    if (url === '/api/v1/execute' && body.op === 'list_items') {
      return jsonResponse(200, {items: []});
    }
    if (url === '/api/v1/execute' && body.op === 'search') {
      return jsonResponse(200, {total: 0, posts: []});
    }
    if (url === '/api/v1/execute' && body.op === 'show' && body.target === 'P0001') {
      return jsonResponse(200, {
        post: {
          id: 'P0001',
          kind: 'note',
          track: 'secret-track',
          title: 'Project post',
          body: 'Body text',
          author: 'human',
          version: 1,
          created_at: '2026-12-24T11:00:00Z',
        },
        relations: [],
        items: [],
        backlinks: [],
      });
    }
    if (url === '/api/v1/execute' && body.op === 'thread' && body.target === 'P0001') {
      return jsonResponse(200, {posts: [], more: false, omitted: 0});
    }
    throw new Error(`Unexpected request: ${options.method} ${url} ${JSON.stringify(body)}`);
  };

  // Sign in to Project A.
  env.location.hash = '#overview';
  env.elementsById.get('token').value = 'code-a';
  env.elementsById.get('sign-in').dispatchEvent({type: 'submit'});
  await flushAsync();
  assert.equal(env.elementsById.get('project-name').textContent, 'Project A');

  const filters = env.elementsById.get('filters');

  // Toggle every filter state in Project A.
  env.location.hash = '#posts';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();
  findButtonByText(filters, 'Include superseded').click();
  await flushAsync();

  env.location.hash = '#reviews';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();
  chooseReviewView(filters, 'RESOLVED');
  await flushAsync();

  env.location.hash = '#search/alpha';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();
  const searchInput = env.elementsById.get('search-query');
  const clearSearch = env.elementsById.get('clear-search');
  assert.equal(searchInput.value, 'alpha');
  assert.equal(clearSearch.hidden, false);
  findButtonByText(filters, 'Include history').click();
  await flushAsync();

  env.location.hash = '#track/secret-track';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();
  findButtonByText(filters, 'Items').click();
  await flushAsync();

  // Open a detail route so location.hash stays #post/P0001 across sign-out.
  env.location.hash = '#post/P0001';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();
  assert.equal(env.elementsById.get('workspace').dataset.view, 'detail');
  assert.equal(searchInput.value, 'alpha');
  assert.equal(clearSearch.hidden, false);

  // Sign out (invokes returnToSignIn) and clears hash + header/nav state immediately.
  env.elementsById.get('account').click();
  findButtonByText(env.modal, 'Sign out').click();
  await flushAsync();
  assert.equal(env.elementsById.get('workspace').hidden, true);
  assert.equal(env.location.hash, '');
  assert.equal(searchInput.value, '');
  assert.equal(clearSearch.hidden, true);
  assert.equal(env.elementsById.get('detail-title').textContent, '');
  assert.equal(env.elementsById.get('view-title').textContent, '');
  assert.equal(env.elementsById.get('project-name').textContent, '');
  assert.equal(env.elementsById.get('mobile-project').textContent, '');
  assert.equal(env.elementsById.get('sections').children.length, 0);
  assert.equal(env.elementsById.get('tracks').children.length, 0);
  assert.equal(env.elementsById.get('saved').children.length, 0);

  // Sign in to Project B.
  activeProject = {id: 'proj-b', name: 'Project B'};
  fetchCalls.length = 0;
  env.elementsById.get('token').value = 'code-b';
  env.elementsById.get('sign-in').dispatchEvent({type: 'submit'});
  await flushAsync();

  assert.equal(env.elementsById.get('project-name').textContent, 'Project B');
  assert.equal(env.elementsById.get('view-title').textContent, 'Overview');
  assert.equal(searchInput.value, '');
  assert.equal(clearSearch.hidden, true);
  assert.ok(
    fetchCalls.some((c) => c.body?.op === 'brief'),
    'Expected refreshList() to query brief (overview) after signing into Project B',
  );
  assert.equal(
    fetchCalls.some((c) => c.body?.track === 'secret-track'),
    false,
    'Must not leak Project A track secret-track into Project B',
  );

  // Verify each list view starts with clean default filters in Project B.
  fetchCalls.length = 0;
  env.location.hash = '#posts';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();
  const postsCall = fetchCalls.find((c) => c.body?.op === 'list_posts');
  assert.ok(postsCall);
  assert.equal(postsCall.body.include_history, false);
  assert.equal(findButtonByText(filters, 'Active').getAttribute('aria-pressed'), 'true');
  assert.equal(findButtonByText(filters, 'Include superseded').getAttribute('aria-pressed'), 'false');

  fetchCalls.length = 0;
  env.location.hash = '#reviews';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();
  const reviewsCall = fetchCalls.find((c) => c.body?.op === 'list_items');
  assert.ok(reviewsCall);
  assert.equal(reviewsCall.body.filter, 'open');
  assert.equal(reviewsCall.body.status, undefined);
  assert.equal(findButtonByText(filters, 'All open').getAttribute('aria-pressed'), 'true');

  fetchCalls.length = 0;
  env.location.hash = '#search/beta';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();
  const searchCall = fetchCalls.find((c) => c.body?.op === 'search');
  assert.ok(searchCall);
  assert.equal(searchCall.body.query, 'beta');
  assert.equal(searchCall.body.include_history, false);
  assert.equal(findButtonByText(filters, 'Current').getAttribute('aria-pressed'), 'true');
  assert.equal(findButtonByText(filters, 'Include history').getAttribute('aria-pressed'), 'false');

  fetchCalls.length = 0;
  env.location.hash = '#track/public-track';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();
  const trackPostsCall = fetchCalls.find((c) => c.body?.op === 'list_posts');
  assert.ok(trackPostsCall);
  assert.equal(trackPostsCall.body.track, 'public-track');
  assert.equal(trackPostsCall.body.include_history, false);
  assert.equal(fetchCalls.some((c) => c.body?.op === 'list_items'), false);
  assert.equal(findButtonByText(filters, 'Active').getAttribute('aria-pressed'), 'true');
  assert.equal(findButtonByText(filters, 'Items').getAttribute('aria-pressed'), 'false');
});

test('onSignOut tears down UI synchronously before DELETE resolves, closes copy-fallback, and clears notice', async () => {
  let releaseLogout;
  let logoutDispatched = false;
  fetchImpl = async (url, options) => {
    if (url === '/api/v1/session' && options.method === 'POST') {
      return jsonResponse(200, {
        session_token: 'sess-fast-out',
        project: {id: 'proj-out', name: 'SignOut Project'},
        ephemeral: false,
      });
    }
    if (url === '/api/v1/session' && options.method === 'DELETE') {
      logoutDispatched = true;
      return new Promise((resolve) => {
        releaseLogout = () => resolve(new Response(null, {status: 204}));
      });
    }
    return jsonResponse(200, {
      needs_you: [], waiting: [], recent_decisions: [], tracks: [],
      events: [], latest: 0, acked_seq: 0, pending: 0,
    });
  };

  env.elementsById.get('token').value = 'code-out';
  env.elementsById.get('sign-in').dispatchEvent({type: 'submit'});
  await flushAsync();

  // Open a copy-fallback dialog and show a status notice.
  const copyDialog = env.document.createElement('dialog');
  copyDialog.className = 'copy-fallback';
  env.document.body.append(copyDialog);
  copyDialog.showModal();
  env.notice.textContent = 'Copied link';

  env.elementsById.get('account').click();
  findButtonByText(env.modal, 'Sign out').click();

  // Assert teardown happened synchronously BEFORE DELETE /api/v1/session resolved.
  assert.equal(logoutDispatched, true);
  assert.equal(env.elementsById.get('workspace').hidden, true);
  assert.equal(env.elementsById.get('entrance').hidden, false);
  assert.equal(copyDialog.open, false);
  assert.equal(env.notice.textContent, '');
  assert.equal(env.location.hash, '');

  releaseLogout();
  await flushAsync();
});

test('onRouteChange focuses #detail-title when switching to detail view', async () => {
  fetchImpl = async (url, options, body) => {
    if (url === '/api/v1/session' && options.method === 'POST') {
      return jsonResponse(200, {
        session_token: 'sess-focus',
        project: {id: 'proj-focus', name: 'Focus Project'},
        ephemeral: false,
      });
    }
    if (url === '/api/v1/execute' && body?.op === 'show') {
      return jsonResponse(200, {
        post: {
          id: 'P0001',
          title: 'Focus target',
          track: 'inbox',
          kind: 'note',
          version: 1,
          author: 'alice',
          body: 'Hello',
          created_at: '2026-12-20T10:00:00Z',
        },
        relations: [], items: [], backlinks: [],
      });
    }
    if (url === '/api/v1/execute' && body?.op === 'thread') {
      return jsonResponse(200, {posts: [], more: false, omitted: 0});
    }
    return jsonResponse(200, {
      needs_you: [], waiting: [], recent_decisions: [], tracks: [],
      events: [], latest: 0, acked_seq: 0, pending: 0,
    });
  };

  env.elementsById.get('token').value = 'code-focus';
  env.elementsById.get('sign-in').dispatchEvent({type: 'submit'});
  await flushAsync();

  const detailTitle = env.elementsById.get('detail-title');
  const beforeCount = detailTitle.focusedCount;
  env.location.hash = '#post/P0001';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();

  assert.equal(env.elementsById.get('workspace').dataset.view, 'detail');
  assert.ok(detailTitle.focusedCount > beforeCount, 'expected #detail-title to receive focus');

  // Sign out cleanly for subsequent tests.
  env.elementsById.get('account').click();
  findButtonByText(env.modal, 'Sign out').click();
  await flushAsync();
});

test('stale Resume, ACK, and heartbeat callbacks after sign-out are ignored', async () => {
  let releaseShow;
  let releaseAck;
  let releaseHeartbeat;
  const origSetInterval = globalThis.setInterval;
  const origClearInterval = globalThis.clearInterval;
  let intervalFn = null;
  globalThis.setInterval = (fn) => {
    intervalFn = fn;
    return 999;
  };
  globalThis.clearInterval = () => {};

  try {
    // Seed a draft so we can click Resume.
    env.localStorage.setItem(
      'esperanto:draft:proj-epoch:human:ask%3AP0001',
      JSON.stringify({
        mode: 'ask',
        postID: 'P0001',
        body: 'Stale ask draft',
        updatedAt: '2026-12-20T10:00:00Z',
      }),
    );

    fetchImpl = async (url, options, body) => {
      if (url === '/api/v1/session' && options.method === 'POST') {
        return jsonResponse(200, {
          session_token: 'sess-epoch',
          project: {id: 'proj-epoch', name: 'Epoch Project'},
          ephemeral: true,
        });
      }
      if (url === '/api/v1/session' && options.method === 'DELETE') {
        return new Response(null, {status: 204});
      }
      if (url === '/api/v1/heartbeat') {
        return new Promise((resolve) => {
          releaseHeartbeat = () => resolve(jsonResponse(500, {
            error: {code: 'internal', message: 'Stale heartbeat failure'},
          }));
        });
      }
      if (url === '/api/v1/execute' && body?.op === 'show') {
        return new Promise((resolve) => {
          releaseShow = () => resolve(jsonResponse(200, {
            post: {id: 'P0001', title: 'Old post', track: 'inbox', version: 1},
          }));
        });
      }
      if (url === '/api/v1/execute' && body?.op === 'ack') {
        return new Promise((resolve) => {
          releaseAck = () => resolve(jsonResponse(200, {acked_seq: 1}));
        });
      }
      if (url === '/api/v1/execute' && body?.op === 'catchup') {
        return jsonResponse(200, {
          events: [{op: 'post', target: 'P0001', detail: 'new', actor: 'alice', created_at: '2026-12-20T10:00:00Z'}],
          needs_you: [], waiting: [], acked_seq: 0, latest: 1, cursor: 'cur-1', pending: 0,
        });
      }
      return jsonResponse(200, {
        needs_you: [], waiting: [], recent_decisions: [], tracks: [], pending: 0,
      });
    };

    env.elementsById.get('token').value = 'code-epoch';
    env.elementsById.get('sign-in').dispatchEvent({type: 'submit'});
    await flushAsync();

    env.location.hash = '#catchup';
    env.window.dispatchEvent({type: 'hashchange'});
    await flushAsync();
    // Start in-flight heartbeat and ACK.
    assert.equal(typeof intervalFn, 'function');
    const hbPromise = intervalFn();
    const ackBtn = findButtonByText(env.elementsById.get('rows'), 'Mark changes read (ACK)');
    assert.ok(ackBtn);
    ackBtn.click();
    assert.equal(ackBtn.disabled, true);
    await flushAsync();

    // Switch to Drafts and start in-flight Resume.
    env.location.hash = '#drafts';
    env.window.dispatchEvent({type: 'hashchange'});
    await flushAsync();
    const resumeBtn = findButtonByText(env.elementsById.get('rows'), 'Resume');
    assert.ok(resumeBtn);
    resumeBtn.click();
    await flushAsync();

    // Sign out before any of the 3 in-flight promises resolve.
    env.elementsById.get('account').click();
    findButtonByText(env.modal, 'Sign out').click();
    await flushAsync();
    assert.equal(env.elementsById.get('workspace').hidden, true);
    assert.equal(env.modal.open, false);

    // Now resolve all stale promises — none may open modal, show sync banner, or announce.
    releaseHeartbeat();
    releaseAck();
    releaseShow();
    await hbPromise;
    await flushAsync();

    assert.equal(env.modal.open, false, 'stale Resume must not reopen modal');
    assert.equal(env.elementsById.get('sync-message').hidden, true, 'stale heartbeat must not show sync error');
    assert.equal(env.notice.textContent, '', 'stale ACK must not announce');
  } finally {
    globalThis.setInterval = origSetInterval;
    globalThis.clearInterval = origClearInterval;
  }
});

test('matchMedia widening above 900px closes open #navigation drawer and restores #rail to #rail-slot', () => {
  const wideQuery = mediaQueries.get('not all and (max-width: 900px)');
  assert.ok(wideQuery, 'expected wireMobileDrawer to listen on not all and (max-width: 900px)');

  const nav = env.elementsById.get('navigation');
  const rail = env.elementsById.get('rail');
  const slot = env.elementsById.get('rail-slot');
  assert.equal(rail.parentElement, slot);

  env.elementsById.get('open-menu').click();
  assert.equal(nav.open, true);
  assert.equal(rail.parentElement, nav);

  // Staying narrow keeps drawer open.
  wideQuery.dispatch(false);
  assert.equal(nav.open, true);
  assert.equal(rail.parentElement, nav);

  // Widening above 900px closes drawer and restores #rail to #rail-slot.
  wideQuery.dispatch(true);
  assert.equal(nav.open, false);
  assert.equal(rail.parentElement, slot);
});

test('onReply and onRevise skip redundant detail fetch on old post before navigating to new post', async () => {
  const postsByID = new Map([
    ['P0001', {
      id: 'P0001',
      title: 'Original post',
      track: 'inbox',
      kind: 'note',
      version: 1,
      author: 'alice',
      body: 'Original body',
      created_at: '2026-12-20T10:00:00Z',
    }],
    ['P0002', {
      id: 'P0002',
      title: 'Reply post',
      track: 'inbox',
      kind: 'note',
      version: 1,
      author: 'human',
      body: 'Reply body',
      created_at: '2026-12-20T10:01:00Z',
    }],
    ['P0003', {
      id: 'P0003',
      title: 'Revised post',
      track: 'inbox',
      kind: 'note',
      version: 2,
      author: 'human',
      body: 'Revised body',
      created_at: '2026-12-20T10:02:00Z',
    }],
  ]);

  fetchImpl = async (url, options, body) => {
    if (url === '/api/v1/session' && options.method === 'POST') {
      return jsonResponse(200, {
        session_token: 'sess-wave1',
        project: {id: 'proj-wave1', name: 'Wave1 Project'},
        ephemeral: false,
      });
    }
    if (url === '/api/v1/session' && options.method === 'DELETE') {
      return new Response(null, {status: 204});
    }
    if (url === '/api/v1/execute' && body?.op === 'show') {
      return jsonResponse(200, {
        post: postsByID.get(body.target),
        relations: [],
        items: [],
        backlinks: [],
        pending: 0,
      });
    }
    if (url === '/api/v1/execute' && body?.op === 'thread') {
      return jsonResponse(200, {posts: [], more: false, omitted: 0});
    }
    if (url === '/api/v1/execute' && body?.op === 'reply') {
      return jsonResponse(200, {post: postsByID.get('P0002'), tracks: [], pending: 0});
    }
    if (url === '/api/v1/execute' && body?.op === 'revise') {
      return jsonResponse(200, {post: postsByID.get('P0003'), tracks: [], pending: 0});
    }
    return jsonResponse(200, {
      needs_you: [], waiting: [], recent_decisions: [], tracks: [],
      events: [], latest: 0, acked_seq: 0, pending: 0,
    });
  };

  env.elementsById.get('token').value = 'code-wave1';
  env.elementsById.get('sign-in').dispatchEvent({type: 'submit'});
  await flushAsync();

  env.location.hash = '#post/P0001';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();

  // Trigger Reply on P0001 -> P0002.
  fetchCalls.length = 0;
  const tools = env.elementsById.get('tools');
  const replyBtn = findButtonByText(tools, 'Reply');
  assert.ok(replyBtn, 'expected Reply button in #tools');
  replyBtn.click();
  const replyArea = env.modal.querySelector('textarea');
  replyArea.value = 'Reply body';
  replyArea.dispatchEvent({type: 'input', target: replyArea});
  findButtonByText(env.modal, 'Post reply').click();
  await flushAsync();

  assert.equal(env.location.hash, '#post/P0002');
  // dom_stub does not auto-emit hashchange when location.hash is assigned.
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();
  const replyShowTargets = fetchCalls.filter((c) => c.body?.op === 'show').map((c) => c.body.target);
  const replyThreadTargets = fetchCalls.filter((c) => c.body?.op === 'thread').map((c) => c.body.target);
  assert.deepEqual(replyShowTargets, ['P0002'], 'must not re-fetch old post P0001 on reply');
  assert.deepEqual(replyThreadTargets, ['P0002'], 'must not re-fetch old thread P0001 on reply');

  // Trigger Revise on P0002 -> P0003.
  fetchCalls.length = 0;
  const reviseBtn = findButtonByText(tools, 'Revise');
  assert.ok(reviseBtn, 'expected Revise button in #tools');
  reviseBtn.click();
  const reviseArea = env.modal.querySelector('textarea');
  reviseArea.value = 'Revised body';
  reviseArea.dispatchEvent({type: 'input', target: reviseArea});
  findButtonByText(env.modal, 'Publish revision').click();
  await flushAsync();

  assert.equal(env.location.hash, '#post/P0003');
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();
  const reviseShowTargets = fetchCalls.filter((c) => c.body?.op === 'show').map((c) => c.body.target);
  const reviseThreadTargets = fetchCalls.filter((c) => c.body?.op === 'thread').map((c) => c.body.target);
  assert.deepEqual(reviseShowTargets, ['P0003'], 'must not re-fetch old post P0002 on revise');
  assert.deepEqual(reviseThreadTargets, ['P0003'], 'must not re-fetch old thread P0002 on revise');

  env.elementsById.get('account').click();
  findButtonByText(env.modal, 'Sign out').click();
  await flushAsync();
});

test('onReply and onRevise trim res.post.id before deciding skipDetail and navigation', async () => {
  const postsByID = new Map([
    ['P0001', {
      id: 'P0001',
      title: 'Original post',
      track: 'inbox',
      kind: 'note',
      version: 1,
      author: 'alice',
      body: 'Original body',
      created_at: '2026-12-20T10:00:00Z',
    }],
    ['P0002', {
      id: 'P0002',
      title: 'Trimmed reply post',
      track: 'inbox',
      kind: 'note',
      version: 1,
      author: 'human',
      body: 'Trimmed reply body',
      created_at: '2026-12-20T10:01:00Z',
    }],
  ]);

  let replyResultPost = {id: '   '};
  let reviseResultPost = {id: '  P0002  '};

  fetchImpl = async (url, options, body) => {
    if (url === '/api/v1/session' && options.method === 'POST') {
      return jsonResponse(200, {
        session_token: 'sess-trim',
        project: {id: 'proj-trim', name: 'Trim Project'},
        ephemeral: false,
      });
    }
    if (url === '/api/v1/session' && options.method === 'DELETE') {
      return new Response(null, {status: 204});
    }
    if (url === '/api/v1/execute' && body?.op === 'show') {
      return jsonResponse(200, {
        post: postsByID.get(body.target),
        relations: [],
        items: [],
        backlinks: [],
        pending: 0,
      });
    }
    if (url === '/api/v1/execute' && body?.op === 'thread') {
      return jsonResponse(200, {posts: [], more: false, omitted: 0});
    }
    if (url === '/api/v1/execute' && body?.op === 'reply') {
      return jsonResponse(200, {post: replyResultPost, tracks: [], pending: 0});
    }
    if (url === '/api/v1/execute' && body?.op === 'revise') {
      return jsonResponse(200, {post: reviseResultPost, tracks: [], pending: 0});
    }
    return jsonResponse(200, {
      needs_you: [], waiting: [], recent_decisions: [], tracks: [],
      events: [], latest: 0, acked_seq: 0, pending: 0,
    });
  };

  env.elementsById.get('token').value = 'code-trim';
  env.elementsById.get('sign-in').dispatchEvent({type: 'submit'});
  await flushAsync();

  env.location.hash = '#post/P0001';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();

  // Whitespace-only reply post.id must NOT navigate and MUST refresh current detail (P0001).
  fetchCalls.length = 0;
  const tools = env.elementsById.get('tools');
  findButtonByText(tools, 'Reply').click();
  const replyArea = env.modal.querySelector('textarea');
  replyArea.value = 'Whitespace id reply';
  replyArea.dispatchEvent({type: 'input', target: replyArea});
  findButtonByText(env.modal, 'Post reply').click();
  await flushAsync();

  assert.equal(env.location.hash, '#post/P0001');
  assert.deepEqual(fetchCalls.filter((c) => c.body?.op === 'show').map((c) => c.body.target), ['P0001']);

  // Padded revise post.id must trim before navigating and skip redundant P0001 detail refresh.
  fetchCalls.length = 0;
  findButtonByText(tools, 'Revise').click();
  const reviseArea = env.modal.querySelector('textarea');
  reviseArea.value = 'Trimmed id revise';
  reviseArea.dispatchEvent({type: 'input', target: reviseArea});
  findButtonByText(env.modal, 'Publish revision').click();
  await flushAsync();

  assert.equal(env.location.hash, '#post/P0002');
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();
  assert.deepEqual(fetchCalls.filter((c) => c.body?.op === 'show').map((c) => c.body.target), ['P0002']);

  env.elementsById.get('account').click();
  findButtonByText(env.modal, 'Sign out').click();
  await flushAsync();
});

test('pointerdown clears .keyboard-focus and sync error toggles document.body.dataset.syncError', async () => {
  let failList = true;
  fetchImpl = async (url, options, body) => {
    if (url === '/api/v1/session' && options.method === 'POST') {
      return jsonResponse(200, {
        session_token: 'sess-focus-sync',
        project: {id: 'proj-focus-sync', name: 'FocusSync Project'},
        ephemeral: false,
      });
    }
    if (url === '/api/v1/session' && options.method === 'DELETE') {
      return new Response(null, {status: 204});
    }
    if (url === '/api/v1/execute' && body?.op === 'list_posts') {
      if (failList) {
        return jsonResponse(500, {error: {code: 'internal', message: 'sync boom'}});
      }
      return jsonResponse(200, {
        pending: 0,
        posts: [
          {id: 'P0001', kind: 'note', track: 'core', title: 'First', author: 'alice', created_at: '2026-12-20T10:00:00Z'},
          {id: 'P0002', kind: 'note', track: 'core', title: 'Second', author: 'alice', created_at: '2026-12-20T10:01:00Z'},
        ],
      });
    }
    return jsonResponse(200, {
      needs_you: [], waiting: [], recent_decisions: [], tracks: [],
      events: [], latest: 0, acked_seq: 0, pending: 0,
    });
  };

  env.elementsById.get('token').value = 'code-focus-sync';
  env.elementsById.get('sign-in').dispatchEvent({type: 'submit'});
  await flushAsync();

  // Trigger sync error on #posts -> sets document.body.dataset.syncError = '1'.
  env.location.hash = '#posts';
  env.window.dispatchEvent({type: 'hashchange'});
  await flushAsync();
  assert.equal(env.elementsById.get('sync-message').hidden, false);
  assert.equal(env.document.body.dataset.syncError, '1');

  // Retrying successfully clears document.body.dataset.syncError.
  failList = false;
  env.elementsById.get('retry-sync').click();
  await flushAsync();
  assert.equal(env.elementsById.get('sync-message').hidden, true);
  assert.equal('syncError' in env.document.body.dataset, false);

  // j applies .keyboard-focus; pointerdown anywhere on document clears it.
  const rows = env.elementsById.get('rows');
  const cards = rows.querySelectorAll('.row-card');
  assert.equal(cards.length, 2);
  env.document.dispatchEvent(makeKeyEvent(env.document.body, 'j'));
  assert.equal(cards[0].classList.contains('keyboard-focus'), true);

  env.document.dispatchEvent({type: 'pointerdown', target: env.document.body});
  assert.equal(cards[0].classList.contains('keyboard-focus'), false);
  assert.equal(rows.querySelectorAll('.keyboard-focus').length, 0);

  // Sign-out also clears document.body.dataset.syncError if currently visible.
  failList = true;
  env.elementsById.get('refresh').click();
  await flushAsync();
  assert.equal(env.document.body.dataset.syncError, '1');
  env.elementsById.get('account').click();
  findButtonByText(env.modal, 'Sign out').click();
  await flushAsync();
  assert.equal('syncError' in env.document.body.dataset, false);
});
