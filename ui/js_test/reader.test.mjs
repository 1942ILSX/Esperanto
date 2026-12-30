import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import {after, before, beforeEach, test} from 'node:test';
import {fileURLToPath} from 'node:url';
import vm from 'node:vm';

import {installDomGlobals} from './dom_stub.mjs';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const MARKDOWN_JS_PATH = path.resolve(__dirname, '../static/lib/markdown.js');
const MARKDOWN_SOURCE = fs.readFileSync(MARKDOWN_JS_PATH, 'utf8');

let env;
let reader;
let originalRenderMarkdownDesc;

function makeActions(overrides = {}) {
  const calls = {
    navigate: [],
    onReply: [],
    onAsk: [],
    onRevise: [],
    onClaim: [],
    onRespond: [],
    onImplement: [],
    onVerify: [],
    onResolve: [],
    onReopen: [],
    onToggleHistory: [],
  };
  const actions = {
    navigate: (href) => calls.navigate.push(href),
    onReply: (post) => calls.onReply.push(post),
    onAsk: (post, sel) => calls.onAsk.push({post, sel}),
    onRevise: (post) => calls.onRevise.push(post),
    onClaim: (item) => calls.onClaim.push(item),
    onRespond: (item) => calls.onRespond.push(item),
    onImplement: (item) => calls.onImplement.push(item),
    onVerify: (item) => calls.onVerify.push(item),
    onResolve: (item) => calls.onResolve.push(item),
    onReopen: (item) => calls.onReopen.push(item),
    onToggleHistory: (post) => calls.onToggleHistory.push(post),
    readThread: async () => ({records: [], result: {total: 0}}),
    ...overrides,
  };
  return {actions, calls};
}

function makeSlots() {
  const container = env.document.createElement('section');
  const tools = env.document.createElement('div');
  const titleEl = env.document.createElement('h1');
  env.document.body.append(titleEl, tools, container);
  return {container, tools, titleEl};
}

function makeRange(proseEl, startOffset, selectedText) {
  const firstTextNode = proseEl.querySelector('p')?.firstChild || proseEl;
  const makePreRange = () => ({
    selectNodeContents() {},
    setEnd() {},
    toString: () => ' '.repeat(startOffset),
  });
  return {
    commonAncestorContainer: firstTextNode,
    startContainer: firstTextNode,
    startOffset,
    cloneRange: makePreRange,
    toString: () => selectedText,
  };
}

before(async () => {
  originalRenderMarkdownDesc = Object.getOwnPropertyDescriptor(
    globalThis,
    'renderMarkdown',
  );
  env = installDomGlobals();
  vm.runInThisContext(MARKDOWN_SOURCE, {filename: MARKDOWN_JS_PATH});
  reader = await import('../static/reader.js');
});

beforeEach(() => {
  env.localStorage.clear();
  env.sessionStorage.clear();
  env.window.getSelection = () => null;
  env.notice.replaceChildren();
  env.modal.replaceChildren();
  env.modal.open = false;
  for (const child of env.document.body.children.slice()) {
    if (child !== env.modal && child !== env.notice) {
      child.remove();
    }
  }
});

after(() => {
  if (originalRenderMarkdownDesc) {
    Object.defineProperty(globalThis, 'renderMarkdown', originalRenderMarkdownDesc);
  } else {
    delete globalThis.renderMarkdown;
  }
  env?.restore();
});

test('renderPostDetail renders empty state when post is missing', () => {
  const {container, tools, titleEl} = makeSlots();
  const {actions} = makeActions();

  reader.renderPostDetail({
    container,
    tools,
    titleEl,
    data: {post: null},
    state: {},
    actions,
  });

  assert.equal(titleEl.textContent, 'Post');
  assert.equal(tools.children.length, 0);
  const empty = container.querySelector('.empty-state');
  assert.ok(empty);
  assert.equal(empty.textContent, 'Post not found.');
});

