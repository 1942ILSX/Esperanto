import assert from 'node:assert/strict';
import {after, before, beforeEach, test} from 'node:test';
import vm from 'node:vm';

class FakeElement {
  constructor(tagName, namespaceURI = null) {
    this.tagName = tagName;
    this.namespaceURI = namespaceURI;
    this.className = '';
    this.textContent = '';
    this.type = '';
    this.dateTime = '';
    this.value = '';
    this.readOnly = false;
    this.open = false;
    this.parentElement = null;
    this.children = [];
    this.attributes = new Map();
    this.listeners = new Map();
  }

  get childNodes() {
    return this.children;
  }

  get classList() {
    const el = this;
    return {
      contains(token) {
        return String(el.className || '').split(/\s+/).filter(Boolean).includes(token);
      },
    };
  }

  setAttribute(name, value) {
    this.attributes.set(name, String(value));
  }

  getAttribute(name) {
    return this.attributes.has(name) ? this.attributes.get(name) : null;
  }

  append(...nodes) {
    for (const node of nodes) {
      if (node instanceof FakeElement) {
        node.parentElement = this;
      }
      this.children.push(node);
    }
  }

  replaceChildren(...nodes) {
    for (const child of this.children) {
      if (child instanceof FakeElement && child.parentElement === this) {
        child.parentElement = null;
      }
    }
    this.children = [];
    this.textContent = '';
    this.append(...nodes);
  }

  replaceWith(replacement) {
    const parent = this.parentElement;
    if (!parent) {
      return;
    }
    const index = parent.children.indexOf(this);
    if (index === -1) {
      return;
    }
    parent.children[index] = replacement;
    if (replacement instanceof FakeElement) {
      replacement.parentElement = parent;
    }
    this.parentElement = null;
  }

  remove() {
    const parent = this.parentElement;
    if (!parent) {
      return;
    }
    const index = parent.children.indexOf(this);
    if (index !== -1) {
      parent.children.splice(index, 1);
    }
    this.parentElement = null;
  }

  addEventListener(event, handler, options) {
    if (!this.listeners.has(event)) {
      this.listeners.set(event, []);
    }
    this.listeners.get(event).push({
      handler,
      once: Boolean(options?.once),
    });
  }

  emit(event) {
    const entries = this.listeners.get(event) || [];
    const remaining = [];
    for (const entry of entries) {
      if (!entry.once) {
        remaining.push(entry);
      }
    }
    this.listeners.set(event, remaining);
    for (const entry of entries) {
      entry.handler();
    }
  }

  click() {
    this.emit('click');
  }

  showModal() {
    this.open = true;
  }

  close() {
    this.open = false;
    this.emit('close');
  }

  select() {
    this.selected = true;
  }

  querySelectorAll(selector) {
    const results = [];
    const walk = (node) => {
      for (const child of node.children) {
        if (!(child instanceof FakeElement)) {
          continue;
        }
        if (selector === 'pre > code' && node.tagName === 'pre' &&
            child.tagName === 'code') {
          results.push(child);
        } else if (selector === 'table' && child.tagName === 'table') {
          results.push(child);
        } else if (selector === 'dialog.copy-fallback' &&
            child.tagName === 'dialog' && child.classList.contains('copy-fallback')) {
          results.push(child);
        }
        walk(child);
      }
    };
    walk(this);
    return results;
  }
}

const originalDocumentDesc = Object.getOwnPropertyDescriptor(
  globalThis,
  'document',
);
const originalNavigatorDesc = Object.getOwnPropertyDescriptor(
  globalThis,
  'navigator',
);
const originalWindowDesc = Object.getOwnPropertyDescriptor(
  globalThis,
  'window',
);
const originalSetTimeout = globalThis.setTimeout;
const originalClearTimeout = globalThis.clearTimeout;

let elements;
let elementsById;
let documentBody;

function restoreGlobal(name, desc) {
  if (desc) {
    Object.defineProperty(globalThis, name, desc);
  } else {
    delete globalThis[name];
  }
}

function installFakeTimers() {
  const scheduled = [];
  const cleared = [];
  let nextID = 1;
  globalThis.setTimeout = (fn, delay) => {
    const id = nextID++;
    scheduled.push({id, fn, delay});
    return id;
  };
  globalThis.clearTimeout = (id) => {
    cleared.push(id);
  };
  return {scheduled, cleared};
}

