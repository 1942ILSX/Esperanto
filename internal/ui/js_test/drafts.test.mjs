import assert from 'node:assert/strict';
import {after, beforeEach, test} from 'node:test';

import {
  clearDraft,
  draftKey,
  listDrafts,
  loadDraft,
  onDraftsChange,
  saveDraft,
} from '../static/drafts.js';
import {
  addSavedSearch,
  getActor,
  getConsumer,
  getSavedSearches,
  getTheme,
  removeSavedSearch,
  setActor,
  setTheme,
} from '../static/preferences.js';

class MemoryStorage {
  constructor() {
    this.map = new Map();
    this.throwOnGet = null;
    this.throwOnSet = null;
    this.throwOnRemove = null;
    this.throwOnKey = null;
  }

  get length() {
    return this.map.size;
  }

  key(index) {
    if (this.throwOnKey) {
      throw this.throwOnKey;
    }
    const keys = Array.from(this.map.keys());
    return index >= 0 && index < keys.length ? keys[index] : null;
  }

  getItem(key) {
    if (this.throwOnGet) {
      throw this.throwOnGet;
    }
    return this.map.has(key) ? this.map.get(key) : null;
  }

  setItem(key, value) {
    if (this.throwOnSet) {
      throw this.throwOnSet;
    }
    this.map.set(String(key), String(value));
  }

  removeItem(key) {
    if (this.throwOnRemove) {
      throw this.throwOnRemove;
    }
    this.map.delete(String(key));
  }

  clear() {
    this.map.clear();
  }
}

const originalLocalStorageDesc = Object.getOwnPropertyDescriptor(
  globalThis,
  'localStorage',
);

let storage;

function restoreLocalStorage() {
  if (originalLocalStorageDesc) {
    Object.defineProperty(globalThis, 'localStorage', originalLocalStorageDesc);
  } else {
    delete globalThis.localStorage;
  }
}

beforeEach(() => {
  storage = new MemoryStorage();
  Object.defineProperty(globalThis, 'localStorage', {
    value: storage,
    configurable: true,
    writable: true,
  });
});

after(() => {
  restoreLocalStorage();
});

test('draftKey isolates colons, slashes, Unicode, and whitespace on actor', () => {
  const k1 = draftKey('proj', 'a:b', 'post:new');
  const k2 = draftKey('proj:a', 'b', 'post:new');
  assert.notEqual(k1, k2);
  assert.equal(k1, 'esperanto:draft:proj:a%3Ab:post:new');
  assert.equal(k2, 'esperanto:draft:proj%3Aa:b:post:new');

  const kUnicode = draftKey('项目/测试', '张 三', 'reply:P0001');
  assert.equal(
    kUnicode,
    `esperanto:draft:${encodeURIComponent('项目/测试')}:${encodeURIComponent('张 三')}:reply:P0001`,
  );

  // Whitespace normalization on actor maps blank values to "human".
  assert.equal(draftKey('p1', '  alice  ', 's1'), draftKey('p1', 'alice', 's1'));
  assert.equal(draftKey('p1', '', 's1'), draftKey('p1', 'human', 's1'));
  assert.equal(draftKey('p1', '   \t\n  ', 's1'), draftKey('p1', 'human', 's1'));
  assert.equal(draftKey('p1', null, 's1'), draftKey('p1', 'human', 's1'));
  assert.equal(draftKey('p1', undefined, 's1'), draftKey('p1', 'human', 's1'));
});