test('renderPostDetail renders metadata, banners, incoming challenge, and wired Markdown refs', () => {
  const {container, tools, titleEl} = makeSlots();
  const {actions, calls} = makeActions();
  const post = {
    id: 'P0001',
    title: 'Initial ranking design',
    summary: 'Baseline BM25 tuning plan',
    kind: 'proposal',
    track: 'search quality',
    version: 2,
    author: 'alice',
    created_at: '2026-12-20T10:00:00Z',
    refs: ['commit abc123', 'docs/ranking.md'],
    superseded_by: 'P0002',
    current_id: 'P0002',
    supersedes: 'P0000',
    body: 'See P0003 and I0004 and [track link](#track/search%20quality) for details.',
  };

  reader.renderPostDetail({
    container,
    tools,
    titleEl,
    data: {
      post,
      relations: [
        {from_id: 'P0005', to_id: 'P0001', kind: 'challenges'},
      ],
      items: [],
      backlinks: [],
      threadPages: true,
    },
    state: {},
    actions,
  });

  assert.equal(titleEl.textContent, 'P0001 · Initial ranking design');
  assert.equal(container.querySelector('.post-title').textContent, 'Initial ranking design');

  // Track button navigates with URI encoding.
  const trackBtn = container.querySelector('button.tag.track');
  assert.ok(trackBtn);
  trackBtn.click();
  assert.deepEqual(calls.navigate, ['#track/search%20quality']);

  // Refs chips render verbatim.
  const refChips = container.querySelectorAll('.refs-row code.ref-chip');
  assert.deepEqual(refChips.map((el) => el.textContent), ['commit abc123', 'docs/ranking.md']);

  // Superseded banner and forward/back links.
  const supersededCallout = container.querySelector('.callout.superseded');
  assert.ok(supersededCallout);
  assert.ok(supersededCallout.textContent.includes('This post was superseded by P0002.'));
  const viewCurrentBtn = supersededCallout.querySelector('button.ref-chip');
  assert.equal(viewCurrentBtn.textContent, 'View current (P0002)');
  viewCurrentBtn.click();
  assert.equal(calls.navigate.at(-1), '#post/P0002');

  const supersedesLine = container.querySelector('.supersedes-line');
  assert.ok(supersedesLine);
  const supersedesBtn = supersedesLine.querySelector('button.ref-chip');
  assert.equal(supersedesBtn.textContent, 'P0000');
  supersedesBtn.click();
  assert.equal(calls.navigate.at(-1), '#post/P0000');

  // Incoming challenge callout explicitly clarifies non-invalidation semantics.
  const challengeCallout = container.querySelector('.callout.challenge');
  assert.ok(challengeCallout);
  assert.ok(challengeCallout.textContent.includes('Incoming challenge:'));
  assert.match(
    challengeCallout.textContent,
    /Challenges do not invalidate this post automatically; only a superseding revision changes the default version\./,
  );
  const challengerBtn = challengeCallout.querySelector('button.ref-chip');
  assert.equal(challengerBtn.textContent, 'P0005');
  challengerBtn.click();
  assert.equal(calls.navigate.at(-1), '#post/P0005');

  // Markdown inline links (#post/, #item/) call preventDefault and navigate.
  // Note: lib/markdown.js intentionally rejects relative/hash markdown links like
  // [track link](#track/...), so verify it is NOT turned into an anchor here.
  calls.navigate.length = 0;
  const prose = container.querySelector('.prose');
  const postLink = prose.querySelector('a[href^="#post/"]');
  const itemLink = prose.querySelector('a[href^="#item/"]');
  const trackLink = prose.querySelector('a[href^="#track/"]');
  assert.ok(postLink);
  assert.ok(itemLink);
  assert.equal(trackLink, null);

  for (const link of [postLink, itemLink]) {
    const ev = {
      type: 'click',
      defaultPrevented: false,
      preventDefault() {
        this.defaultPrevented = true;
      },
    };
    link.dispatchEvent(ev);
    assert.equal(ev.defaultPrevented, true);
  }
  assert.deepEqual(calls.navigate, [
    '#post/P0003',
    '#item/I0004',
  ]);

  // Verify wireRefLinks also wires a[href^="#track/"] when present in a rendered fragment.
  const prevRender = env.window.renderMarkdown;
  env.window.renderMarkdown = () => {
    const frag = env.document.createDocumentFragment();
    const p = env.document.createElement('p');
    const a = env.document.createElement('a');
    a.setAttribute('href', '#track/search%20quality');
    a.textContent = 'search quality';
    p.append(a);
    frag.append(p);
    return frag;
  };
  try {
    calls.navigate.length = 0;
    reader.renderPostDetail({
      container,
      tools,
      titleEl,
      data: {post},
      state: {},
      actions,
    });
    const wiredTrackLink = container.querySelector('.prose a[href^="#track/"]');
    assert.ok(wiredTrackLink);
    const ev = {
      type: 'click',
      defaultPrevented: false,
      preventDefault() {
        this.defaultPrevented = true;
      },
    };
    wiredTrackLink.dispatchEvent(ev);
    assert.equal(ev.defaultPrevented, true);
    assert.deepEqual(calls.navigate, ['#track/search%20quality']);
  } finally {
    env.window.renderMarkdown = prevRender;
  }
});

