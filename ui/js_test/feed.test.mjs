import assert from 'node:assert/strict';
import {after, before, test} from 'node:test';

import {installDomGlobals} from './dom_stub.mjs';
import {eventRow, overview} from '../static/feed.js';

let env;
before(() => { env = installDomGlobals(); });
after(() => env.restore());

test('activity links target the new object and attribute its source correctly', () => {
  const routes = [];
  const open = (event) => {
    const row = eventRow({actor: 'Mira', ...event}, (route) => routes.push(route));
    row.click();
    return row.textContent;
  };
  assert.match(open({op: 'reply', target: 'P0009', detail: 'P0004'}), /reply P0009.*In reply to P0004/);
  assert.match(open({op: 'revise', target: 'P0010', detail: 'P0009'}), /Supersedes P0009/);
  assert.match(open({op: 'ask', target: 'I001', detail: 'P0010'}), /Review on P0010/);
  open({op: 'set_track', target: 'P0011'});
  assert.deepEqual(routes, ['#post/P0009', '#post/P0010', '#item/I001', '#track/P0011']);
});

test('a new project has a useful first action and no read receipt', () => {
  let created = 0;
  const [header, columns] = overview({
    name: 'Atlas',
    brief: {total: 0, pending: 0},
    catchup: {},
    compose: () => created++,
    navigate: () => {},
  });
  assert.match(header.textContent, /Atlas/);
  assert.match(columns.textContent, /Start a conversation/);
  assert.doesNotMatch(columns.textContent, /Mark changes read/);
  columns.querySelector('.first-post').querySelector('button').click();
  assert.equal(created, 1);
});

test('the overview keeps active verification context visible', () => {
  const routes = [];
  const open = {id: 'I002', author: 'Mira', status: 'RESPONDED', body: 'Fix <script> as text'};
  const [, columns] = overview({
    name: 'Atlas',
    brief: {
      total: 1,
      needs_you: [{...open, implemented: true, verified_by: 'Mira'}],
      waiting: [{...open, id: 'I003', verified: true}],
    },
    catchup: {more: true},
    navigate: (route) => routes.push(route),
  });
  assert.match(columns.textContent, /Implemented.*Needs re-verify/);
  assert.match(columns.textContent, /Verified/);
  assert.equal(columns.querySelector('script'), null);
  columns.querySelector('.review-summary').click();
  assert.deepEqual(routes, ['#item/I002']);
});
