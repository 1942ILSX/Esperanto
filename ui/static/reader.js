// Post and review item detail renderers for the Esperanto reading pane.
// Keeps Responded, Implemented, Verified, Unverified, Disposition, and Resolved
// visually distinct everywhere.

import {
  avatar,
  button,
  copyText,
  el,
  hasPriorVerification,
  icon,
  markdown,
  sentenceCase,
  status,
  timestamp,
  verificationBadge,
} from './elements.js';

const REF_ID_RE = /^[PI]\d+$/i;
const selectionAborts = new WeakMap();

function makeRefButton(id, navigate, label = '') {
  const trimmed = String(id || '').trim();
  if (!trimmed) return null;
  const normalized = trimmed.toUpperCase();
  if (!REF_ID_RE.test(normalized)) {
    return el('code', 'ref-literal', label || trimmed);
  }
  const btn = el('button', 'ref-chip plain', label || normalized);
  btn.type = 'button';
  btn.addEventListener('click', () =>
    navigate(normalized.startsWith('I') ? `#item/${normalized}` : `#post/${normalized}`));
  return btn;
}

function makeEvidenceNode(ref, navigate) {
  const trimmed = String(ref || '').trim();
  if (!trimmed) return null;
  if (REF_ID_RE.test(trimmed)) {
    return makeRefButton(trimmed, navigate);
  }
  return el('code', 'ref-literal', trimmed);
}

function buildItemBadges(item) {
  const row = el('div', 'tag-row', status(item));
  if (item.implemented) {
    row.append(el('span', 'tag implemented', icon('code'), 'Implemented'));
  }
  row.append(verificationBadge(item));
  if (item.disposition) {
    row.append(el('span', 'tag disposition', item.disposition));
  }
  return row;
}

function buildItemActions(item, actions, compact = false) {
  const bar = el('div', compact ? 'item-actions compact' : 'item-actions');
  const cls = compact ? 'plain small' : 'subtle small';
  if (item.status !== 'RESOLVED') {
    bar.append(
      button('Claim', () => actions.onClaim(item), 'claim', cls),
      button('Respond', () => actions.onRespond(item), 'reply', cls),
    );
  }
  bar.append(
    button('Implemented', () => actions.onImplement(item), 'code', cls),
    button('Verify', () => actions.onVerify(item), 'verify', cls),
  );
  if (item.status !== 'RESOLVED') {
    bar.append(button('Resolve', () => actions.onResolve(item), 'resolved', cls));
  } else {
    bar.append(button('Reopen', () => actions.onReopen(item), 'refresh', cls));
  }
  return bar;
}

function wireRefLinks(root, navigate) {
  for (const link of root.querySelectorAll('.ref-link, a[href^="#post/"], a[href^="#item/"], a[href^="#track/"]')) {
    const href = link.getAttribute('href') || '';
    if (!href.startsWith('#')) continue;
    link.addEventListener('click', (e) => {
      e.preventDefault();
      navigate(href);
    });
  }
}

// Best-effort rendered-DOM UTF-16 offset (may include rendered chrome such as
// .code-label or KaTeX nodes), paired alongside the exact quote.
function computeSelectionOffsets(proseEl, range) {
  if (!proseEl || !range || !proseEl.contains(range.commonAncestorContainer)) return null;
  let start;
  let selected;
  try {
    const preRange = range.cloneRange();
    preRange.selectNodeContents(proseEl);
    preRange.setEnd(range.startContainer, range.startOffset);
    start = preRange.toString().length;
    selected = range.toString();
  } catch {
    return null;
  }
  const trimmed = selected.trim();
  if (!trimmed) return null;
  const leading = selected.length - selected.trimStart().length;
  const trimStart = start + leading;
  const trimEnd = trimStart + trimmed.length;
  return {quote: trimmed, start: trimStart, end: trimEnd};
}

function cleanupSelectionListener(container) {
  const prev = selectionAborts.get(container);
  if (prev) {
    prev.abort();
    selectionAborts.delete(container);
  }
}

/**
 * Aborts document-level listeners attached to a reader pane container.
 * Call before clearing or hiding #reading so selectionchange handlers do not leak.
 * @param {?HTMLElement} container
 */
export function cleanupReader(container) {
  if (!container) return;
  cleanupSelectionListener(container);
}