test('renderPostDetail keeps Responded, Implemented, Verified/Unverified, Disposition, and Resolved distinct', () => {
  const {container, tools, titleEl} = makeSlots();
  const {actions, calls} = makeActions();

  const respondedItem = {
    id: 'I0001',
    kind: 'review',
    status: 'RESPONDED',
    version: 2,
    author: 'alice',
    recipient: 'bob',
    claimant: 'bob',
    body: 'Check edge case',
    implemented: true,
    verified: false,
    response_ids: ['P0010'],
  };
  const resolvedItem = {
    id: 'I0002',
    kind: 'action',
    status: 'RESOLVED',
    version: 4,
    author: 'carol',
    body: 'Ship fix',
    implemented: true,
    verified: true,
    disposition: 'ACCEPT',
    resolved_by: 'carol',
    resolved_at: '2026-12-21T08:00:00Z',
  };
  const reopenedItem = {
    id: 'I0003',
    kind: 'review',
    status: 'OPEN',
    version: 5,
    author: 'alice',
    body: 'Re-check after regression',
    implemented: true,
    verified: false,
    verified_by: 'carol',
    verified_at: '2026-12-21T08:00:00Z',
    evidence_id: 'P0012',
    evidence_ids: ['P0012'],
    verified_note: 'Prior check ok',
  };

  reader.renderPostDetail({
    container,
    tools,
    titleEl,
    data: {
      post: {
        id: 'P0001',
        title: 'Post with items',
        kind: 'note',
        track: 'inbox',
        version: 1,
        body: 'Body text',
      },
      items: [respondedItem, resolvedItem, reopenedItem],
    },
    state: {},
    actions,
  });

  const cards = container.querySelectorAll('article.item-card');
  assert.equal(cards.length, 3);

  // First card: Responded + Implemented + Unverified.
  const tags1 = cards[0].querySelectorAll('.tag-row .tag');
  assert.deepEqual(
    tags1.map((t) => ({cls: t.className, text: t.textContent})),
    [
      {cls: 'tag responded', text: 'Responded'},
      {cls: 'tag implemented', text: 'Implemented'},
      {cls: 'tag unverified', text: 'Unverified'},
    ],
  );
  const btns1 = cards[0].querySelectorAll('.item-actions button');
  assert.deepEqual(
    btns1.map((b) => b.textContent),
    ['Claim', 'Respond', 'Implemented', 'Verify', 'Resolve'],
  );
  btns1.forEach((b) => b.click());
  assert.equal(calls.onClaim[0].id, 'I0001');
  assert.equal(calls.onRespond[0].id, 'I0001');
  assert.equal(calls.onImplement[0].id, 'I0001');
  assert.equal(calls.onVerify[0].id, 'I0001');
  assert.equal(calls.onResolve[0].id, 'I0001');

  // Second card: Resolved + Implemented + Verified + Disposition.
  const tags2 = cards[1].querySelectorAll('.tag-row .tag');
  assert.deepEqual(
    tags2.map((t) => ({cls: t.className, text: t.textContent})),
    [
      {cls: 'tag resolved', text: 'Resolved'},
      {cls: 'tag implemented', text: 'Implemented'},
      {cls: 'tag verified', text: 'Verified'},
      {cls: 'tag disposition', text: 'ACCEPT'},
    ],
  );
  const btns2 = cards[1].querySelectorAll('.item-actions button');
  assert.deepEqual(
    btns2.map((b) => b.textContent),
    ['Implemented', 'Verify', 'Reopen'],
  );
  btns2[2].click();
  assert.equal(calls.onReopen[0].id, 'I0002');

  // Third card: Regression-reopened item shows Needs re-verify + Previous verification provenance.
  const tags3 = cards[2].querySelectorAll('.tag-row .tag');
  assert.deepEqual(
    tags3.map((t) => ({cls: t.className, text: t.textContent})),
    [
      {cls: 'tag open', text: 'Open'},
      {cls: 'tag implemented', text: 'Implemented'},
      {cls: 'tag reverify', text: 'Needs re-verify'},
    ],
  );
  const dts3 = cards[2].querySelectorAll('dl.item-facts dt').map((dt) => dt.textContent);
  assert.deepEqual(dts3, ['Previous verification']);
  assert.ok(cards[2].textContent.includes('by carol'));
  assert.ok(cards[2].textContent.includes('P0012'));
  assert.ok(cards[2].textContent.includes('Prior check ok'));
});

