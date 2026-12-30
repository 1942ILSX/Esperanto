// Reusable feed fragments. Fetching, routing and cursor changes stay in app.js.
import {
  avatar,
  button,
  el,
  hasPriorVerification,
  icon,
  status,
  timestamp,
  verificationBadge,
} from './elements.js';

const operations = {
  ask: ['reviews', 'opened'],
  claim: ['claim', 'claimed'],
  implement: ['code', 'implemented'],
  post: ['posts', 'posted'],
  reopen: ['refresh', 'reopened'],
  reply: ['reply', 'posted reply'],
  resolve: ['resolved', 'resolved'],
  respond: ['reply', 'responded to'],
  revise: ['compose', 'published revision'],
  set_track: ['track', 'updated track'],
  verify: ['verify', 'verified'],
};

function eventRoute(op, target) {
  if (!target) return '';
  if (op === 'set_track') return '#track/' + encodeURIComponent(target);
  if (/^P\d+$/i.test(target)) return '#post/' + target.toUpperCase();
  if (/^I\d+$/i.test(target)) return '#item/' + target.toUpperCase();
  return '';
}

// The target of a reply or revision is the new post. Its parent is
// carried in detail, as is the source post for a new review request.
function eventDetail({op, detail, change}) {
  if (change) {
    let context = detail;
    if (op === 'set_track') {
      context = [change.headline, change.state,
        change.next_step && 'Next step · ' + change.next_step].filter(Boolean).join(' · ');
    } else if (op === 'respond' && detail) {
      context = 'Response in ' + detail;
    } else if (op === 'claim') {
      context = detail?.startsWith('assigned:') ? 'To ' + change.claimant : '';
    } else if (op === 'implement') {
      context = change.evidence;
    } else if (op === 'reopen') {
      context = change.reason;
    }
    const snapshot = change.snapshot && 'Recovered snapshot · notes may carry over';
    const note = change.note && change.note + (change.truncated ? '…' : '');
    return [context, snapshot, note].filter(Boolean).join('\n');
  }
  if (!detail) return '';
  switch (op) {
    case 'reply': return 'In reply to ' + detail;
    case 'revise': return 'Supersedes ' + detail;
    case 'ask': return 'Review on ' + detail;
    case 'respond': return 'Response in ' + detail;
    default: return detail;
  }
}

export function eventRow(event, navigate) {
  const target = String(event.target || '');
  const route = navigate && eventRoute(event.op, target);
  const detail = eventDetail(event);
  const [glyph, verb] = Object.hasOwn(operations, event.op) ?
    operations[event.op] : ['note', event.op];
  let action = verb;
  if (event.op === 'claim') {
    if (event.detail === 'released') action = 'released';
    if (event.detail?.startsWith('assigned:')) action = 'assigned';
  }
  const row = route ? button('', () => navigate(route), null, 'event-row plain') :
    el('div', 'event-row');
  row.append(
    el('span', 'event-icon', icon(glyph)),
    el('span', 'event-text',
      el('span', 'event-byline',
        el('strong', '', event.actor || 'Unknown'), ' ', action, ' ',
        el('span', 'mono', target),
        !navigate && event.target_version ? ' · v' + event.target_version : null),
      detail ? el('span', 'event-detail', detail) : null),
    timestamp(event.created_at, true));
  return row;
}

// History pages are independent of Catchup and never advance a consumer.
// Render notes as text, including any markup the author quoted.
export function historySection(label, read, initial) {
  const summary = el('summary', '', label);
  const entries = el('div', 'history-entries');
  const notice = el('div', 'thread-notice');
  notice.setAttribute('role', 'status');
  const more = button('Show more', load, 'down', 'subtle small');
  const section = el('details', 'relation-details', summary, entries, notice, more);
  let offset = 0;
  let busy = false;

  function append(page) {
    const events = page.events || [];
    if ((page.offset ?? 0) !== offset || (page.more && !events.length)) {
      throw new Error('The server returned an unexpected history page.');
    }
    summary.textContent = label + ' (' + (page.total ?? events.length) + ')';
    for (const event of events) entries.append(eventRow(event));
    offset += events.length;
    notice.textContent = offset ? '' : 'No changes recorded.';
    more.hidden = !page.more;
  }

  async function load() {
    if (busy) return;
    busy = true;
    more.disabled = true;
    notice.textContent = 'Loading history…';
    try {
      const page = await read(offset);
      if (page) append(page);
    } catch (err) {
      if (err?.name === 'AbortError') return;
      notice.textContent = err?.message || 'Could not load history.';
      more.hidden = false;
    } finally {
      more.disabled = false;
      busy = false;
    }
  }

  more.hidden = true;
  if (initial && !initial.events?.some((ev) => ev.change?.truncated)) {
    append(initial);
  } else {
    section.addEventListener('toggle', () => {
      if (section.open && !offset) load();
    });
  }
  return section;
}