function restoreTimers() {
  globalThis.setTimeout = originalSetTimeout;
  globalThis.clearTimeout = originalClearTimeout;
}

before(async () => {
  elements = await import('../static/elements.js');
});

beforeEach(() => {
  elementsById = new Map();
  documentBody = new FakeElement('body');
  Object.defineProperty(globalThis, 'document', {
    value: {
      body: documentBody,
      createElement: (tag) => new FakeElement(tag),
      createElementNS: (ns, tag) => new FakeElement(tag, ns),
      getElementById: (id) => elementsById.get(id) || null,
      querySelectorAll: (selector) => documentBody.querySelectorAll(selector),
    },
    configurable: true,
    writable: true,
  });
});

after(() => {
  restoreGlobal('document', originalDocumentDesc);
  restoreGlobal('navigator', originalNavigatorDesc);
  restoreGlobal('window', originalWindowDesc);
  restoreTimers();
});

test('el sets className only when truthy, skips null/undefined/false, and keeps 0 and empty string', () => {
  const child = elements.el('span', '', 'ok');
  const node = elements.el(
    'div',
    'card active',
    null,
    undefined,
    false,
    0,
    '',
    'text',
    child,
  );
  assert.equal(node.tagName, 'div');
  assert.equal(node.className, 'card active');
  assert.deepEqual(node.children, [0, '', 'text', child]);

  const plain = elements.el('p', '', 'body');
  assert.equal(plain.className, '');
  assert.deepEqual(plain.children, ['body']);
});

test('icon uses SVG namespace, aria-hidden, and handles known and unknown names', () => {
  const svg = elements.icon('open');
  assert.equal(svg.tagName, 'svg');
  assert.equal(svg.namespaceURI, 'http://www.w3.org/2000/svg');
  assert.equal(svg.getAttribute('viewBox'), '0 0 24 24');
  assert.equal(svg.getAttribute('aria-hidden'), 'true');
  assert.equal(svg.getAttribute('class'), 'icon');
  assert.equal(svg.children.length, 1);

  const path = svg.children[0];
  assert.equal(path.tagName, 'path');
  assert.equal(path.namespaceURI, 'http://www.w3.org/2000/svg');
  assert.ok(path.getAttribute('d').length > 0);

  const unknown = elements.icon('does-not-exist');
  assert.equal(unknown.tagName, 'svg');
  assert.equal(unknown.namespaceURI, 'http://www.w3.org/2000/svg');
  assert.equal(unknown.getAttribute('aria-hidden'), 'true');
  assert.equal(unknown.children.length, 1);
  assert.equal(unknown.children[0].tagName, 'path');
  assert.equal(unknown.children[0].getAttribute('d'), '');
});

test('button configures type, classes, icon, and click handler', () => {
  let clicks = 0;
  const btn = elements.button('Save', () => {
    clicks++;
  }, 'check', 'primary');
  assert.equal(btn.tagName, 'button');
  assert.equal(btn.type, 'button');
  assert.equal(btn.className, 'primary');
  assert.equal(btn.children.length, 2);
  assert.equal(btn.children[0].tagName, 'svg');
  assert.equal(btn.children[1], 'Save');

  btn.click();
  assert.equal(clicks, 1);

  const plainBtn = elements.button('Cancel', () => {});
  assert.equal(plainBtn.className, 'plain');
  assert.deepEqual(plainBtn.children, ['Cancel']);
});

test('revised decisions lead with the current summary or excerpt even on legacy data', () => {
  const revision = {kind: 'decision', title: 'Start', supersedes: 'P0001'};
  const compact = {...revision, preview: 'Pause…', truncated: true};
  assert.deepEqual(elements.postListing(compact), {heading: 'Pause…', detail: 'Title · Start'});
  assert.equal(elements.postListing({...compact, summary: 'Hold until Friday'}).heading, 'Hold until Friday');
  const body = '休'.repeat(279) + '🧪more';
  assert.equal(elements.postListing({...revision, kind: 'proposal', body}).heading, body.slice(0, -4) + '…');
  assert.equal(elements.postListing(revision).heading, 'Open the revised post');
  assert.equal(elements.postListing({...revision, kind: 'note', body: 'New'}).heading, 'Start');
});

