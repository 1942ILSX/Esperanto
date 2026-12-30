import assert from 'node:assert/strict';
import {after, afterEach, before, beforeEach, test} from 'node:test';
import {setImmediate as flush} from 'node:timers/promises';

import {FakeElement, installDomGlobals, mockHost} from './dom_stub.mjs';

const project = {id: 'fixture', name: 'Atlas'};
const options = {actor: 'author', tracks: [{name: 'quiet'}, {name: 'busy'}], track: 'quiet'};
const originalFetch = globalThis.fetch;
const originalFormData = globalThis.FormData;
const page = (entries) => ({entries, total: entries.length, offset: 0, more: false});
const responses = [];
const calls = [];
let env;
let modal;
let openResearch;
let closeModal;

before(async () => {
  env = installDomGlobals();
  modal = env.modal;
  // The shared stub has no native HTML form collection or FormData.
  FakeElement.prototype.prepend = function(...items) {
    this.replaceChildren(...items, ...this.childNodes);
  };
  Object.defineProperty(FakeElement.prototype, 'elements', {
    configurable: true,
    get() {
      const controls = this.querySelectorAll('input, textarea, select, button');
      controls.namedItem = (name) => controls.find((c) => c.name === name);
      return controls;
    },
  });
  globalThis.FormData = class extends Map {
    constructor(form) {
      super(form.elements.filter((c) => c.name && !c.disabled).map((c) => [c.name, c.value]));
    }
  };
  globalThis.fetch = mockHost(async (_, request) => {
    calls.push(JSON.parse(request.body));
    const response = await responses.shift();
    if (response?.error) return {ok: false, status: 409, json: async () => response};
    return {ok: true, status: 200, json: async () => ({extensions: {research: response}})};
  });
  ({openResearch} = await import('../static/research.js'));
  ({closeModal} = await import('../static/modals.js'));
});

beforeEach(() => {
  calls.length = 0;
  responses.length = 0;
  env.sessionStorage.setItem('esperanto:session:' + env.location.origin, JSON.stringify({
    token: 'fixture-session', project, capabilities: {plugins: true},
  }));
});

afterEach(() => closeModal());

after(() => {
  env.restore();
  delete FakeElement.prototype.prepend;
  delete FakeElement.prototype.elements;
  globalThis.fetch = originalFetch;
  globalThis.FormData = originalFormData;
});

function button(label, root = modal) {
  const match = root.querySelectorAll('button').find((node) => node.textContent === label);
  assert.ok(match, 'Missing ' + label + ' in ' + root.textContent);
  return match;
}

async function click(label, root) {
  button(label, root).click();
  await flush();
}

function control(name) {
  const field = modal.querySelector('form').elements.find((c) => c.name === name);
  assert.ok(field, 'Missing control ' + name);
  return field;
}

async function submit(changes = {}) {
  for (const [key, value] of Object.entries(changes)) control(key).value = value;
  modal.querySelector('form').dispatchEvent({type: 'submit'});
  await flush();
}

const a = {id: 'B0001', title: 'A', dataset: 'Panel X', result: '60%', post_id: 'P0001'};
const b = {id: 'B0002', title: 'B', dataset: 'Panel Y', result: '65%'};
const release = {scope: 'release', source: 'release', version: 2, baseline: a};
const inherited = {scope: 'track', source: 'default', inherited: true, track: 'quiet', version: 7, baseline: a};
const override = {...inherited, baseline: b, source: 'track', inherited: false, version: 8};

