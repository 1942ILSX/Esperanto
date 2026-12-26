import assert from 'node:assert/strict';
import {test} from 'node:test';

import {readPage} from '../static/pages.js';

const posts = {op: 'list_posts', track: 'search'};

test('page starts follow actual host counts, including partial pages', async () => {
  const send = ({offset}) => ({posts: [offset, offset + 1], more: offset < 4, total: 6});
  const first = await readPage(send, posts);
  const second = await readPage(send, posts, first.next);
  const third = await readPage(send, posts, second.next);
  assert.equal(first.previous, null);
  assert.deepEqual(second.records, [2, 3]);
  assert.deepEqual(third.records, [4, 5]);
  assert.equal(third.next, null);
  assert.equal((await readPage(send, posts, third.previous)).offset, 2);
  assert.equal((await readPage(send, {...posts, track: 'new'}, second.current)).offset, 0);
  assert.equal((await readPage(send, posts, {...third.current})).offset, 4);
  assert.deepEqual(second.current.starts, [0, 2]);
});

test('smaller retries never skip the tail of the previous page', async () => {
  const calls = [];
  const search = {op: 'search', query: 'abc'};
  const send = ({offset, limit}) => {
    calls.push([offset, limit]);
    if (offset === 40 && limit > 10) throw {code: 'too_large'};
    return {posts: Array(limit), more: true};
  };
  const first = await readPage(send, search);
  const second = await readPage(send, search, first.next);
  const back = await readPage(send, search, second.previous);
  assert.equal(second.end, 50);
  assert.deepEqual(calls, [[0, 40], [40, 40], [40, 20], [40, 10], [0, 40]]);
  assert.deepEqual(first.current, back.current);
});

test('a concurrent resolution that empties the final page returns to the start', async () => {
  const reviews = {op: 'list_items', filter: 'open'};
  const first = await readPage(() => ({items: ['I001'], more: true}), reviews);
  const page = await readPage(({offset}) => offset ? {} : {items: ['I001']}, reviews, first.next);
  assert.equal(page.previous, null);
  assert.equal(page.next, null);
  assert.deepEqual(page.records, ['I001']);
});

test('never retries writes, unrelated errors or a single oversized record', async () => {
  const calls = [];
  const send = ({limit}) => {
    calls.push(limit);
    throw {code: 'too_large'};
  };
  await assert.rejects(readPage(send, {op: 'post'}), TypeError);
  assert.deepEqual(calls, []);
  await assert.rejects(readPage(send, posts), {code: 'too_large'});
  assert.deepEqual(calls, [40, 20, 10, 5, 2, 1]);
  const denied = () => { throw {code: 'unauthorized'}; };
  await assert.rejects(readPage(denied, posts), {code: 'unauthorized'});
});