test('avatar handles Unicode/Chinese, empty/null inputs, and deterministic tone-0..5', () => {
  const cn = elements.avatar('  张伟  ');
  assert.equal(cn.tagName, 'span');
  assert.equal(cn.getAttribute('aria-hidden'), 'true');
  assert.deepEqual(cn.children, ['张']);
  assert.match(cn.className, /^avatar tone-[0-5]$/);

  const emoji = elements.avatar('🚀pilot');
  assert.deepEqual(emoji.children, ['🚀']);
  assert.match(emoji.className, /^avatar tone-[0-5]$/);

  const asciiA = elements.avatar('alice');
  const asciiB = elements.avatar('alice');
  assert.deepEqual(asciiA.children, ['A']);
  assert.equal(asciiA.className, asciiB.className);
  assert.match(asciiA.className, /^avatar tone-[0-5]$/);

  for (const empty of ['', '   ', null, undefined, 0]) {
    const node = elements.avatar(empty);
    assert.deepEqual(node.children, ['?']);
    assert.equal(node.className, 'avatar tone-0');
    assert.equal(node.getAttribute('aria-hidden'), 'true');
  }
});

test('timestamp formats valid ISO, compact relative labels, and guards invalid dates', () => {
  const originalNow = Date.now;
  const fixedNow = Date.parse('2026-06-15T12:00:00.000Z');
  Date.now = () => fixedNow;

  try {
    const iso = '2026-06-15T10:30:00.000Z';
    const full = elements.timestamp(iso);
    assert.equal(full.tagName, 'time');
    assert.equal(full.className, 'muted');
    assert.equal(full.dateTime, iso);
    assert.ok(full.textContent.length > 0);
    assert.equal(full.getAttribute('aria-label'), null);

    // Padded valid ISO strings store trimmed dateTime and format properly.
    const padded = elements.timestamp(` ${iso} `);
    assert.equal(padded.tagName, 'time');
    assert.equal(padded.className, 'muted');
    assert.equal(padded.dateTime, iso);
    assert.equal(padded.textContent, full.textContent);
    assert.equal(padded.getAttribute('aria-label'), null);

    // Compact: < 1 min => Now
    const nowNode = elements.timestamp('2026-06-15T11:59:30.000Z', true);
    assert.equal(nowNode.textContent, 'Now');
    assert.ok(nowNode.getAttribute('aria-label'));

    // Compact: minutes
    const minsNode = elements.timestamp('2026-06-15T11:15:00.000Z', true);
    assert.equal(minsNode.textContent, '45m');
    assert.ok(minsNode.getAttribute('aria-label'));

    // Compact: hours
    const hoursNode = elements.timestamp('2026-06-15T07:00:00.000Z', true);
    assert.equal(hoursNode.textContent, '5h');
    assert.ok(hoursNode.getAttribute('aria-label'));

    // Compact: older than 24h => short locale date
    const oldISO = '2026-06-01T12:00:00.000Z';
    const oldNode = elements.timestamp(oldISO, true);
    const expectedOld = new Date(oldISO).toLocaleDateString(undefined, {
      month: 'short',
      day: 'numeric',
    });
    assert.equal(oldNode.textContent, expectedOld);
    assert.ok(oldNode.getAttribute('aria-label'));

    // Numeric epoch timestamps emit a valid ISO dateTime attribute.
    const epoch = elements.timestamp(0);
    assert.equal(epoch.tagName, 'time');
    assert.equal(epoch.className, 'muted');
    assert.equal(epoch.dateTime, '1970-01-01T00:00:00.000Z');
    assert.ok(epoch.textContent.length > 0);
    assert.equal(epoch.getAttribute('aria-label'), null);

    // Date instances emit a valid ISO dateTime attribute.
    const dateInstance = elements.timestamp(new Date('2026-06-15T10:30:00.000Z'));
    assert.equal(dateInstance.tagName, 'time');
    assert.equal(dateInstance.className, 'muted');
    assert.equal(dateInstance.dateTime, '2026-06-15T10:30:00.000Z');
    assert.equal(dateInstance.textContent, full.textContent);
    assert.equal(dateInstance.getAttribute('aria-label'), null);

    // Cross-realm Date instances emit a valid ISO dateTime attribute.
    const crossRealmDate = vm.runInNewContext(
      "new Date('2026-06-15T10:30:00.000Z')",
    );
    assert.equal(crossRealmDate instanceof Date, false);
    const crossRealmNode = elements.timestamp(crossRealmDate);
    assert.equal(crossRealmNode.tagName, 'time');
    assert.equal(crossRealmNode.className, 'muted');
    assert.equal(crossRealmNode.dateTime, '2026-06-15T10:30:00.000Z');
    assert.equal(crossRealmNode.textContent, full.textContent);
    assert.equal(crossRealmNode.getAttribute('aria-label'), null);

    // Invalid Date instances leave dateTime empty without throwing.
    const invalidDate = elements.timestamp(new Date(NaN));
    assert.equal(invalidDate.tagName, 'time');
    assert.equal(invalidDate.dateTime, '');
    assert.equal(invalidDate.textContent, 'Invalid Date');

    // Invalid date inputs do not throw RangeError.
    const bad = elements.timestamp('not-a-date');
    assert.equal(bad.textContent, 'not-a-date');
    assert.equal(bad.dateTime, '');

    // Padded invalid date strings render trimmed and leave dateTime empty.
    const paddedBad = elements.timestamp('  not-a-date  ');
    assert.equal(paddedBad.textContent, 'not-a-date');
    assert.equal(paddedBad.dateTime, '');

    const badCompact = elements.timestamp('invalid-iso', true);
    assert.equal(badCompact.textContent, 'invalid-iso');
    assert.equal(badCompact.getAttribute('aria-label'), null);

    assert.equal(elements.timestamp('').textContent, '');
    assert.equal(elements.timestamp(undefined).textContent, '');

    for (const emptyOrBool of [null, false, '', '   ', '\t\n', true]) {
      const node = elements.timestamp(emptyOrBool);
      assert.equal(node.dateTime, '');
      assert.equal(node.textContent, '');
    }
  } finally {
    Date.now = originalNow;
  }
});