test('saveDraft, loadDraft, and clearDraft round-trip metadata and respect guards', () => {
  // Invalid inputs return false / null and do not write.
  assert.equal(saveDraft('', 'alice', 's1', {body: 'x'}), false);
  assert.equal(saveDraft('p1', 'alice', '', {body: 'x'}), false);
  assert.equal(saveDraft('p1', 'alice', 's1', null), false);
  assert.equal(saveDraft('p1', 'alice', 's1', 'text'), false);
  assert.equal(saveDraft('p1', 'alice', 's1', []), false);
  assert.equal(saveDraft('p1', 'alice', 's1', [{body: 'x'}]), false);
  assert.equal(storage.length, 0);

  assert.equal(loadDraft('', 'alice', 's1'), null);
  assert.equal(loadDraft('p1', 'alice', ''), null);
  assert.equal(loadDraft('p1', 'alice', 'missing'), null);

  // Authoritative metadata overwrites any caller-provided metadata keys.
  const ok = saveDraft('p1', '  alice  ', 'post:new', {
    title: '中文标题',
    body: '正文内容',
    slot: 'spoofed',
    actor: 'mallory',
    projectID: 'other',
    updatedAt: '1999-01-01T00:00:00.000Z',
  });
  assert.equal(ok, true);

  const loaded = loadDraft('p1', 'alice', 'post:new');
  assert.ok(loaded);
  assert.equal(loaded.title, '中文标题');
  assert.equal(loaded.body, '正文内容');
  assert.equal(loaded.slot, 'post:new');
  assert.equal(loaded.actor, 'alice');
  assert.equal(loaded.projectID, 'p1');
  assert.notEqual(loaded.updatedAt, '1999-01-01T00:00:00.000Z');
  assert.equal(Number.isNaN(Date.parse(loaded.updatedAt)), false);

  // Same draft is readable via whitespace-padded actor.
  assert.deepEqual(loadDraft('p1', ' alice ', 'post:new'), loaded);

  // Corrupt, array, or non-object stored values return null.
  storage.setItem(draftKey('p1', 'alice', 'corrupt'), '{not json');
  storage.setItem(draftKey('p1', 'alice', 'primitive'), '"hello"');
  storage.setItem(draftKey('p1', 'alice', 'nullval'), 'null');
  storage.setItem(draftKey('p1', 'alice', 'array'), '[]');
  storage.setItem(draftKey('p1', 'alice', 'nonempty-array'), '[{"body":"x"}]');
  assert.equal(loadDraft('p1', 'alice', 'corrupt'), null);
  assert.equal(loadDraft('p1', 'alice', 'primitive'), null);
  assert.equal(loadDraft('p1', 'alice', 'nullval'), null);
  assert.equal(loadDraft('p1', 'alice', 'array'), null);
  assert.equal(loadDraft('p1', 'alice', 'nonempty-array'), null);

  // clearDraft removes only the targeted slot and ignores empty guards.
  saveDraft('p1', 'bob', 'post:new', {body: 'bob draft'});
  clearDraft('', 'alice', 'post:new');
  clearDraft('p1', 'alice', '');
  assert.ok(loadDraft('p1', 'alice', 'post:new'));

  clearDraft('p1', '  alice  ', 'post:new');
  assert.equal(loadDraft('p1', 'alice', 'post:new'), null);
  assert.equal(loadDraft('p1', 'bob', 'post:new').body, 'bob draft');
});

test('listDrafts sorts newest-first, isolates actors, and skips corrupt entries', () => {
  assert.deepEqual(listDrafts('', 'alice'), []);

  const originalToISOString = Date.prototype.toISOString;
  const timestamps = [
    '2026-01-01T00:00:01.000Z',
    '2026-01-01T00:00:03.000Z',
    '2026-01-01T00:00:02.000Z',
  ];
  let idx = 0;
  Date.prototype.toISOString = () => timestamps[idx++];
  try {
    saveDraft('proj', 'a:b', 'old', {body: 'first'});
    saveDraft('proj', 'a:b', 'newest', {body: 'third'});
    saveDraft('proj', 'a:b', 'mid', {body: 'second'});
  } finally {
    Date.prototype.toISOString = originalToISOString;
  }

  // Entries that must be excluded from listDrafts('proj', 'a:b').
  saveDraft('proj:a', 'b', 'collision', {body: 'wrong actor/project'});
  saveDraft('proj', 'other', 'other-actor', {body: 'wrong actor'});
  storage.setItem('esperanto:actor:proj', 'a:b');
  storage.setItem(draftKey('proj', 'a:b', 'corrupt'), '{broken');
  storage.setItem(draftKey('proj', 'a:b', 'empty'), '');
  storage.setItem(draftKey('proj', 'a:b', 'primitive'), '42');
  storage.setItem(draftKey('proj', 'a:b', 'array'), '[]');
  storage.setItem(draftKey('proj', 'a:b', 'nonempty-array'), '[{"body":"x"}]');

  // Legacy entry without explicit slot field falls back to key suffix.
  storage.setItem(
    draftKey('proj', 'a:b', 'legacy:slot'),
    JSON.stringify({body: 'legacy', updatedAt: '2025-12-31T00:00:00.000Z'}),
  );

  const drafts = listDrafts('proj', '  a:b  ');
  assert.deepEqual(
    drafts.map((d) => [d.slot, d.body]),
    [
      ['newest', 'third'],
      ['mid', 'second'],
      ['old', 'first'],
      ['legacy:slot', 'legacy'],
    ],
  );
});