test('renderPostDetail turns post ID evidence into ref-chip buttons and literals into code.ref-literal', () => {
  const {container, tools, titleEl} = makeSlots();
  const {actions, calls} = makeActions();

  reader.renderPostDetail({
    container,
    tools,
    titleEl,
    data: {
      post: {
        id: 'P0001',
        title: 'Evidence test',
        kind: 'evidence',
        track: 'inbox',
        version: 1,
        body: 'Details',
      },
      items: [
        {
          id: 'I0003',
          kind: 'action',
          status: 'OPEN',
          version: 1,
          body: 'Verify fix',
          implemented: true,
          implemented_by: 'alice',
          implemented_evidence: 'p0007',
          verified: true,
          verified_by: 'bob',
          evidence_id: 'ci-run-42',
          evidence_ids: ['P0007', 'ci-run-42'],
          verified_note: 'Green build',
        },
      ],
    },
    state: {},
    actions,
  });

  const facts = container.querySelector('dl.item-facts');
  assert.ok(facts);

  assert.match(facts.textContent, /by bob.*ci-run-42.*Other evidenceP0007/);
  const refButtons = facts.querySelectorAll('button.ref-chip');
  assert.deepEqual(refButtons.map((b) => b.textContent), ['P0007', 'P0007']);
  refButtons[0].click();
  assert.deepEqual(calls.navigate, ['#post/P0007']);

  const literals = facts.querySelectorAll('code.ref-literal');
  assert.deepEqual(literals.map((c) => c.textContent), ['ci-run-42']);
});

test('renderPostDetail wires Selection-to-Ask and aborts previous listener on re-render', () => {
  const {container, tools, titleEl} = makeSlots();
  const {actions, calls} = makeActions();
  const post1 = {id: 'P0001', title: 'First', kind: 'note', track: 'inbox', version: 1, body: 'Alpha beta gamma'};
  const post2 = {id: 'P0002', title: 'Second', kind: 'note', track: 'inbox', version: 1, body: 'Delta epsilon zeta'};

  reader.renderPostDetail({
    container,
    tools,
    titleEl,
    data: {post: post1, items: []},
    state: {},
    actions,
  });

  const oldProse = container.querySelector('.prose');
  const oldSelectionBar = container.querySelector('.selection-bar');
  assert.equal(oldSelectionBar.hidden, true);
  const oldRange = makeRange(oldProse, 6, 'beta ');

  // Re-render replaces selection listener via AbortController.
  reader.renderPostDetail({
    container,
    tools,
    titleEl,
    data: {post: post2, items: []},
    state: {},
    actions,
  });

  const newProse = container.querySelector('.prose');
  const newSelectionBar = container.querySelector('.selection-bar');
  assert.notEqual(newProse, oldProse);

  // Firing selectionchange, mouseup, or keyup for the OLD prose element must
  // not trigger old bar or onAsk.
  env.window.getSelection = () => ({
    isCollapsed: false,
    rangeCount: 1,
    getRangeAt: () => oldRange,
    removeAllRanges() {},
  });
  env.document.dispatchEvent({type: 'selectionchange'});
  oldProse.dispatchEvent({type: 'mouseup'});
  oldProse.dispatchEvent({type: 'keyup'});
  assert.equal(oldSelectionBar.hidden, true);
  assert.equal(newSelectionBar.hidden, true);
  assert.equal(calls.onAsk.length, 0);

  // Selecting inside the NEW prose element populates the bar and invokes onAsk with offsets.
  let removed = false;
  const newRange = makeRange(newProse, 6, ' epsilon ');
  env.window.getSelection = () => ({
    isCollapsed: false,
    rangeCount: 1,
    getRangeAt: () => newRange,
    removeAllRanges() {
      removed = true;
    },
  });
  env.document.dispatchEvent({type: 'selectionchange'});
  assert.equal(newSelectionBar.hidden, false);
  const excerpt = newSelectionBar.querySelector('.selection-excerpt');
  assert.equal(excerpt.textContent, '“epsilon”');

  const askBtn = newSelectionBar.querySelector('button');
  const mouseDownEvt = {
    type: 'mousedown',
    defaultPrevented: false,
    preventDefault() {
      this.defaultPrevented = true;
    },
  };
  askBtn.dispatchEvent(mouseDownEvt);
  assert.equal(mouseDownEvt.defaultPrevented, true);

  askBtn.click();
  assert.equal(removed, true);
  assert.equal(newSelectionBar.hidden, true);
  assert.equal(calls.onAsk.length, 1);
  assert.equal(calls.onAsk[0].post.id, 'P0002');
  assert.deepEqual(calls.onAsk[0].sel, {
    quote: 'epsilon',
    anchor: 'offset:7:14',
  });
});