test('status, verified, and sentenceCase render expected tags and casing', () => {
  assert.equal(elements.sentenceCase('OPEN'), 'Open');
  assert.equal(elements.sentenceCase('resolved'), 'Resolved');
  assert.equal(elements.sentenceCase('cLaImEd'), 'Claimed');
  assert.equal(elements.sentenceCase('🚀pilot'), '🚀pilot');
  assert.equal(elements.sentenceCase('🚀PILOT'), '🚀pilot');
  assert.equal(elements.sentenceCase('\u{10428}abc'), '\u{10400}abc');
  assert.equal(elements.sentenceCase(''), '');
  assert.equal(elements.sentenceCase(null), '');
  assert.equal(elements.sentenceCase(undefined), '');

  for (const state of ['OPEN', 'CLAIMED', 'RESPONDED', 'RESOLVED']) {
    const tag = elements.status({status: state});
    assert.equal(tag.tagName, 'span');
    assert.equal(tag.className, 'tag ' + state.toLowerCase());
    assert.equal(tag.children.length, 2);
    assert.equal(tag.children[0].tagName, 'svg');
    assert.ok(tag.children[0].children[0].getAttribute('d').length > 0);
    assert.equal(tag.children[1], elements.sentenceCase(state));
  }

  for (const missing of [
    undefined,
    null,
    {},
    {status: null},
    {status: ''},
    {status: '   '},
    {status: '\t\n'},
  ]) {
    const tag = elements.status(missing);
    assert.equal(tag.tagName, 'span');
    assert.equal(tag.className, 'tag open');
    assert.equal(tag.children.length, 2);
    assert.equal(tag.children[0].tagName, 'svg');
    assert.ok(tag.children[0].children[0].getAttribute('d').length > 0);
    assert.equal(tag.children[1], 'Open');
  }

  const mixed = elements.status({status: '  rEsOlVeD  '});
  assert.equal(mixed.className, 'tag resolved');
  assert.equal(mixed.children[0].tagName, 'svg');
  assert.ok(mixed.children[0].children[0].getAttribute('d').length > 0);
  assert.equal(mixed.children[1], 'Resolved');

  for (const unknown of ['archived', 'toString']) {
    const tag = elements.status({status: unknown});
    assert.equal(tag.className, 'tag ' + unknown.toLowerCase());
    assert.equal(tag.children[0].tagName, 'svg');
    assert.equal(tag.children[0].children[0].getAttribute('d'), '');
    assert.equal(tag.children[1], elements.sentenceCase(unknown));
  }

  const badge = elements.verified();
  assert.equal(badge.tagName, 'span');
  assert.equal(badge.className, 'tag verified');
  assert.equal(badge.children.length, 2);
  assert.equal(badge.children[0].tagName, 'svg');
  assert.equal(badge.children[1], 'Verified');
});