test('choosing a track baseline retains the displayed inheritance token and retries safely', async () => {
  const conflict = {error: {code: 'conflict', message: 'Reload this selection', current_version: 8}};
  responses.push({release, research: inherited}, page([b]), conflict, conflict, conflict);
  openResearch({...options, section: 'baseline'});
  await flush();
  assert.match(modal.textContent, /Inherited from project default/);
  assert.equal(modal.querySelectorAll('article')[1].textContent.includes('Clear selection'), false);
  await click('Change selection', modal.querySelectorAll('article')[1]);
  await click('Select B0002');
  await submit({reason: 'New protocol'});
  assert.deepEqual(calls.at(-1).plugin, {
    name: 'research', action: 'baseline.select', version: 1,
    input: {scope: 'track', track: 'quiet', id: b.id, expected_version: 7, reason: 'New protocol'},
  });
  const id = calls.at(-1).request_id;
  assert.match(id, /^web_/);
  assert.match(modal.textContent, /Reload this selection/);
  assert.equal(control('reason').value, 'New protocol');
  assert.equal(control('reason').disabled, false);
  await submit();
  assert.equal(calls.at(-1).request_id, id);
  await submit({reason: 'Corrected reason'});
  assert.notEqual(calls.at(-1).request_id, id);
  assert.equal(calls.at(-1).plugin.input.expected_version, 7);
});

test('different panels show independent results and clearing a track only restores inheritance', async () => {
  responses.push({release, research: override}, inherited, {release, research: inherited});
  openResearch({...options, section: 'baseline'});
  await flush();
  const [official, research] = modal.querySelectorAll('article');
  assert.match(official.textContent, /Official release.*Panel X.*60%/);
  assert.match(research.textContent, /Track override.*Panel Y.*65%/);
  assert.doesNotMatch(modal.textContent, /[+]5|improvement|promotion/i);
  await click('Clear selection', research);
  await submit({reason: 'Shared protocol'});
  assert.equal(calls[1].plugin.action, 'baseline.clear');
  assert.deepEqual(calls[1].plugin.input, {
    scope: 'track', track: 'quiet', expected_version: 8, reason: 'Shared protocol',
  });
  assert.match(modal.textContent, /Inherited from project default/);
});

test('adding an immutable record never selects or promotes it', async () => {
  responses.push({release, research: override}, b, b);
  openResearch({...options, section: 'baseline'});
  await flush();
  await click('New baseline');
  await submit({title: 'B', dataset: 'Panel Y', result: '65%'});
  assert.deepEqual(calls.map((c) => c.plugin.action), ['baseline.show', 'baseline.add', 'baseline.show']);
  assert.deepEqual(calls.at(-1).plugin.input, {id: b.id});
  assert.match(modal.textContent, /Panel Y/);
});

test('selection history uses the release scope even when viewing a track', async () => {
  responses.push({release, research: override},
      page([{version: 2, new_id: a.id, new_source: 'release', reason: 'Approved', actor: 'editor'}]), a);
  openResearch({...options, section: 'baseline'});
  await flush();
  await click('History', modal.querySelectorAll('article')[0]);
  assert.deepEqual(calls.at(-1).plugin.input, {scope: 'release', limit: 10, offset: 0});
  assert.match(modal.textContent, /editor.*Approved/);
  await click('B0001 · Official release');
  assert.deepEqual(calls.at(-1).plugin.input, {id: a.id});
});

const entry = {
  id: 'L0001', version: 1, topic: 'Sampling', track: 'quiet', verdict: 'NULL', status: 'RECORDED',
  conditions: 'v1 / sample X', reason: 'No effect', retry_when: 'Rules change',
  from: 'P0007', hypothesis: '<img src=x> should help',
};
const reopened = {...entry, version: 2, status: 'REOPENED', change_reason: 'New v2 rules'};