test('renderPostDetail handles throwing range.setEnd() without throwing or showing selectionBar', () => {
  const {container, tools, titleEl} = makeSlots();
  const {actions, calls} = makeActions();
  const post = {id: 'P0001', title: 'Malformed range', kind: 'note', track: 'inbox', version: 1, body: 'Alpha beta'};

  reader.renderPostDetail({
    container,
    tools,
    titleEl,
    data: {post, items: []},
    state: {},
    actions,
  });

  const prose = container.querySelector('.prose');
  const selectionBar = container.querySelector('.selection-bar');
  const firstTextNode = prose.querySelector('p')?.firstChild || prose;
  const badRange = {
    commonAncestorContainer: firstTextNode,
    startContainer: firstTextNode,
    startOffset: 999,
    cloneRange: () => ({
      selectNodeContents() {},
      setEnd() {
        throw new Error('IndexSizeError');
      },
      toString: () => '',
    }),
    toString: () => 'beta',
  };

  env.window.getSelection = () => ({
    isCollapsed: false,
    rangeCount: 1,
    getRangeAt: () => badRange,
    removeAllRanges() {},
  });

  assert.doesNotThrow(() => {
    env.document.dispatchEvent({type: 'selectionchange'});
  });
  assert.equal(selectionBar.hidden, true);
  assert.equal(calls.onAsk.length, 0);
});

test('cleanupReader aborts document selectionchange listeners and does not attach _selectionAbort', () => {
  const {container, tools, titleEl} = makeSlots();
  const {actions, calls} = makeActions();
  const post = {id: 'P0001', title: 'Cleanup test', kind: 'note', track: 'inbox', version: 1, body: 'Alpha beta gamma'};

  reader.renderPostDetail({
    container,
    tools,
    titleEl,
    data: {post, items: []},
    state: {},
    actions,
  });

  assert.equal('_selectionAbort' in container, false);
  const prose = container.querySelector('.prose');
  const selectionBar = container.querySelector('.selection-bar');
  const range = makeRange(prose, 6, 'beta');
  env.window.getSelection = () => ({
    isCollapsed: false,
    rangeCount: 1,
    getRangeAt: () => range,
    removeAllRanges() {},
  });

  // Listener is active before cleanup.
  env.document.dispatchEvent({type: 'selectionchange'});
  assert.equal(selectionBar.hidden, false);

  reader.cleanupReader(container);
  selectionBar.hidden = true;

  env.document.dispatchEvent({type: 'selectionchange'});
  prose.dispatchEvent({type: 'mouseup'});
  prose.dispatchEvent({type: 'keyup'});
  assert.equal(selectionBar.hidden, true);
  assert.equal(calls.onAsk.length, 0);

  // Calling cleanupReader again or with null is a safe no-op.
  assert.doesNotThrow(() => reader.cleanupReader(container));
  assert.doesNotThrow(() => reader.cleanupReader(null));
});