test('announce updates notice element, replaces prior timer, and clears after 3600ms', () => {
  const notice = new FakeElement('div');
  notice.children = ['stale'];
  elementsById.set('notice', notice);

  const {scheduled, cleared} = installFakeTimers();

  try {
    elements.announce('First notice');
    assert.equal(notice.textContent, 'First notice');
    assert.equal(scheduled.length, 1);
    assert.equal(scheduled[0].delay, 3600);

    elements.announce('Second notice');
    assert.equal(notice.textContent, 'Second notice');
    assert.equal(scheduled.length, 2);
    assert.equal(cleared.includes(scheduled[0].id), true);

    scheduled[1].fn();
    assert.deepEqual(notice.children, []);
    assert.equal(notice.textContent, '');
  } finally {
    restoreTimers();
  }
});

test('copyText writes to clipboard, shows Copied, and restores original children after 1600ms', async () => {
  const written = [];
  Object.defineProperty(globalThis, 'navigator', {
    value: {
      clipboard: {
        writeText: async (text) => {
          written.push(text);
        },
      },
    },
    configurable: true,
    writable: true,
  });

  const {scheduled} = installFakeTimers();
  try {
    const copyIcon = elements.icon('copy');
    const btn = elements.el('button', 'plain small', copyIcon, 'Copy');

    await elements.copyText('hello world', btn);
    assert.deepEqual(written, ['hello world']);
    assert.equal(btn.children.length, 2);
    assert.equal(btn.children[0].tagName, 'svg');
    assert.equal(btn.children[1], 'Copied');
    assert.equal(scheduled.length, 1);
    assert.equal(scheduled[0].delay, 1600);

    scheduled[0].fn();
    assert.deepEqual(btn.children, [copyIcon, 'Copy']);

    // Works cleanly without a button reference.
    await elements.copyText('no button', null);
    assert.deepEqual(written, ['hello world', 'no button']);
    assert.equal(scheduled.length, 1);
  } finally {
    restoreTimers();
    restoreGlobal('navigator', originalNavigatorDesc);
  }
});

test('copyText rapid double-click clears first timer and never gets stuck on Copied', async () => {
  const written = [];
  Object.defineProperty(globalThis, 'navigator', {
    value: {
      clipboard: {
        writeText: async (text) => {
          written.push(text);
        },
      },
    },
    configurable: true,
    writable: true,
  });

  const {scheduled, cleared} = installFakeTimers();
  try {
    const copyIcon = elements.icon('copy');
    const btn = elements.el('button', 'plain small', copyIcon, 'Copy');

    await elements.copyText('first', btn);
    assert.equal(btn.children[1], 'Copied');
    assert.equal(scheduled.length, 1);

    // Click again before the first 1600ms reset timer fires.
    await elements.copyText('second', btn);
    assert.deepEqual(written, ['first', 'second']);
    assert.equal(btn.children[1], 'Copied');
    assert.equal(scheduled.length, 2);
    assert.deepEqual(cleared, [scheduled[0].id]);

    // Second timer restores the original 'Copy' children, never 'Copied'.
    scheduled[1].fn();
    assert.deepEqual(btn.children, [copyIcon, 'Copy']);

    // A later click after reset captures the restored state cleanly.
    await elements.copyText('third', btn);
    assert.equal(btn.children[1], 'Copied');
    assert.equal(scheduled.length, 3);
    scheduled[2].fn();
    assert.deepEqual(btn.children, [copyIcon, 'Copy']);
  } finally {
    restoreTimers();
    restoreGlobal('navigator', originalNavigatorDesc);
  }
});