function attachSelectionToAsk(container, proseEl, selectionBar, post, onAsk) {
  cleanupSelectionListener(container);
  const controller = new AbortController();
  selectionAborts.set(container, controller);

  let currentSelection = null;

  const askBtn = button('Request review on selection', () => {
    if (!currentSelection || !currentSelection.quote) return;
    onAsk(post, {
      quote: currentSelection.quote,
      anchor: `offset:${currentSelection.start}:${currentSelection.end}`,
    });
    const sel = window.getSelection();
    if (sel) sel.removeAllRanges();
    selectionBar.hidden = true;
    currentSelection = null;
  }, 'quote', 'primary small');
  askBtn.addEventListener('mousedown', (e) => e.preventDefault());

  const excerpt = el('span', 'selection-excerpt ellipsis muted');
  selectionBar.replaceChildren(excerpt, askBtn);
  selectionBar.hidden = true;

  const updateSelection = () => {
    const sel = window.getSelection();
    if (!sel || sel.isCollapsed || sel.rangeCount === 0) {
      currentSelection = null;
      selectionBar.hidden = true;
      return;
    }
    const range = sel.getRangeAt(0);
    const info = computeSelectionOffsets(proseEl, range);
    if (!info || !info.quote) {
      currentSelection = null;
      selectionBar.hidden = true;
      return;
    }
    currentSelection = info;
    const chars = Array.from(info.quote);
    const snippet = chars.length > 72 ? chars.slice(0, 72).join('') + '…' : info.quote;
    excerpt.textContent = `“${snippet}”`;
    selectionBar.hidden = false;
  };

  proseEl.addEventListener('mouseup', updateSelection, {signal: controller.signal});
  proseEl.addEventListener('keyup', updateSelection, {signal: controller.signal});
  document.addEventListener('selectionchange', updateSelection, {signal: controller.signal});
}

function renderItemCard(item, actions) {
  const {navigate} = actions;
  const card = el('article', 'item-card');
  const idLink = makeRefButton(item.id, navigate);
  const head = el('div', 'item-head',
    el('div', 'item-id-group',
      idLink,
      el('span', 'tag kind', sentenceCase(item.kind || 'review')),
      el('span', 'muted small', `v${item.version}`)),
    buildItemBadges(item));
  card.append(head);
  appendItemContent(card, item, actions, true);
  return card;
}

// The standalone reader already owns the heading, status and author. Keep
// the quoted passage, evidence and available actions identical in both views.
function appendItemContent(card, item, actions, compact) {
  const {navigate} = actions;
  const metaParts = [];
  if (compact && item.author) metaParts.push(`From ${item.author}`);
  if (item.recipient) metaParts.push(`To ${item.recipient}`);
  if (item.claimant) metaParts.push(`Claimed by ${item.claimant}`);
  if (metaParts.length) {
    card.append(el('p', 'item-meta muted', metaParts.join(' · ')));
  }

  if (item.quote) {
    card.append(el('blockquote', 'item-quote',
      item.quote,
      item.anchor ? el('footer', 'muted small', `Anchor: ${item.anchor}`) : null));
  }

  card.append(el('p', 'item-body', item.body));

  const details = el('dl', 'item-facts');
  const addFact = (label, ...values) => {
    const valid = values.filter((v) => v != null && v !== false && v !== '');
    if (!valid.length) return;
    details.append(el('dt', '', label), el('dd', '', ...valid));
  };

  const responseIDs = Array.isArray(item.response_ids) && item.response_ids.length ?
    item.response_ids : (item.response_id ? [item.response_id] : []);
  if (responseIDs.length) {
    const responseNodes = responseIDs.map((id) => makeRefButton(id, navigate)).filter(Boolean);
    if (responseNodes.length) {
      addFact('Responses', ...responseNodes.flatMap((node, idx) =>
        idx === 0 ? [node] : [' ', node]));
    }
  }

  const joinParts = (parts) => {
    const valid = parts.filter((v) => v != null && v !== false && v !== '');
    const out = [];
    for (let i = 0; i < valid.length; i++) {
      if (i > 0) out.push(' · ');
      out.push(valid[i]);
    }
    return out;
  };

  if (item.implemented) {
    const parts = [
      item.implemented_by ? `by ${item.implemented_by}` : '',
      item.implemented_at ? timestamp(item.implemented_at, true) : null,
      item.implemented_evidence ? makeEvidenceNode(item.implemented_evidence, navigate) : null,
    ];
    addFact('Implemented', ...joinParts(parts));
  }

  const evidenceIDs = Array.isArray(item.evidence_ids) && item.evidence_ids.length ?
    item.evidence_ids : (item.evidence_id ? [item.evidence_id] : []);
  if (item.verified || hasPriorVerification(item)) {
    const parts = [
      item.verified_by ? `by ${item.verified_by}` : '',
      item.verified_at ? timestamp(item.verified_at, true) : null,
      ...evidenceIDs.map((ev) => makeEvidenceNode(ev, navigate)),
    ];
    const joined = joinParts(parts);
    if (item.verified_note) {
      joined.push(joined.length ? ` — ${item.verified_note}` : item.verified_note);
    }
    addFact(item.verified ? 'Verification' : 'Previous verification', ...joined);
  }

  if (item.disposition || item.resolved_by) {
    const summary = [
      item.disposition || '',
      item.resolved_by ? `by ${item.resolved_by}` : '',
    ].filter(Boolean).join(' ');
    const parts = [
      summary,
      item.resolved_at ? timestamp(item.resolved_at, true) : null,
    ];
    addFact('Resolution', ...joinParts(parts));
  }

  if (item.note) {
    addFact('Note', item.note);
  }

  if (details.childNodes.length) {
    card.append(details);
  }

  card.append(buildItemActions(item, actions, compact));
}