test('renderPostDetail truncates non-BMP emoji selection quote previews by code points', () => {
  const {container, tools, titleEl} = makeSlots();
  const {actions, calls} = makeActions();
  const prefix = 'a'.repeat(71);
  const quote = `${prefix}😀z`;
  const post = {id: 'P0001', title: 'Emoji quote', kind: 'note', track: 'inbox', version: 1, body: quote};

  reader.renderPostDetail({
    container,
    tools,
    titleEl,
    data: {post, items: []},
    state: {},
    actions,
  });

  const prose = container.querySelector('.prose');
  const selectionBar = container.querySelector('.selection-bar');
  const range = makeRange(prose, 0, quote);
  env.window.getSelection = () => ({
    isCollapsed: false,
    rangeCount: 1,
    getRangeAt: () => range,
    removeAllRanges() {},
  });

  env.document.dispatchEvent({type: 'selectionchange'});
  assert.equal(selectionBar.hidden, false);
  const excerpt = selectionBar.querySelector('.selection-excerpt').textContent;
  assert.equal(excerpt, `“${prefix}😀…”`);
  // Ensure no lone UTF-16 surrogate was introduced.
  assert.equal(/[\uD800-\uDBFF](?![\uDC00-\uDFFF])|(?<![\uD800-\uDBFF])[\uDC00-\uDFFF]/.test(excerpt), false);

  selectionBar.querySelector('button').click();
  assert.equal(calls.onAsk.length, 1);
  assert.equal(calls.onAsk[0].sel.quote, quote);
});

test('renderPostDetail drops blank response_ids and renders non-IDs as code.ref-literal', () => {
  const {container, tools, titleEl} = makeSlots();
  const {actions, calls} = makeActions();

  reader.renderPostDetail({
    container,
    tools,
    titleEl,
    data: {
      post: {
        id: 'P0001',
        title: 'Response IDs',
        kind: 'note',
        track: 'inbox',
        version: 1,
        body: 'Body',
      },
      items: [
        {
          id: 'I0005',
          kind: 'review',
          status: 'RESPONDED',
          version: 1,
          body: 'Mixed response IDs',
          response_ids: ['', '   ', 'note-ref', 'p0007'],
        },
        {
          id: 'I0006',
          kind: 'review',
          status: 'OPEN',
          version: 1,
          body: 'Only blank response IDs',
          response_ids: ['', '   '],
        },
      ],
    },
    state: {},
    actions,
  });

  const cards = container.querySelectorAll('article.item-card');
  assert.equal(cards.length, 2);

  const facts1 = cards[0].querySelector('dl.item-facts');
  assert.ok(facts1);
  assert.equal(facts1.querySelector('dt').textContent, 'Responses');
  const dd1 = facts1.querySelector('dd');
  assert.equal(dd1.childNodes.length, 3);
  assert.equal(dd1.childNodes[0].tagName, 'CODE');
  assert.equal(dd1.childNodes[0].className, 'ref-literal');
  assert.equal(dd1.childNodes[0].textContent, 'note-ref');
  assert.equal(dd1.childNodes[1].textContent, ' ');
  assert.equal(dd1.childNodes[2].tagName, 'BUTTON');
  assert.equal(dd1.childNodes[2].textContent, 'P0007');
  dd1.childNodes[2].click();
  assert.deepEqual(calls.navigate, ['#post/P0007']);

  // All-blank response_ids omits the Responses fact row entirely.
  assert.equal(cards[1].querySelector('dl.item-facts'), null);
});

test('renderPostDetail normalizes lowercase and whitespace-padded post/item refs and trims literals', () => {
  const {container, tools, titleEl} = makeSlots();
  const {actions, calls} = makeActions();

  reader.renderPostDetail({
    container,
    tools,
    titleEl,
    data: {
      post: {
        id: 'P0001',
        title: 'Ref normalization',
        kind: 'evidence',
        track: 'inbox',
        version: 1,
        body: 'Details',
      },
      items: [
        {
          id: '  i0004  ',
          kind: 'action',
          status: 'OPEN',
          version: 1,
          body: 'Check normalized refs',
          implemented: true,
          implemented_by: 'alice',
          implemented_evidence: '  i0009  ',
          verified: true,
          verified_by: 'bob',
          evidence_ids: ['p0007', 'i0004', '  ci-run-42  ', '   '],
          response_ids: ['  p0010  '],
        },
      ],
    },
    state: {},
    actions,
  });

  const card = container.querySelector('article.item-card');
  const idBtn = card.querySelector('.item-id-group button.ref-chip');
  assert.equal(idBtn.textContent, 'I0004');
  idBtn.click();
  assert.equal(calls.navigate.at(-1), '#item/I0004');

  const facts = card.querySelector('dl.item-facts');
  const refButtons = facts.querySelectorAll('button.ref-chip');
  assert.deepEqual(refButtons.map((b) => b.textContent), ['P0010', 'I0009', 'P0007', 'I0004']);

  calls.navigate.length = 0;
  refButtons.forEach((b) => b.click());
  assert.deepEqual(calls.navigate, [
    '#post/P0010',
    '#item/I0009',
    '#post/P0007',
    '#item/I0004',
  ]);

  const literals = facts.querySelectorAll('code.ref-literal');
  assert.deepEqual(literals.map((c) => c.textContent), ['ci-run-42']);
});

