import assert from 'node:assert/strict';
import {after, before, test} from 'node:test';

import {installDomGlobals} from './dom_stub.mjs';
import {eventRow, historySection, overview} from '../static/feed.js';
import {renderReviewFilters, reviewQuery} from '../static/reviews.js';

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

test('history keeps notes as text and labels inherited snapshots', async () => {
  const offsets = [];
  const section = historySection('Review history', async (offset) => {
    offsets.push(offset);
    return {offset, total: 2, events: [
      {op: 'verify', target: 'I001', actor: 'B', detail: 'run-2', change: {note: 'Passed'}},
    ]};
  }, {total: 2, more: true, events: [
    {op: 'respond', target: 'I001', actor: 'A', target_version: 2,
      change: {note: '<script>\nOriginal', snapshot: true}},
  ]});
  assert.match(section.textContent, /A responded to I001 · v2/);
  assert.match(section.textContent, /Recovered snapshot.*\n<script>\nOriginal/);
  assert.equal(section.querySelector('script'), null);
  const more = section.querySelector('button');
  more.click();
  await Promise.resolve();
  assert.deepEqual(offsets, [1]);
  assert.match(section.textContent, /run-2\nPassed/);
  assert.equal(more.hidden, true);
  assert.equal(section.querySelectorAll('.event-row').length, 2);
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

test('ordinary posts lead when there are no reviews and highlights do not repeat them', () => {
  const proposal = {id: 'P0001', kind: 'proposal'};
  const posts = [{id: 'P0002', kind: 'note'}, proposal];
  const render = (needs) => overview({
    name: 'Atlas',
    brief: {posts, recent_decisions: [proposal], total: posts.length, needs_you: needs},
    catchup: {},
    navigate: () => {},
    postRow: (post) => document.createTextNode(post.id),
  })[1].textContent;
  const quiet = render([]);
  assert.match(quiet, /Recent postsP0002P0001/);
  assert.doesNotMatch(quiet, /Needs you|Waiting on others|Recent decisions/);
  assert.equal(quiet.match(/P0001/g).length, 1);
  const busy = render([{id: 'I001', body: 'Review this', status: 'OPEN'}]);
  assert.match(busy, /Needs you.*Recent proposalsP0001.*Recent posts.*P0002/);
  assert.doesNotMatch(busy, /Waiting on others|Recent decisions/);
  assert.equal(busy.match(/P0001/g).length, 1);
});

test('queue totals are independent of the four-item preview and open the right list', () => {
  const views = [];
  const [, columns] = overview({
    name: 'Atlas',
    brief: {
      total: 1,
      needs_you: [{id: 'I201', status: 'OPEN', body: 'Read'}],
      needs_you_total: 57,
      waiting: [{id: 'I204', status: 'CLAIMED', body: 'Check'}],
      waiting_total: 6,
    },
    catchup: {},
    openQueue: (view) => views.push(view),
  });
  const links = columns.querySelectorAll('button').filter((btn) => btn.textContent.includes('View all'));
  assert.match(columns.textContent, /Needs you57/);
  assert.match(columns.textContent, /Waiting on others6/);
  for (const link of links) link.click();
  assert.deepEqual(views, ['needs-you', 'waiting']);
});

test('queue filters are capability gated and distinguish assignment from status', () => {
  const host = document.createElement('div');
  const changes = [];
  const pick = (value) => changes.push(value);
  renderReviewFilters(host, 'open', false, pick);
  assert.doesNotMatch(host.textContent, /Needs you|Waiting/);
  renderReviewFilters(host, 'waiting', true, pick);
  const chips = Array.from(host.querySelectorAll('button'));
  assert.deepEqual(chips.map((btn) => btn.getAttribute('aria-pressed')), ['false', 'false', 'true']);
  chips[1].click();
  assert.deepEqual(changes, ['needs-you']);
  assert.deepEqual(reviewQuery('needs-you', 'Mira'), {op: 'list_items', actor: 'Mira', filter: 'needs-you'});
  assert.deepEqual(reviewQuery('OPEN', 'Mira'), {op: 'list_items', status: 'OPEN'});
  assert.deepEqual(reviewQuery('open', 'Mira'), {op: 'list_items', filter: 'open'});
});