test('creating a ledger entry from a post captures its original ID, track and conditions', async () => {
  responses.push(entry, entry);
  openResearch({...options, track: 'busy', sourcePost: {id: 'P0007', track: 'quiet'}});
  assert.equal(control('from').value, 'P0007');
  assert.equal(control('track').value, 'quiet');
  assert.equal(control('verdict').value, '');
  assert.equal(control('verdict').required, true);
  await submit({topic: entry.topic, hypothesis: entry.hypothesis, conditions: entry.conditions,
    verdict: 'NULL', reason: entry.reason, retry_when: entry.retry_when});
  assert.equal(calls[0].plugin.action, 'ledger.add');
  assert.equal(calls[0].plugin.input.from, 'P0007');
  assert.equal(calls[0].plugin.input.track, 'quiet');
  assert.equal(calls[0].plugin.input.conditions, 'v1 / sample X');
  assert.match(modal.textContent, /NULL.*v1 \/ sample X.*Rules change/);
  assert.equal(modal.querySelector('img'), null);
});

test('ledger filters persist through pagination, reopening and an explicit correction', async () => {
  responses.push(page([]), {...page([entry]), more: true, total: 2},
      {...page([entry]), offset: 1, total: 2}, entry, reopened, reopened, entry, entry);
  openResearch({...options, section: 'ledger'});
  await flush();
  await submit({query: 'sample', topic: 'Sampling', verdict: 'NULL', state: 'RECORDED'});
  await click('Next');
  assert.equal(calls.at(-1).plugin.action, 'ledger.search');
  assert.deepEqual(calls.at(-1).plugin.input, {
    track: 'quiet', query: 'sample', topic: 'Sampling', verdict: 'NULL', state: 'RECORDED', offset: 1, limit: 10,
  });
  await click(entry.hypothesis);
  await click('Reopen');
  await submit({change_reason: 'New v2 rules'});
  assert.equal(calls[4].plugin.action, 'ledger.reopen');
  assert.equal(calls[4].plugin.input.expected_version, 1);
  assert.equal('verdict' in calls[4].plugin.input, false);
  assert.match(modal.textContent, /REOPENED · Previous verdict NULL/);
  await click('Record verdict');
  assert.equal(control('verdict').value, '');
  await submit({verdict: 'CLOSED', change_reason: 'Deferred until a new panel'});
  assert.equal(calls[6].plugin.action, 'ledger.revise');
  assert.equal(calls[6].plugin.input.expected_version, 2);
  assert.equal(calls[6].plugin.input.verdict, 'CLOSED');
});

test('reopened ledger history shows the original revision without allowing edits', async () => {
  responses.push(page([reopened]), reopened, page([reopened, entry]), entry);
  const sources = [];
  openResearch({...options, section: 'ledger', onPost: (id) => sources.push(id)});
  await flush();
  await click(entry.hypothesis);
  await click('History');
  await click('L0001@v1 · NULL');
  assert.deepEqual(calls.at(-1).plugin.input, {id: 'L0001@v1'});
  assert.match(modal.textContent, /Historical revision/);
  assert.doesNotMatch(modal.textContent, /Correct entry|Reopen/);
  await click('Source · P0007');
  assert.deepEqual(sources, ['P0007']);
  assert.equal(modal.open, false);
});

test('track profile sends a version-zero CAS, pins cards and links to their saved revision', async () => {
  const first = {track: 'busy', objective: 'Speed up tests', version: 1, cards: ['R0001@v3']};
  responses.push({version: 0, track: 'busy', cards: []}, first, first, page([first]),
      {card: {id: 'R0001', version: 3, title: 'Report'}, current_version: 4, backlinks: page([])});
  openResearch({...options, track: '', section: 'profile'});
  assert.equal(calls.length, 0);
  await submit({track: 'busy'});
  await click('Set profile');
  await submit({objective: 'Speed up tests', cards: ' R0001, '});
  assert.equal(calls[1].plugin.action, 'profile.set');
  assert.deepEqual(calls[1].plugin.input.cards, ['R0001']);
  assert.equal(calls[1].plugin.input.expected_version, 0);
  assert.equal(calls[1].plugin.input.track, 'busy');
  await click('History');
  await click('R0001@v3');
  assert.equal(calls.at(-1).plugin.action, 'ref.show');
  assert.equal(calls.at(-1).plugin.input.id, 'R0001@v3');
  assert.match(modal.textContent, /Updated · View v4/);
});