test('renderItemDetail handles missing item, null/empty post_id (M9), and linked source post', () => {
  const {container, tools, titleEl} = makeSlots();
  const {actions, calls} = makeActions();

  // Missing item.
  reader.renderItemDetail({
    container,
    tools,
    titleEl,
    data: {item: null},
    state: {},
    actions,
  });
  assert.equal(titleEl.textContent, 'Review item');
  assert.equal(container.querySelector('.empty-state').textContent, 'Review item not found.');

  // M9 regression guard: post_id null and empty string must never emit "null" or "Open ...".
  for (const postId of [null, '']) {
    reader.renderItemDetail({
      container,
      tools,
      titleEl,
      data: {
        item: {
          id: 'I0010',
          post_id: postId,
          kind: 'review',
          status: 'OPEN',
          track: 'inbox',
          version: 1,
          author: 'alice',
          body: 'Standalone review item',
          created_at: '2026-12-20T10:00:00Z',
        },
        post: null,
      },
      state: {},
      actions,
    });
    assert.ok(!container.textContent.includes('null'), `unexpected "null" for post_id=${String(postId)}`);
    assert.ok(!tools.textContent.includes('null'), `unexpected "null" in tools for post_id=${String(postId)}`);
    assert.ok(!titleEl.textContent.includes('null'), `unexpected "null" in title for post_id=${String(postId)}`);
    const toolButtons = tools.querySelectorAll('button');
    assert.ok(toolButtons.every((b) => !b.textContent.startsWith('Open ')));
    assert.equal(container.querySelector('.source-post-card'), null);
  }

  // Linked source post renders card and Open button.
  reader.renderItemDetail({
    container,
    tools,
    titleEl,
    data: {
      item: {
        id: 'I0011',
        post_id: 'P0009',
        kind: 'question',
        status: 'OPEN',
        track: 'alpha',
        version: 2,
        author: 'bob',
        body: 'Clarify scope',
        created_at: '2026-12-20T10:00:00Z',
        updated_at: '2026-12-20T11:00:00Z',
      },
      post: {
        id: 'P0009',
        title: 'Scope proposal',
        superseded_by: 'P0012',
      },
    },
    state: {},
    actions,
  });

  const openBtn = tools.querySelectorAll('button').find((b) => b.textContent === 'Open P0009');
  assert.ok(openBtn);
  openBtn.click();
  assert.equal(calls.navigate.at(-1), '#post/P0009');

  assert.equal(container.querySelectorAll('.item-body').length, 1);
  assert.equal(container.querySelectorAll('.item-card').length, 0);
  assert.equal(container.querySelectorAll('.item-actions').length, 1);
  assert.equal(container.textContent.split('bob').length - 1, 1);
  const srcCard = container.querySelector('.source-post-card');
  assert.ok(srcCard);
  assert.ok(srcCard.textContent.includes('Source post:'));
  assert.ok(srcCard.textContent.includes('Scope proposal'));
  assert.ok(srcCard.querySelector('.tag.superseded'));
  srcCard.querySelector('button.ref-chip').click();
  assert.equal(calls.navigate.at(-1), '#post/P0009');
});

test('renderPostDetail appends selectionBar after proseEl for sticky bottom positioning', () => {
  const {container, tools, titleEl} = makeSlots();
  const {actions} = makeActions();

  reader.renderPostDetail({
    container,
    tools,
    titleEl,
    data: {
      post: {
        id: 'P0099',
        title: 'Long post',
        track: 'inbox',
        kind: 'note',
        version: 1,
        author: 'alice',
        body: 'Paragraph one.\n\nParagraph two.',
        created_at: '2026-12-20T10:00:00Z',
      },
    },
    state: {},
    actions,
  });

  const article = container.querySelector('article.post-detail');
  const proseEl = article.querySelector('.prose');
  const selectionBar = article.querySelector('.selection-bar');
  assert.ok(proseEl);
  assert.ok(selectionBar);
  const proseIndex = article.children.indexOf(proseEl);
  const barIndex = article.children.indexOf(selectionBar);
  assert.ok(proseIndex >= 0 && barIndex > proseIndex,
    `expected selectionBar (${barIndex}) after proseEl (${proseIndex})`);
});

