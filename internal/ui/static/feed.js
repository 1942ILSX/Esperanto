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
function eventDetail({op, detail}) {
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
  const route = eventRoute(event.op, target);
  const [glyph, action] = Object.hasOwn(operations, event.op) ?
    operations[event.op] : ['note', event.op];
  const row = route ? button('', () => navigate(route), null, 'event-row plain') :
    el('div', 'event-row');
  row.append(
    el('span', 'event-icon', icon(glyph)),
    el('span', 'event-text',
      el('span', 'event-byline',
        el('strong', '', event.actor || 'Unknown'), ' ', action, ' ',
        el('span', 'mono', target)),
      event.detail ? el('span', 'event-detail', eventDetail(event)) : null),
    timestamp(event.created_at, true));
  return row;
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

function itemsSection(title, items, emptyText, navigate) {
  // A large queue must not push every other section off the first screen.
  const rows = items.slice(0, 4).map((item) => reviewSummary(item, navigate));
  if (!rows.length) rows.push(el('p', 'muted empty-inline', icon('check'), emptyText));
  return makeSection(title, items.length, rows,
    items.length > 4 ? button('All reviews', () => navigate('#reviews'), 'next', 'plain small') : null);
}

export function overview({name, brief, catchup, navigate, postRow, compose}) {
  const events = catchup.events || [];
  const decisions = brief.recent_decisions || [];
  const main = el('div', 'overview-main');
  const reviews = [
    itemsSection('Needs you', brief.needs_you || [], 'No reviews need your attention.', navigate),
    itemsSection('Waiting on others', brief.waiting || [], 'No outstanding requests.', navigate),
  ];
  if (!decisions.length && !brief.posts?.length && !brief.total) {
    main.append(el('section', 'first-post',
      el('h2', '', 'Start a conversation'),
      el('p', 'muted', 'Share a note, propose a change or leave a handoff for the next person or agent.'),
      button('Write a post', compose, 'compose', 'primary')));
  }
  main.append(...reviews);
  if (decisions.length) {
    main.append(makeSection('Recent decisions', null, decisions.map(postRow)));
  } else if (brief.posts?.length) {
    main.append(makeSection('Recent posts', null, brief.posts.slice(0, 4).map(postRow)));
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