/**
 * Renders a full post view inside the reading pane.
 * @param {{
 *   container: HTMLElement,
 *   tools: HTMLElement,
 *   titleEl: HTMLElement,
 *   data: object,
 *   state: object,
 *   actions: object,
 * }} args
 */
export function renderPostDetail({container, tools, titleEl, data, state, actions}) {
  cleanupSelectionListener(container);
  container.replaceChildren();
  tools.replaceChildren();

  const post = data.post;
  if (!post) {
    titleEl.textContent = 'Post';
    container.append(el('div', 'empty-state', el('p', 'muted', 'Post not found.')));
    return;
  }

  titleEl.textContent = `${post.id} · ${post.title}`;

  const copyLinkBtn = button('Copy link', () => {
    const url = `${location.origin}${location.pathname}#post/${post.id}`;
    copyText(url, copyLinkBtn);
  }, 'link', 'plain small');

  copyLinkBtn.title = 'Copy link';
  copyLinkBtn.setAttribute('aria-label', 'Copy link');
  tools.append(
    button('Reply', () => actions.onReply(post), 'reply', 'subtle small'),
    button('Request review', () => actions.onAsk(post), 'quote', 'subtle small'),
    button('Revise', () => actions.onRevise(post), 'compose', 'subtle small'),
    copyLinkBtn,
  );

  const article = el('article', 'post-detail');

  // Header metadata
  const trackBtn = el('button', 'tag track plain', icon('track'), post.track || 'inbox');
  trackBtn.type = 'button';
  trackBtn.addEventListener('click', () => actions.navigate(`#track/${encodeURIComponent(post.track || 'inbox')}`));

  const badges = el('div', 'tag-row',
    el('span', 'post-id mono', post.id),
    el('span', 'tag kind', sentenceCase(post.kind || 'note')),
    trackBtn,
    el('span', 'tag version', `v${post.version}`),
  );
  if (post.superseded_by) {
    badges.append(el('span', 'tag superseded', 'Superseded'));
  }

  const authorRow = el('div', 'author-row',
    avatar(post.author || '?'),
    el('strong', '', post.author || 'unknown'),
    timestamp(post.created_at),
  );

  const head = el('header', 'post-head',
    badges,
    el('h1', 'post-title', post.title),
    post.summary ? el('p', 'post-summary muted', post.summary) : null,
    authorRow,
  );

  if (Array.isArray(post.refs) && post.refs.length) {
    const refs = el('div', 'refs-row', el('span', 'muted small', 'Refs:'));
    for (const ref of post.refs) {
      refs.append(el('code', 'ref-chip', ref));
    }
    head.append(refs);
  }
  article.append(head);

  // Superseded & Supersedes banners
  if (post.superseded_by) {
    const targetID = post.current_id || post.superseded_by;
    const callout = el('div', 'callout superseded',
      icon('down'),
      el('span', '', `This post was superseded by ${post.superseded_by}. `),
      makeRefButton(targetID, actions.navigate, `View current (${targetID})`));
    article.append(callout);
  }
  if (post.supersedes) {
    const supLine = el('p', 'supersedes-line muted',
      'Supersedes ',
      makeRefButton(post.supersedes, actions.navigate));
    article.append(supLine);
  }

  // Incoming challenges callout
  const relations = Array.isArray(data.relations) ? data.relations : [];
  const incomingChallenges = relations.filter((r) => r.kind === 'challenges' && r.to_id === post.id);
  if (incomingChallenges.length) {
    const challengeList = el('span', 'inline-refs');
    incomingChallenges.forEach((rel, idx) => {
      if (idx > 0) challengeList.append(' ');
      challengeList.append(makeRefButton(rel.from_id, actions.navigate));
    });
    const callout = el('div', 'callout challenge',
      icon('challenge'),
      el('div', '',
        el('strong', '', 'Incoming challenge: '),
        challengeList,
        el('div', 'muted small', 'Challenges do not invalidate this post automatically; only a superseding revision changes the default version.')));
    article.append(callout);
  }

  // Selection-to-ask bar + Markdown body
  const selectionBar = el('div', 'selection-bar');
  selectionBar.hidden = true;
  const proseEl = markdown(post.body || '');
  wireRefLinks(proseEl, actions.navigate);
  attachSelectionToAsk(container, proseEl, selectionBar, post, actions.onAsk);

  article.append(proseEl, selectionBar);

  // Review items section
  const items = Array.isArray(data.items) ? data.items : [];
  const itemsSection = el('section', 'detail-section');
  const itemsHead = el('div', 'section-head',
    el('h2', '', `Review items (${items.length})`),
    button('Request review', () => actions.onAsk(post), 'add', 'plain small'));
  itemsSection.append(itemsHead);
  if (items.length === 0) {
    itemsSection.append(el('p', 'muted', 'No review requests attached to this post. Select text above or click “Request review”.'));
  } else {
    for (const item of items) {
      itemsSection.append(renderItemCard(item, actions));
    }
  }
  article.append(itemsSection);

  // Relations & Backlinks section
  const backlinks = Array.isArray(data.backlinks) ? data.backlinks : [];
  if (relations.length > 0 || backlinks.length > 0) {
    const relSection = el('section', 'detail-section');
    relSection.append(el('h2', '', 'Relations & backlinks'));
    if (relations.length > 0) {
      const list = el('ul', 'relation-list');
      for (const rel of relations) {
        const direction = rel.from_id === post.id ? 'outgoing' : 'incoming';
        const kindClass = rel.kind === 'challenges' ? 'tag challenge' :
          rel.kind === 'supports' ? 'tag verified' : 'tag kind';
        list.append(el('li', 'relation-row',
          makeRefButton(rel.from_id, actions.navigate),
          el('span', kindClass, rel.kind),
          el('span', 'muted', '→'),
          makeRefButton(rel.to_id, actions.navigate),
          el('span', 'muted small', direction)));
      }
      relSection.append(list);
    }
    if (backlinks.length > 0) {
      const blList = el('div', 'backlink-list');
      for (const bp of backlinks) {
        const row = el('div', 'backlink-row',
          makeRefButton(bp.id, actions.navigate),
          el('span', 'ellipsis', bp.title),
          bp.superseded_by ? el('span', 'tag superseded', 'Superseded') : null);
        blList.append(row);
      }
      relSection.append(el('h3', 'subhead muted', 'Backlinks'), blList);
    }
    article.append(relSection);
  }

  // Thread replies section
  const threadPosts = (Array.isArray(data.threadPosts) ? data.threadPosts : [])
    .filter((p) => p.id !== post.id);
  const threadSection = el('section', 'detail-section');
  const historyBtn = button(
    data.historyLoaded ? 'Showing full history' : 'Show full history',
    () => actions.onToggleHistory(post),
    'catchup',
    data.historyLoaded ? 'subtle small active' : 'plain small',
  );
  const threadHead = el('div', 'section-head',
    el('h2', '', `Thread (${threadPosts.length})`),
    el('div', 'section-actions',
      historyBtn,
      button('Reply', () => actions.onReply(post), 'reply', 'subtle small')));
  threadSection.append(threadHead);

  if (data.threadMore || data.threadOmitted) {
    threadSection.append(el('p', 'field-hint muted',
      `Showing ${threadPosts.length} nearby posts (${data.threadOmitted || 'more'} omitted).`));
  }

  if (threadPosts.length === 0) {
    threadSection.append(el('p', 'muted', 'No linked replies or neighboring posts yet.'));
  } else {
    const list = el('div', 'thread-list');
    for (const tp of threadPosts) {
      const tpBtn = el('button', 'thread-card plain');
      tpBtn.type = 'button';
      tpBtn.addEventListener('click', () => actions.navigate(`#post/${tp.id}`));
      const tpMeta = el('div', 'thread-meta',
        el('span', 'mono small', tp.id),
        el('span', 'tag kind', sentenceCase(tp.kind || 'note')),
        tp.relation ? el('span', 'tag ' + (tp.relation === 'challenges' ? 'challenge' : 'subtle'), tp.relation) : null,
        tp.superseded_by ? el('span', 'tag superseded', 'Superseded') : null,
        el('span', 'muted small', tp.author || ''),
        timestamp(tp.created_at, true));
      tpBtn.append(tpMeta, el('div', 'thread-title', tp.title));
      if (tp.summary) {
        tpBtn.append(el('div', 'thread-summary muted ellipsis', tp.summary));
      }
      list.append(tpBtn);
    }
    threadSection.append(list);
  }
  article.append(threadSection);

  container.append(article);
}