test('a failed thread keeps the original post and retries just the requested page', async () => {
  const slots = makeSlots();
  const post = {id: 'P0001', title: 'Original', body: 'Keep this text', author: 'human'};
  const sibling = {id: 'P0002', title: 'Follow-up', author: 'Agent'};
  let requests = 0;
  const {actions} = makeActions({
    readThread: async () => {
      if (++requests === 1) throw new Error('Thread interrupted');
      return {records: [sibling], result: {total: 1}};
    },
  });
  reader.renderPostDetail({
    ...slots,
    data: {
      post,
      threadPages: true,
      backlinks: Array.from({length: 9}, (_, i) => ({...sibling, id: 'P100' + i})),
    },
    state: {},
    actions,
  });
  await Promise.resolve();
  const {container} = slots;
  const originalTitle = container.querySelector('.post-title');
  assert.match(container.textContent, /Keep this text/);
  assert.match(container.textContent, /Thread interrupted/);
  assert.match(container.querySelector('.relation-details summary').textContent, /Backlinks \(9\)/);
  const retry = [...container.querySelectorAll('button')].find((b) => b.textContent === 'Retry thread');
  retry.click();
  await Promise.resolve();
  assert.equal(requests, 2);
  assert.match(container.querySelector('.thread-card').textContent, /Follow-up/);
  assert.equal(container.querySelector('.post-title'), originalTitle);
  assert.doesNotMatch(container.textContent, /Thread interrupted/);
});

test('compact reviews link to the whole post queue and require full context before actions', () => {
  const {container, tools, titleEl} = makeSlots();
  const {actions, calls} = makeActions();
  reader.renderPostDetail({
    container, tools, titleEl, state: {}, actions,
    data: {
      post: {id: 'P0001', title: 'Source', version: 1, body: 'Text', kind: 'note'},
      itemTotal: 47,
      items: [{
        id: 'I047', author: 'Mira', version: 1, status: 'OPEN', kind: 'review',
        body: 'Review preview', truncated: true,
      }],
    },
  });

  const section = container.querySelector('.post-reviews');
  assert.equal(section.querySelector('h2').textContent, 'Review items (47)');
  assert.equal(section.querySelector('.item-meta').textContent, 'From Mira');
  assert.equal(section.querySelector('.item-body').textContent, 'Review preview');
  assert.equal(section.querySelectorAll('.item-actions button').length, 0);
  const buttons = section.querySelectorAll('button');
  buttons.find(b => b.textContent === 'All 47 reviews').click();
  buttons.find(b => b.textContent === 'Open full review').click();
  assert.deepEqual(calls.navigate, ['#reviews/P0001', '#item/I047']);
});

test('copy reference and link select the record without copying the session or body', async (t) => {
  t.mock.timers.enable({apis: ['setTimeout']});
  const saved = Object.getOwnPropertyDescriptor(globalThis, 'navigator');
  const values = [];
  Object.defineProperty(globalThis, 'navigator', {
    configurable: true,
    value: {clipboard: {async writeText(text) { values.push(text); }}},
  });
  try {
    const {container, tools, titleEl} = makeSlots();
    const {actions} = makeActions();
    const project = {id: 'ID/123', name: 'Atlas'};
    const state = {session: {project: {...project, extra: 'private'}, session_token: 'private-token'}};
    const post = {id: 'P0001', title: 'Private', version: 1, kind: 'note', body: 'Verbatim text'};
    reader.renderPostDetail({container, tools, titleEl, data: {post}, state, actions});
    const badge = container.querySelector('button.post-id');
    assert.equal(badge.getAttribute('aria-label'), 'Copy reference for P0001');
    badge.click();
    tools.querySelectorAll('button').find(b => b.textContent === 'Copy link').click();
    await Promise.resolve();
    assert.deepEqual(JSON.parse(values[0]), {project, target: 'P0001'});
    assert.equal(values[1], location.origin + location.pathname + '#project/ID%2F123/post/P0001');
  } finally {
    if (saved) Object.defineProperty(globalThis, 'navigator', saved);
    else delete globalThis.navigator;
  }
});