test('copyText ignores stale overlapping writeText settlements', async () => {
  const pending = [];
  Object.defineProperty(globalThis, 'navigator', {
    value: {
      clipboard: {
        writeText: (text) => new Promise((resolve, reject) => {
          pending.push({text, resolve, reject});
        }),
      },
    },
    configurable: true,
    writable: true,
  });

  const {scheduled} = installFakeTimers();
  try {
    const copyIcon = elements.icon('copy');
    const btn = elements.el('button', 'plain small', copyIcon, 'Copy');

    // Case 1: click 1 rejects late after click 2 resolves.
    const firstReject = elements.copyText('first-reject', btn);
    const secondResolve = elements.copyText('second-ok', btn);
    pending[1].resolve();
    await secondResolve;
    assert.equal(btn.children[1], 'Copied');
    assert.equal(scheduled.length, 1);

    pending[0].reject(new Error('late failure'));
    await firstReject;
    assert.equal(documentBody.children.length, 0);
    assert.equal(btn.children[1], 'Copied');
    assert.equal(scheduled.length, 1);

    scheduled[0].fn();
    assert.deepEqual(btn.children, [copyIcon, 'Copy']);

    // Case 2: click 1 resolves late after click 2 resolves.
    const thirdPending = elements.copyText('third-late', btn);
    const fourthResolve = elements.copyText('fourth-ok', btn);
    pending[3].resolve();
    await fourthResolve;
    assert.equal(btn.children[1], 'Copied');
    assert.equal(scheduled.length, 2);

    scheduled[1].fn();
    assert.deepEqual(btn.children, [copyIcon, 'Copy']);

    pending[2].resolve();
    await thirdPending;
    assert.deepEqual(btn.children, [copyIcon, 'Copy']);
    assert.equal(scheduled.length, 2);
  } finally {
    restoreTimers();
    restoreGlobal('navigator', originalNavigatorDesc);
  }
});

test('copyText opens fallback dialog when clipboard write rejects and removes on close', async () => {
  Object.defineProperty(globalThis, 'navigator', {
    value: {
      clipboard: {
        writeText: async () => {
          throw new Error('Clipboard denied');
        },
      },
    },
    configurable: true,
    writable: true,
  });

  try {
    await elements.copyText('secret snippet', null);
    assert.equal(documentBody.children.length, 1);

    const dialog = documentBody.children[0];
    assert.equal(dialog.tagName, 'dialog');
    assert.equal(dialog.className, 'copy-fallback');
    assert.equal(dialog.getAttribute('aria-label'), 'Copy manually');
    assert.equal(dialog.open, true);

    const area = dialog.children[1];
    assert.equal(area.tagName, 'textarea');
    assert.equal(area.value, 'secret snippet');
    assert.equal(area.readOnly, true);
    assert.equal(area.getAttribute('aria-label'), 'Select and copy');
    assert.equal(area.selected, true);

    const doneBtn = dialog.children[2];
    doneBtn.click();
    assert.equal(dialog.open, false);
    assert.equal(documentBody.children.length, 0);

    // Direct dialog.close() also removes the fallback dialog.
    await elements.copyText('direct close', null);
    assert.equal(documentBody.children.length, 1);
    const secondDialog = documentBody.children[0];
    secondDialog.close();
    assert.equal(secondDialog.open, false);
    assert.equal(documentBody.children.length, 0);

    // If showModal() throws, the dialog is removed from document.body.
    const originalCreateElement = globalThis.document.createElement;
    globalThis.document.createElement = (tag) => {
      const node = originalCreateElement(tag);
      if (tag === 'dialog') {
        node.showModal = () => {
          throw new Error('modal blocked');
        };
      }
      return node;
    };
    try {
      await elements.copyText('showModal fails', null);
      assert.equal(documentBody.children.length, 0);
    } finally {
      globalThis.document.createElement = originalCreateElement;
    }
  } finally {
    restoreGlobal('navigator', originalNavigatorDesc);
  }
});