/**
 * Renders a standalone review item view (#item/I001) inside the reading pane.
 * @param {{
 *   container: HTMLElement,
 *   tools: HTMLElement,
 *   titleEl: HTMLElement,
 *   data: object,
 *   state: object,
 *   actions: object,
 * }} args
 */
export function renderItemDetail({container, tools, titleEl, data, state, actions}) {
  cleanupSelectionListener(container);
  container.replaceChildren();
  tools.replaceChildren();

  const item = data.item;
  if (!item) {
    titleEl.textContent = 'Review item';
    container.append(el('div', 'empty-state', el('p', 'muted', 'Review item not found.')));
    return;
  }

  titleEl.textContent = `${item.id} · ${sentenceCase(item.kind || 'review')}`;

  const copyLinkBtn = button('Copy link', () => {
    const url = `${location.origin}${location.pathname}#item/${item.id}`;
    copyText(url, copyLinkBtn);
  }, 'link', 'plain small');

  if (item.post_id) {
    tools.append(button(`Open ${item.post_id}`, () => actions.navigate(`#post/${item.post_id}`), 'posts', 'subtle small'));
  }
  tools.append(copyLinkBtn);

  const view = el('article', 'item-detail');
  const trackBtn = el('button', 'tag track plain', icon('track'), item.track || 'inbox');
  trackBtn.type = 'button';
  trackBtn.addEventListener('click', () => actions.navigate(`#track/${encodeURIComponent(item.track || 'inbox')}`));

  view.append(
    el('header', 'post-head',
      el('div', 'tag-row',
        el('span', 'post-id mono', item.id),
        el('span', 'tag kind', sentenceCase(item.kind || 'review')),
        trackBtn,
        el('span', 'tag version', `v${item.version}`)),
      buildItemBadges(item),
      el('div', 'author-row',
        avatar(item.author || '?'),
        el('strong', '', item.author || 'unknown'),
        timestamp(item.created_at),
        item.updated_at && item.updated_at !== item.created_at ?
          el('span', 'muted small', '· updated ', timestamp(item.updated_at, true)) : null)),
  );

  appendItemContent(view, item, actions, false);

  if (data.post) {
    const srcCard = el('div', 'source-post-card',
      el('div', 'muted small', 'Source post: '),
      makeRefButton(data.post.id, actions.navigate),
      el('strong', '', ` ${data.post.title}`),
      data.post.superseded_by ? el('span', 'tag superseded', 'Superseded') : null);
    view.append(srcCard);
  } else if (item.post_id) {
    view.append(el('p', 'muted', 'Source post: ', makeRefButton(item.post_id, actions.navigate)));
  }

  container.append(view);
}
