// A position belongs to one filtered query in one workspace. Track start
// offsets because a host can return fewer rows than requested.
import {button, el} from './elements.js';

const PAGE_SIZE = 40;

/**
 * Read one page without mutating the current position. Only the route that
 * issued the request may install the returned position.
 */
export async function readPage(send, query, position) {
  const thread = query.op === 'thread' && (!query.depth || query.depth === 1);
  const folded = query.op === 'brief' && query.fold_by_track === true;
  if (!thread && !folded && !['list_posts', 'list_items', 'search'].includes(query.op)) {
    throw new TypeError('Pagination requires a list, a search, a folded brief or a depth-one thread.');
  }
  const key = JSON.stringify(query);
  let starts = position?.key === key ? position.starts : [0];
  const pageSize = folded ? 8 : (thread ? 30 : PAGE_SIZE);
  let limit = position?.key === key ? position.limit : pageSize;
  const field = folded ? 'tracks' : (query.op === 'list_items' ? 'items' : 'posts');

  for (;;) {
    const offset = starts.at(-1);
    let result;
    try {
      result = await send({...query, limit, offset});
    } catch (err) {
      // Full Markdown bodies can exceed the HTTP response budget. Only reads
      // use this path. Keep the same start and shrink the requested page.
      if (err?.code !== 'too_large' || limit === 1) throw err;
      limit = Math.max(1, Math.floor(limit / 2));
      continue;
    }
    if (thread && offset !== (result.offset ?? 0)) {
      throw new Error('Server did not return the requested thread page.');
    }
    const records = result[field] || [];
    if (folded && (offset !== (result.offset ?? 0) || records.length !== (result.posts?.length ?? 0) ||
        (result.more && !records.length) ||
        records.some(({name}, i) => result.posts[i].track !== name || result.posts[i].superseded_by))) {
      throw new Error('Server did not return the requested track page.');
    }
    if (!records.length && offset > 0) {
      // Another client may have resolved the last item on this page.
      starts = [0];
      continue;
    }
    const end = offset + records.length;
    // A large page may force a smaller limit than the previous page used.
    // Restore the previous span when going back to avoid skipping its tail.
    const previous = offset ? {
      key,
      starts: starts.slice(0, -1),
      limit: offset - starts.at(-2),
    } : null;
    const current = {key, starts, limit};
    return {
      current, records, result, offset, end,
      previous,
      next: records.length && result.more ? {...current, starts: [...starts, end]} : null,
    };
  }
}

export function pageControls(page, navigate, label = 'Result pages') {
  const {previous, next, offset, end, result} = page;
  if (!previous && !next) return null;

  function arrow(label, glyph, position) {
    const btn = button('', () => navigate(position), glyph, 'icon-button');
    btn.setAttribute('aria-label', label);
    btn.title = label;
    btn.disabled = !position;
    return btn;
  }

  const range = el('span', 'page-range', `${offset + 1}–${end} of ${result.total}`);
  range.setAttribute('role', 'status');
  const group = el('nav', 'pagination',
    arrow('Previous page', 'back', previous), range, arrow('Next page', 'next', next));
  group.setAttribute('aria-label', label);
  return group;
}