test('onDraftsChange notifies on save/clear, unsubscribes, and isolates throwing listeners', () => {
  const noopUnsub = onDraftsChange('not-a-function');
  assert.equal(typeof noopUnsub, 'function');
  noopUnsub();

  const eventsA = [];
  const eventsB = [];
  const listenerA = (detail) => eventsA.push(detail);
  const throwingListener = () => {
    throw new Error('listener boom');
  };
  const listenerB = (detail) => eventsB.push(detail);

  const unsubA = onDraftsChange(listenerA);
  const unsubDuplicate = onDraftsChange(listenerA);
  const unsubThrow = onDraftsChange(throwingListener);
  const unsubB = onDraftsChange(listenerB);

  try {
    // Guarded no-ops must not fire listeners.
    saveDraft('', 'alice', 's1', {body: 'x'});
    clearDraft('p1', 'alice', '');
    assert.equal(eventsA.length, 0);
    assert.equal(eventsB.length, 0);

    // saveDraft fires once per registered listener (Set dedup) with normalized actor.
    assert.equal(saveDraft('p1', '  alice  ', 's1', {body: 'hello'}), true);
    assert.equal(saveDraft('p1', '   ', 's2', {body: 'anon'}), true);
    assert.equal(loadDraft('p1', 'alice', 's1').body, 'hello');

    assert.deepEqual(eventsA, [
      {projectID: 'p1', actor: 'alice', slot: 's1'},
      {projectID: 'p1', actor: 'human', slot: 's2'},
    ]);
    assert.deepEqual(eventsB, eventsA);

    // clearDraft fires with normalized actor.
    clearDraft('p1', '  alice  ', 's1');
    assert.equal(loadDraft('p1', 'alice', 's1'), null);
    assert.deepEqual(eventsA[2], {projectID: 'p1', actor: 'alice', slot: 's1'});
    assert.deepEqual(eventsB[2], {projectID: 'p1', actor: 'alice', slot: 's1'});

    // Unsubscribed listener stops receiving future events.
    unsubA();
    saveDraft('p1', 'bob', 's3', {body: 'after unsub'});
    assert.equal(eventsA.length, 3);
    assert.equal(eventsB.length, 4);
    assert.deepEqual(eventsB[3], {projectID: 'p1', actor: 'bob', slot: 's3'});
  } finally {
    unsubA();
    unsubDuplicate();
    unsubThrow();
    unsubB();
  }
});

test('getActor, setActor, and getConsumer normalize names and isolate projects', () => {
  assert.equal(getActor(''), 'human');
  assert.equal(getActor('proj-1'), 'human');
  assert.equal(getConsumer('proj-1'), 'web-human');

  assert.equal(setActor('proj-1', '  小李  '), '小李');
  assert.equal(getActor('proj-1'), '小李');
  assert.equal(getActor('proj-2'), 'human');
  assert.equal(getConsumer('proj-1'), 'web-小李');
  assert.equal(getConsumer('proj-1', '   '), 'web-小李');
  assert.equal(getConsumer('proj-1', ''), 'web-小李');
  assert.equal(getConsumer('proj-1', '  reviewer  '), 'web-reviewer');

  // Blank actor resets to "human".
  assert.equal(setActor('proj-1', '   '), 'human');
  assert.equal(getActor('proj-1'), 'human');

  // Empty projectID returns normalized actor without writing storage.
  assert.equal(setActor('', '  alice  '), 'alice');
  assert.equal(storage.map.has('esperanto:actor:'), false);

  // Special characters in projectID are escaped.
  setActor('a:b/c', 'alice');
  assert.equal(storage.getItem('esperanto:actor:a%3Ab%2Fc'), 'alice');
  assert.equal(getActor('a:b/c'), 'alice');
});

test('getSavedSearches, addSavedSearch, and removeSavedSearch deduplicate and reorder', () => {
  assert.deepEqual(getSavedSearches(''), []);
  assert.deepEqual(getSavedSearches('p1'), []);

  // Corrupt, non-array, and invalid entries are safely handled.
  storage.setItem('esperanto:searches:p1', '{bad');
  assert.deepEqual(getSavedSearches('p1'), []);
  storage.setItem('esperanto:searches:p1', '{"a":1}');
  assert.deepEqual(getSavedSearches('p1'), []);
  storage.setItem(
    'esperanto:searches:p1',
    JSON.stringify(['  ok  ', '', '   ', 123, null, 'second', 'ok', '  second\t', '中文', '中文 ']),
  );
  assert.deepEqual(getSavedSearches('p1'), ['ok', 'second', '中文']);

  storage.clear();
  assert.deepEqual(addSavedSearch('', 'status:open'), []);
  assert.deepEqual(addSavedSearch('p1', '   '), []);

  assert.deepEqual(addSavedSearch('p1', '  status:open  '), ['status:open']);
  assert.deepEqual(addSavedSearch('p1', '中文查询'), ['中文查询', 'status:open']);
  assert.deepEqual(addSavedSearch('p1', 'type:bug'), [
    'type:bug',
    '中文查询',
    'status:open',
  ]);

  // Duplicate moves to the front without duplicating.
  assert.deepEqual(addSavedSearch('p1', '  status:open '), [
    'status:open',
    'type:bug',
    '中文查询',
  ]);
  assert.deepEqual(getSavedSearches('p1'), [
    'status:open',
    'type:bug',
    '中文查询',
  ]);

  // Project isolation.
  addSavedSearch('p:2', 'other');
  assert.deepEqual(getSavedSearches('p:2'), ['other']);
  assert.equal(getSavedSearches('p1').length, 3);

  // removeSavedSearch keeps order, trims query, and guards empty inputs.
  assert.deepEqual(removeSavedSearch('', 'status:open'), []);
  assert.deepEqual(removeSavedSearch('p1', '   '), ['status:open', 'type:bug', '中文查询']);
  assert.deepEqual(removeSavedSearch('p1', '  type:bug  '), ['status:open', '中文查询']);
  assert.deepEqual(removeSavedSearch('p1', 'nonexistent'), ['status:open', '中文查询']);
  assert.deepEqual(getSavedSearches('p1'), ['status:open', '中文查询']);
});