test('markdown wraps code blocks and tables and falls back to plain-text on render error', async () => {
  const written = [];
  Object.defineProperty(globalThis, 'navigator', {
    value: {
      clipboard: {
        writeText: async (text) => {
          written.push(text);
        },
      },
    },
    configurable: true,
    writable: true,
  });
  const {scheduled} = installFakeTimers();

  try {
    const code = elements.el('code', 'language-go', 'fmt.Println("hi")');
    code.textContent = 'fmt.Println("hi")';
    const pre = elements.el('pre', '', code);
    const plainCode = elements.el('code', '', 'plain snippet');
    plainCode.textContent = 'plain snippet';
    const plainPre = elements.el('pre', '', plainCode);
    const table = elements.el('table', '', elements.el('tr', ''));
    const fragment = elements.el('div', '', pre, plainPre, table);

    Object.defineProperty(globalThis, 'window', {
      value: {
        renderMarkdown: () => fragment,
      },
      configurable: true,
      writable: true,
    });

    const result = elements.markdown('```go\nfmt.Println("hi")\n```');
    assert.equal(result.tagName, 'div');
    assert.equal(result.className, 'prose');

    const frame = fragment.children[0];
    assert.equal(frame.tagName, 'div');
    assert.equal(frame.className, 'code-frame');
    assert.equal(frame.getAttribute('role'), 'group');
    assert.equal(frame.getAttribute('aria-label'), 'go code block');
    assert.equal(frame.children.length, 2);

    const label = frame.children[0];
    assert.equal(label.tagName, 'div');
    assert.equal(label.className, 'code-label');
    assert.deepEqual(label.children[0].children, ['go']);
    const copyBtn = label.children[1];
    assert.equal(copyBtn.tagName, 'button');
    assert.equal(copyBtn.children[1], 'Copy');

    copyBtn.click();
    await Promise.resolve();
    assert.deepEqual(written, ['fmt.Println("hi")']);
    assert.equal(copyBtn.children[1], 'Copied');
    assert.equal(scheduled.length, 1);

    const wrappedPre = frame.children[1];
    assert.equal(wrappedPre, pre);
    assert.equal(wrappedPre.tabIndex, 0);
    assert.equal(wrappedPre.getAttribute('role'), null);
    assert.equal(wrappedPre.getAttribute('aria-label'), null);

    const defaultFrame = fragment.children[1];
    assert.equal(defaultFrame.className, 'code-frame');
    assert.equal(defaultFrame.getAttribute('role'), 'group');
    assert.equal(defaultFrame.getAttribute('aria-label'), 'Code block');
    assert.deepEqual(defaultFrame.children[0].children[0].children, ['Code']);
    const defaultCopyBtn = defaultFrame.children[0].children[1];
    defaultCopyBtn.click();
    await Promise.resolve();
    assert.deepEqual(written, ['fmt.Println("hi")', 'plain snippet']);
    assert.equal(defaultCopyBtn.children[1], 'Copied');

    const tableWrap = fragment.children[2];
    assert.equal(tableWrap.tagName, 'div');
    assert.equal(tableWrap.className, 'table-wrap');
    assert.equal(tableWrap.tabIndex, 0);
    assert.equal(tableWrap.getAttribute('role'), 'group');
    assert.equal(tableWrap.getAttribute('aria-label'), 'Table');
    assert.equal(tableWrap.children[0], table);

    // Falls back to .plain-text when window.renderMarkdown throws.
    Object.defineProperty(globalThis, 'window', {
      value: {
        renderMarkdown: () => {
          throw new Error('boom');
        },
      },
      configurable: true,
      writable: true,
    });

    const fallback = elements.markdown('raw fallback text');
    assert.equal(fallback.className, 'prose');
    assert.equal(fallback.children.length, 1);
    assert.equal(fallback.children[0].tagName, 'div');
    assert.equal(fallback.children[0].className, 'plain-text');
    assert.deepEqual(fallback.children[0].children, ['raw fallback text']);
  } finally {
    restoreTimers();
    restoreGlobal('navigator', originalNavigatorDesc);
    restoreGlobal('window', originalWindowDesc);
  }
});