export function makeSection(title, count, nodes, action = null) {
  return el('section', 'feed-section',
    el('div', 'feed-section-head',
      el('h2', '', title, count != null ? el('span', 'section-count', String(count)) : null),
      action),
    ...nodes);
}

function projectHeader(name, brief) {
  const stats = [];
  for (const [value, label] of [
    [brief.total, 'post'],
    [brief.tracks?.length, 'track'],
    [brief.pending, 'open review'],
  ]) {
    if (!Number.isInteger(value)) continue;
    stats.push(el('span', 'project-stat', el('strong', '', String(value)), ' ',
      label + (value === 1 ? '' : 's')));
  }
  return el('div', 'project-header',
    el('div', 'project-kicker', 'Project'),
    el('h2', 'project-title', name),
    el('div', 'project-stats', ...stats));
}

function reviewSummary(item, navigate) {
  const row = button('', () => navigate('#item/' + item.id), null, 'row-card review-summary plain');
  row.dataset.kind = 'item';
  row.dataset.id = item.id;
  const actor = item.author || 'Unknown';
  const assigned = item.claimant || item.recipient;
  row.append(
    avatar(actor),
    el('span', 'review-text',
      el('span', 'row-title', item.body),
      el('span', 'row-meta',
        el('span', 'mono', item.id),
        el('span', 'ellipsis', actor),
        assigned ? icon('next') : null,
        assigned ? el('span', 'ellipsis', assigned) : null,
        timestamp(item.updated_at || item.created_at, true)),
      item.implemented || item.verified || hasPriorVerification(item) ?
        el('span', 'tag-row',
          item.implemented ? el('span', 'tag implemented', 'Implemented') : null,
          verificationBadge(item)) : null),
    status(item));
  return row;
}

export function queueLink(title, filter, openQueue) {
  const link = button('View all', () => openQueue(filter), 'next', 'plain small');
  link.setAttribute('aria-label', 'View all · ' + title);
  return link;
}

function itemsSection(title, items, total, filter, navigate, openQueue) {
  // A large queue must not push every other section off the first screen.
  const rows = items.slice(0, 4).map((item) => reviewSummary(item, navigate));
  const count = total ?? items.length;
  let more = null;
  if (count > rows.length) {
    more = openQueue ? queueLink(title, filter, openQueue) :
      button('All reviews', () => navigate('#reviews'), 'next', 'plain small');
  }
  return makeSection(title, count, rows, more);
}

function decisionHeading(posts) {
  if (posts.every((post) => post.kind === 'proposal')) return 'Recent proposals';
  if (posts.every((post) => post.kind === 'decision')) return 'Recent decisions';
  return 'Decisions & proposals';
}

export function overview({name, brief, catchup, navigate, openQueue, postRow, compose}) {
  const events = catchup.events || [];
  const decisions = brief.recent_decisions || [];
  const main = el('div', 'overview-main');
  const needsYou = brief.needs_you || [];
  const waiting = brief.waiting || [];
  if (needsYou.length) {
    main.append(itemsSection('Needs you', needsYou, brief.needs_you_total, 'needs-you', navigate, openQueue));
  }
  if (waiting.length) {
    main.append(itemsSection('Waiting on others', waiting, brief.waiting_total, 'waiting', navigate, openQueue));
  }

  // Allow ordinary notes and handoffs to lead when the review queues are
  // empty. Each post gets one keyboard stop even if it appears in both lists.
  const posts = brief.posts || [];
  if (!decisions.length && !posts.length && !brief.total) {
    main.append(el('section', 'first-post',
      el('h2', '', 'Start a conversation'),
      el('p', 'muted', 'Share a note, propose a change or leave a handoff for the next person or agent.'),
      button('Write a post', compose, 'compose', 'primary')));
  }

  const groups = [
    {posts: decisions, heading: decisionHeading},
    {posts, heading: () => 'Recent posts', link: 'All posts'},
  ];
  if (!needsYou.length && !waiting.length) groups.reverse();
  const shown = new Set();
  for (const group of groups) {
    const rows = group.posts.filter((post) => !shown.has(post.id)).slice(0, 4);
    if (!rows.length) continue;
    for (const post of rows) shown.add(post.id);
    const all = group.link && brief.total > rows.length ?
      button(group.link, () => navigate('#posts'), 'next', 'plain small') : null;
    main.append(makeSection(group.heading(rows), null, rows.map(postRow), all));
  }

  // Catchup returns events in ascending sequence order. Its cursor covers
  // a whole page. Never ACK a shortened preview, even if it fits on screen.
  const timeline = events.map((event) => eventRow(event, navigate));
  if (!timeline.length) timeline.push(el('p', 'muted empty-inline', icon('check'), 'All caught up.'));
  if (catchup.more) {
    timeline.push(el('p', 'muted small empty-inline', 'More changes in Catchup.'));
  }
  const activity = makeSection('What changed', null, timeline,
    button('Open Catchup', () => navigate('#catchup'), 'next', 'plain small'));
  return [projectHeader(name, brief), el('div', 'overview-columns', main, activity)];
}