test('storage exceptions are handled cleanly without notifying draft listeners', () => {
  const events = [];
  const unsub = onDraftsChange((detail) => events.push(detail));
  try {
    storage.throwOnSet = new Error('QuotaExceededError');
    assert.equal(saveDraft('p1', 'alice', 's1', {body: 'nope'}), false);
    assert.equal(events.length, 0);
    assert.equal(setActor('p1', '  alice  '), 'alice');

    storage.throwOnSet = null;
    storage.throwOnGet = new Error('SecurityError');
    assert.equal(loadDraft('p1', 'alice', 's1'), null);
    assert.equal(getActor('p1'), 'human');
    assert.deepEqual(getSavedSearches('p1'), []);

    storage.throwOnGet = null;
    storage.throwOnKey = new Error('SecurityError');
    assert.deepEqual(listDrafts('p1', 'alice'), []);

    storage.throwOnKey = null;
    storage.throwOnRemove = new Error('SecurityError');
    assert.doesNotThrow(() => clearDraft('p1', 'alice', 's1'));
    assert.equal(events.length, 0);

    // Circular objects and BigInt values fail serialization cleanly without notifying.
    storage.throwOnRemove = null;
    const circular = {body: 'loop'};
    circular.self = circular;
    assert.equal(saveDraft('p1', 'alice', 'circ', circular), false);
    assert.equal(saveDraft('p1', 'alice', 'bigint', {count: 1n}), false);
    assert.equal(events.length, 0);
    assert.equal(loadDraft('p1', 'alice', 'circ'), null);
    assert.equal(loadDraft('p1', 'alice', 'bigint'), null);
  } finally {
    unsub();
  }
});

test('getTheme and setTheme persist light/dark, clear system, normalize invalid values, and ignore storage errors', () => {
  assert.equal(getTheme(), 'system');

  assert.equal(setTheme('dark'), 'dark');
  assert.equal(storage.getItem('esperanto:theme'), 'dark');
  assert.equal(getTheme(), 'dark');

  assert.equal(setTheme('  LIGHT  '), 'light');
  assert.equal(storage.getItem('esperanto:theme'), 'light');
  assert.equal(getTheme(), 'light');

  // Unknown stored value falls back to 'system'.
  storage.setItem('esperanto:theme', 'sepia');
  assert.equal(getTheme(), 'system');

  // Setting 'system' or unknown values removes the key from storage.
  assert.equal(setTheme('dark'), 'dark');
  assert.equal(storage.map.has('esperanto:theme'), true);
  assert.equal(setTheme('system'), 'system');
  assert.equal(storage.map.has('esperanto:theme'), false);
  assert.equal(getTheme(), 'system');

  assert.equal(setTheme('light'), 'light');
  assert.equal(setTheme('invalid-mode'), 'system');
  assert.equal(storage.map.has('esperanto:theme'), false);
  assert.equal(setTheme(null), 'system');
  assert.equal(storage.map.has('esperanto:theme'), false);

  // Storage failures never throw.
  storage.throwOnSet = new Error('QuotaExceededError');
  assert.equal(setTheme('dark'), 'dark');
  storage.throwOnSet = null;

  storage.throwOnGet = new Error('SecurityError');
  assert.equal(getTheme(), 'system');
  storage.throwOnGet = null;

  storage.throwOnRemove = new Error('SecurityError');
  assert.equal(setTheme('system'), 'system');
  storage.throwOnRemove = null;
});

test('saved searches only report changes that were persisted', () => {
  addSavedSearch('p1', 'first');
  storage.throwOnSet = new Error('QuotaExceededError');
  assert.deepEqual(addSavedSearch('p1', 'second'), ['first']);
  assert.deepEqual(removeSavedSearch('p1', 'first'), ['first']);
  assert.deepEqual(getSavedSearches('p1'), ['first']);
});

test('the draft storage key owns the slot even with inconsistent metadata', () => {
  storage.setItem(draftKey('p', 'a', 'reply:P1'), JSON.stringify({slot: 'post:new', body: 'old'}));
  assert.equal(listDrafts('p', 'a')[0].slot, 'reply:P1');
});