test('clearNotice cancels pending timer and clears notice content', () => {
  const {scheduled, cleared} = installFakeTimers();
  try {
    const notice = new FakeElement('div');
    elementsById.set('notice', notice);
    elements.announce('Saved!');
    assert.equal(notice.textContent, 'Saved!');
    assert.equal(scheduled.length, 1);

    elements.clearNotice();
    assert.ok(cleared.includes(scheduled[0].id));
    assert.equal(notice.textContent, '');
    assert.deepEqual(notice.children, []);
  } finally {
    restoreTimers();
  }
});

test('copyText closes existing dialog.copy-fallback instead of stacking duplicates', async () => {
  Object.defineProperty(globalThis, 'navigator', {
    value: {
      clipboard: {
        writeText: async () => {
          throw new Error('denied');
        },
      },
    },
    configurable: true,
    writable: true,
  });
  try {
    await elements.copyText('first');
    const firstDialogs = document.querySelectorAll('dialog.copy-fallback');
    assert.equal(firstDialogs.length, 1);
    assert.equal(firstDialogs[0].open, true);

    await elements.copyText('second');
    const secondDialogs = document.querySelectorAll('dialog.copy-fallback');
    assert.equal(secondDialogs.length, 1);
    assert.equal(secondDialogs[0].open, true);
    assert.equal(firstDialogs[0].open, false);
    assert.equal(secondDialogs[0].children[1].value, 'second');
  } finally {
    restoreGlobal('navigator', originalNavigatorDesc);
  }
});

test('markdown skips wrapping pre.math-fallback > code blocks', () => {
  const fragment = new FakeElement('div');
  const mathPre = new FakeElement('pre');
  mathPre.className = 'math-fallback';
  const mathCode = new FakeElement('code');
  mathCode.textContent = '\\badcmd';
  mathPre.append(mathCode);

  const inlinePre = new FakeElement('pre');
  const inlineCode = new FakeElement('code');
  inlineCode.className = 'math-fallback';
  inlineCode.textContent = '\\other';
  inlinePre.append(inlineCode);

  const realPre = new FakeElement('pre');
  const realCode = new FakeElement('code');
  realCode.className = 'language-js';
  realCode.textContent = 'const x = 1;';
  realPre.append(realCode);

  fragment.append(mathPre, inlinePre, realPre);

  Object.defineProperty(globalThis, 'window', {
    value: {renderMarkdown: () => fragment},
    configurable: true,
    writable: true,
  });
  try {
    const prose = elements.markdown('math');
    assert.equal(prose.children[0].children[0], mathPre);
    assert.equal(prose.children[0].children[0].getAttribute('role'), null);
    assert.equal(prose.children[0].children[1], inlinePre);
    assert.equal(prose.children[0].children[1].getAttribute('role'), null);
    const realFrame = prose.children[0].children[2];
    assert.equal(realFrame.className, 'code-frame');
    assert.equal(realFrame.getAttribute('role'), 'group');
    assert.equal(realFrame.getAttribute('aria-label'), 'js code block');
  } finally {
    restoreGlobal('window', originalWindowDesc);
  }
});

test('hasPriorVerification and verificationBadge distinguish verified, needs re-verify, and unverified', () => {
  assert.equal(elements.hasPriorVerification(null), false);
  assert.equal(elements.hasPriorVerification({verified: false}), false);
  assert.equal(elements.hasPriorVerification({verified: false, verified_by: 'alice'}), true);
  assert.equal(elements.hasPriorVerification({verified: false, verified_at: '2026-12-25T00:00:00Z'}), true);
  assert.equal(elements.hasPriorVerification({verified: false, evidence_id: 'P0002'}), true);
  assert.equal(elements.hasPriorVerification({verified: false, evidence_ids: ['P0002']}), true);

  const verifiedBadge = elements.verificationBadge({verified: true, verified_by: 'alice'});
  assert.equal(verifiedBadge.className, 'tag verified');
  assert.equal(verifiedBadge.children[1], 'Verified');

  const reverifyBadge = elements.verificationBadge({
    verified: false,
    verified_by: 'alice',
    evidence_id: 'P0002',
  });
  assert.equal(reverifyBadge.className, 'tag reverify');
  assert.equal(reverifyBadge.children[1], 'Needs re-verify');

  const unverifiedBadge = elements.verificationBadge({verified: false});
  assert.equal(unverifiedBadge.className, 'tag unverified');
  assert.equal(unverifiedBadge.children[1], 'Unverified');
});