test('switching research sections carries the chosen track, closing drops a delayed response', async () => {
  let releaseRead;
  responses.push({release, research: inherited}, {release, research: override}, page([]),
      new Promise((resolve) => { releaseRead = resolve; }), page([]));
  openResearch({...options, section: 'baseline'});
  await flush();
  await submit({track: 'busy'});
  await click('Ledger');
  assert.equal(calls.at(-1).plugin.input.track, 'busy');
  await click('Track profile');
  closeModal();
  openResearch({...options, section: 'ref'});
  await flush();
  releaseRead({track: 'busy', version: 1, objective: 'stale profile'});
  await flush();
  assert.match(modal.textContent, /New card/);
  assert.doesNotMatch(modal.textContent, /stale profile/);
});

test('an availability report contains no file contents and targets only the displayed card revision', async () => {
  const original = {id: 'R0001', version: 1, title: 'Methods', external: 'notes.md', availability: 'unknown'};
  const updated = {...original, version: 2, availability: 'unavailable', checked_at: '2026-01-01T12:00:00Z'};
  responses.push({card: original, current_version: 1, backlinks: page([])}, updated,
      {card: updated, current_version: 2, backlinks: page([])},
      {card: original, current_version: 2, backlinks: page([])});
  openResearch({...options, card: 'R0001'});
  await flush();
  await click('Report file availability');
  assert.match(modal.textContent, /notes\.md/);
  assert.equal(modal.querySelector('input[type="file"]'), null);
  assert.equal(control('availability').required, true);
  assert.equal(control('availability').value, '');
  await submit({availability: 'unavailable'});
  assert.deepEqual(calls[1].plugin, {
    name: 'research', action: 'ref.check', version: 1,
    input: {id: 'R0001', expected_version: 1, external: 'notes.md', availability: 'unavailable'},
  });
  assert.match(modal.textContent, /Last known availability.*unavailable.*2026-01-01/);
  openResearch({...options, card: 'R0001@v1'});
  await flush();
  assert.doesNotMatch(modal.textContent, /Report file availability/);
});

test('a cleared or superseded Markdown import cannot lock Save or overwrite the new text', async () => {
  responses.push(page([]));
  openResearch(options);
  await flush();
  await click('New card');
  const upload = modal.querySelector('input[type="file"]');
  const save = button('Save card');
  const choose = (...files) => {
    upload.files = files;
    upload.dispatchEvent({type: 'change'});
  };
  let finish;
  const pending = new Promise((resolve) => { finish = resolve; });
  choose({name: 'earlier.md', size: 4, arrayBuffer: () => pending});
  assert.equal(save.disabled, true);
  choose();
  assert.equal(save.disabled, false);
  choose({name: 'current.md', size: 4, arrayBuffer: async () => new TextEncoder().encode('next')});
  await flush();
  finish(new TextEncoder().encode('past'));
  await flush();
  assert.equal(control('body').value, 'next');
  assert.equal(control('title').value, 'current.md');
  assert.equal(save.disabled, false);
});

test('replacing Markdown updates generated source names but retains a user-edited title', async () => {
  responses.push(page([]));
  openResearch(options);
  await flush();
  await click('New card');
  const upload = modal.querySelector('input[type="file"]');
  async function choose(name) {
    upload.files = [{name, size: 8, arrayBuffer: async () => new TextEncoder().encode(name)}];
    upload.dispatchEvent({type: 'change'});
    await flush();
  }
  await choose('first.md');
  assert.equal(control('title').value, 'first.md');
  assert.equal(control('sources').value, 'first.md');
  control('title').value = 'Edited title';
  control('title').dispatchEvent({type: 'input'});
  await choose('second.md');
  assert.equal(control('title').value, 'Edited title');
  assert.equal(control('sources').value, 'second.md');
  assert.equal(control('body').value, 'second.md');
});
