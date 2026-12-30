// Main entry point for the Esperanto vanilla ES-module Web UI.
// Coordinates session auth, heartbeat, hash routing, list views, reading pane,
// mobile navigation drawer, and IME-safe keyboard shortcuts.

import {
  ApiError,
  checkSession,
  execute,
  heartbeat,
  login,
  logout,
  newRequestID,
  quitUI,
  sessionCapabilities,
} from './api.js';
import {clearDraft, listDrafts, onDraftsChange} from './drafts.js';
import {
  addSavedSearch,
  getActor,
  getConsumer,
  getSavedSearches,
  getTheme,
  removeSavedSearch,
  setActor,
  setTheme,
} from './preferences.js';
import {
  announce,
  avatar,
  button,
  byId,
  clearNotice,
  el,
  icon,
  postListing,
  sentenceCase,
  status,
  timestamp,
  verificationBadge,
} from './elements.js';
import {
  closeModal,
  isModalOpen,
  openAskModal,
  openClaimModal,
  openComposeModal,
  openImplementModal,
  openReopenModal,
  openResolveModal,
  openRespondModal,
  openSettingsModal,
  openShortcutsModal,
  openTrackModal,
  openVerifyModal,
} from './modals.js';
import {eventRow, historySection, makeSection, overview, queueLink} from './feed.js';
import {openResearch} from './research.js';
import {pageControls, readPage} from './pages.js';
import {sharedRoute} from './references.js';
import {cleanupReader, renderItemDetail, renderPostDetail} from './reader.js';
import {renderReviewFilters, reviewQuery} from './reviews.js';

const state = {
  session: null,
  plugins: [],
  pluginRequest: 0,
  actor: 'human',
  tracks: [],
  pendingCount: 0,
  latest: 0,
  listLatest: null,
  refreshThrough: 0,
  route: {view: 'overview', arg: ''},
  listView: 'overview',
  listArg: '',
  page: null,
  foldByTrack: false,
  postsIncludeHistory: false,
  reviewsFilter: 'open',
  trackFilter: 'active',
  searchIncludeHistory: false,
  detailHistory: false,
  heartbeatTimer: null,
  activeRowIndex: -1,
  routeToken: 0,
  detailToken: 0,
  sessionEpoch: 0,
  sessionAbort: new AbortController(),
  ackInFlight: false,
  pendingAckKey: '',
  pendingAckRequestID: '',
};

function sessionOpts(extra = {}) {
  const epoch = state.sessionEpoch;
  const signal = state.sessionAbort.signal;
  return {
    ...extra,
    research: enabledPlugin('research'),
    signal,
    isSessionCurrent: () => state.sessionEpoch === epoch,
  };
}

// Keep original post bodies on the detail page. Rows and backlinks use titles
// and summaries only. Older hosts reject unknown request fields.
const COMPACT_READS = new Set(['show', 'thread', 'list_posts', 'brief', 'search']);

function executeInSession(req) {
  const caps = state.session?.capabilities;
  const compact = (caps?.compact_reads && COMPACT_READS.has(req.op)) ||
    (caps?.review_queues && ['catchup', 'list_items'].includes(req.op));
  return execute(compact ? {...req, compact: true} : req, {signal: state.sessionAbort.signal});
}

function hydrateIcons() {
  for (const node of document.querySelectorAll('[data-icon]')) {
    const name = node.getAttribute('data-icon');
    if (!name) continue;
    node.replaceChildren(icon(name));
  }
}

function stopHeartbeat() {
  if (state.heartbeatTimer !== null) {
    clearInterval(state.heartbeatTimer);
    state.heartbeatTimer = null;
  }
}

function showSyncError(message) {
  const banner = byId('sync-message');
  const label = byId('sync-label');
  label.textContent = message;
  banner.hidden = false;
  if (document.body?.dataset) {
    document.body.dataset.syncError = '1';
  }
}

function clearSyncError() {
  byId('sync-message').hidden = true;
  byId('sync-label').textContent = '';
  if (document.body?.dataset) {
    delete document.body.dataset.syncError;
  }
}

function startHeartbeat() {
  stopHeartbeat();
  const {heartbeat_ms: interval} = sessionCapabilities(state.session);
  if (!interval) return;
  const epoch = state.sessionEpoch;
  const signal = state.sessionAbort.signal;
  state.heartbeatTimer = setInterval(async () => {
    if (epoch !== state.sessionEpoch) return;
    try {
      await heartbeat({signal});
      if (epoch !== state.sessionEpoch) return;
      clearSyncError();
    } catch (err) {
      if (err?.name === 'AbortError' || epoch !== state.sessionEpoch) return;
      if (err instanceof ApiError && err.status === 401) {
        returnToSignIn('Your session expired. Sign in again to continue.');
        return;
      }
      showSyncError(err?.message || 'Connection interrupted.');
    }
  }, interval);
}

function returnToSignIn(message = '') {
  stopHeartbeat();
  state.sessionEpoch += 1;
  if (state.sessionAbort) {
    state.sessionAbort.abort();
  }
  state.sessionAbort = new AbortController();
  clearNotice();
  closeModal({restoreFocus: false});
  closeNavDrawer();
  if (typeof document.querySelectorAll === 'function') {
    document.querySelectorAll('dialog[open]').forEach((d) => d.close());
  }
  state.session = null;
  state.plugins = [];
  state.actor = 'human';
  state.tracks = [];
  state.pendingCount = 0;
  state.latest = 0;
  state.listLatest = null;
  state.refreshThrough = 0;
  state.route = {view: 'overview', arg: ''};
  state.listView = 'overview';
  state.listArg = '';
  state.page = null;
  state.foldByTrack = false;
  state.postsIncludeHistory = false;
  state.reviewsFilter = 'open';
  state.trackFilter = 'active';
  state.searchIncludeHistory = false;
  state.detailHistory = false;
  state.activeRowIndex = -1;
  state.routeToken += 1;
  state.detailToken += 1;
  state.ackInFlight = false;
  state.pendingAckKey = '';
  state.pendingAckRequestID = '';
  if (typeof location !== 'undefined' && location.hash) {
    if (typeof history !== 'undefined' && typeof history.replaceState === 'function') {
      history.replaceState(null, '', (location.pathname || '') + (location.search || ''));
    } else {
      location.hash = '';
    }
  }
  clearSyncError();
  const searchInput = byId('search-query');
  if (searchInput) searchInput.value = '';
  const clearSearch = byId('clear-search');
  if (clearSearch) clearSearch.hidden = true;
  const reading = byId('reading');
  cleanupReader(reading);
  byId('tools')?.replaceChildren();
  reading?.replaceChildren();
  byId('rows')?.replaceChildren();
  byId('filters')?.replaceChildren();
  const detailTitle = byId('detail-title');
  if (detailTitle) detailTitle.textContent = '';
  const viewTitle = byId('view-title');
  if (viewTitle) viewTitle.textContent = '';
  const projectName = byId('project-name');
  if (projectName) projectName.textContent = '';
  const mobileProject = byId('mobile-project');
  if (mobileProject) mobileProject.textContent = '';
  byId('sections')?.replaceChildren();
  byId('tracks')?.replaceChildren();
  byId('saved')?.replaceChildren();

  byId('workspace').hidden = true;
  byId('entrance').hidden = false;
  byId('loading').hidden = true;
  byId('sign-in').hidden = false;
  byId('sign-in-error').textContent = message;
  const tokenInput = byId('token');
  tokenInput.value = '';
  tokenInput.focus();
}

function handleError(err, targetEl = null) {
  if (err?.name === 'AbortError') return;
  if (err instanceof ApiError && err.status === 401) {
    returnToSignIn('Your session expired. Sign in again to continue.');
    return;
  }
  const msg = err?.message || 'Could not load project data.';
  showSyncError(msg);
  if (targetEl) {
    targetEl.replaceChildren(
      el('div', 'empty-state',
        el('p', 'error', msg),
        button('Retry', () => refreshCurrent(), 'refresh', 'subtle')),
    );
  }
}

export function parseHash(hash) {
  const raw = String(hash || '').replace(/^#/, '').trim();
  if (!raw || raw === 'overview') return {view: 'overview', arg: ''};
  if (raw.startsWith('project/')) return sharedRoute(raw);
  if (raw === 'posts') return {view: 'posts', arg: ''};
  if (raw === 'reviews') return {view: 'reviews', arg: ''};
  if (raw === 'catchup') return {view: 'catchup', arg: ''};
  if (raw === 'drafts') return {view: 'drafts', arg: ''};
  const slash = raw.indexOf('/');
  if (slash > 0) {
    const kind = raw.slice(0, slash);
    let arg = raw.slice(slash + 1);
    try {
      arg = decodeURIComponent(arg);
    } catch {
      // Keep raw arg if percent-encoding is malformed.
    }
    if (kind === 'reviews' && /^P\d+$/i.test(arg)) return {view: 'reviews', arg: arg.toUpperCase()};
    if (kind === 'track' && arg) return {view: 'track', arg};
    if (kind === 'search' && arg) return {view: 'search', arg};
    if (kind === 'post' && arg) return {view: 'post', arg: arg.toUpperCase()};
    if (kind === 'item' && arg) return {view: 'item', arg: arg.toUpperCase()};
  }
  return {view: 'overview', arg: ''};
}

function navigate(hash) {
  closeNavDrawer();
  const next = hash.startsWith('#') ? hash : '#' + hash;
  if (location.hash === next) {
    onRouteChange();
  } else {
    location.hash = next;
  }
}

function closeNavDrawer() {
  const nav = byId('navigation');
  if (nav && nav.open) {
    nav.close();
  }
}

function wireMobileDrawer() {
  const nav = byId('navigation');
  const rail = byId('rail');
  const slot = byId('rail-slot');

  nav.addEventListener('close', () => {
    if (rail.parentElement !== slot) {
      slot.append(rail);
    }
  });

  byId('open-menu').addEventListener('click', () => {
    if (rail.parentElement !== nav) {
      nav.append(rail);
    }
    nav.showModal();
  });
  byId('close-menu').addEventListener('click', closeNavDrawer);

  const wideQuery = typeof window.matchMedia === 'function' ?
    window.matchMedia('not all and (max-width: 900px)') : null;
  if (wideQuery && typeof wideQuery.addEventListener === 'function') {
    wideQuery.addEventListener('change', (e) => {
      if (e.matches) {
        closeNavDrawer();
      }
    });
  }
}

function renderAccountButton() {
  const btn = byId('account');
  btn.replaceChildren(
    avatar(state.actor),
    el('span', 'account-info',
      el('strong', 'ellipsis', state.actor),
      el('span', 'muted small ellipsis', state.session?.project?.name || '')),
  );
}

function enabledPlugin(name) {
  return state.plugins.some((p) => p.name === name && p.enabled && p.available && p.protocol === 1);
}

function researchPanel(card, section = 'ref', sourcePost = null) {
  closeNavDrawer();
  openResearch({
    actor: state.actor, signal: state.sessionAbort.signal, card, section, sourcePost, tracks: state.tracks,
    track: state.listView === 'track' ? state.listArg : '',
    onChange: refreshCurrent, onPost: (id) => navigate('#post/' + id), onAuthError: handleError,
  });
}

function renderNav() {
  const sections = byId('sections');
  const draftsCount = state.session ? listDrafts(state.session.project.id, state.actor).length : 0;
  const activeNav = state.route.view === 'post' || state.route.view === 'item' ?
    state.listView : state.route.view;

  const items = [
    {view: 'overview', label: 'Overview', glyph: 'overview', hash: '#overview'},
    {view: 'posts', label: 'Posts', glyph: 'posts', hash: '#posts'},
    {view: 'reviews', label: 'Reviews', glyph: 'reviews', hash: '#reviews', count: state.pendingCount},
    {view: 'catchup', label: 'Catchup', glyph: 'catchup', hash: '#catchup'},
    {view: 'drafts', label: 'Drafts', glyph: 'drafts', hash: '#drafts', count: draftsCount},
  ];

  for (const link of document.querySelectorAll('[data-route]')) {
    if (link.dataset.route === activeNav) link.setAttribute('aria-current', 'page');
    else link.removeAttribute('aria-current');
  }

  const sectionList = el('ul', 'nav-list');
  for (const item of items) {
    const btn = el('button', 'nav-item plain',
      icon(item.glyph),
      el('span', 'ellipsis', item.label),
      item.count > 0 ? el('span', 'nav-count', String(item.count)) : null);
    btn.type = 'button';
    if (activeNav === item.view) {
      btn.classList.add('active');
      btn.setAttribute('aria-current', 'page');
    }
    btn.addEventListener('click', () => navigate(item.hash));
    sectionList.append(el('li', '', btn));
  }
  if (enabledPlugin('research')) {
    sectionList.append(el('li', '', button('Research', () => researchPanel(), 'bookmark', 'nav-item plain')));
  }
  sections.replaceChildren(el('div', 'nav-heading muted small', 'Workspace'), sectionList);

  // Tracks nav
  const tracksNav = byId('tracks');
  const tracksHead = el('div', 'nav-heading-row',
    el('span', 'nav-heading muted small', 'Tracks'),
    button('New', () => openTrackModal(sessionOpts({
      project: state.session.project,
      actor: state.actor,
      onSuccess: (res, name) => {
        if (Array.isArray(res.tracks)) state.tracks = res.tracks;
        renderNav();
        navigate(`#track/${encodeURIComponent(name)}`);
      },
    })), 'add', 'plain small'));

  const trackList = el('ul', 'nav-list');
  for (const tr of state.tracks) {
    const btn = el('button', 'nav-item plain',
      icon('track'),
      el('span', 'ellipsis', tr.name),
      tr.open_items > 0 ? el('span', 'nav-count warn', String(tr.open_items)) :
        tr.count > 0 ? el('span', 'nav-count muted', String(tr.count)) : null);
    btn.type = 'button';
    if (state.route.view === 'track' && state.route.arg === tr.name) {
      btn.classList.add('active');
      btn.setAttribute('aria-current', 'page');
    }
    btn.addEventListener('click', () => navigate(`#track/${encodeURIComponent(tr.name)}`));
    trackList.append(el('li', '', btn));
  }
  if (state.tracks.length === 0) {
    trackList.append(el('li', 'nav-empty muted small', 'No tracks yet'));
  }
  tracksNav.replaceChildren(tracksHead, trackList);

  // Saved searches nav
  const savedNav = byId('saved');
  const searches = state.session ? getSavedSearches(state.session.project.id) : [];
  if (searches.length === 0) {
    savedNav.replaceChildren();
    return;
  }
  const savedList = el('ul', 'nav-list');
  for (const q of searches) {
    const openBtn = el('button', 'nav-item plain',
      icon('bookmark'),
      el('span', 'ellipsis', q));
    openBtn.type = 'button';
    if (state.route.view === 'search' && state.route.arg === q) {
      openBtn.classList.add('active');
      openBtn.setAttribute('aria-current', 'page');
    }
    openBtn.addEventListener('click', () => navigate(`#search/${encodeURIComponent(q)}`));

    const rmBtn = el('button', 'icon-button small', icon('close'));
    rmBtn.type = 'button';
    rmBtn.setAttribute('aria-label', `Remove saved search ${q}`);
    rmBtn.addEventListener('click', (e) => {
      e.stopPropagation();
      if (removeSavedSearch(state.session.project.id, q).includes(q)) {
        announce('Could not remove the saved search.');
        return;
      }
      renderNav();
      if (state.route.view === 'search' && state.route.arg === q) {
        renderSearchView(q, ++state.routeToken);
      }
    });

    savedList.append(el('li', 'nav-saved-row', openBtn, rmBtn));
  }
  savedNav.replaceChildren(el('div', 'nav-heading muted small', 'Saved searches'), savedList);
}

function makeChip(label, active, onClick) {
  const btn = el('button', active ? 'chip active' : 'chip', label);
  btn.type = 'button';
  btn.setAttribute('aria-pressed', String(Boolean(active)));
  btn.addEventListener('click', onClick);
  return btn;
}

function makeItemBadges(item) {
  return el('div', 'tag-row',
    status(item),
    item.implemented ? el('span', 'tag implemented', icon('code'), 'Implemented') : null,
    verificationBadge(item),
    item.disposition ? el('span', 'tag disposition', item.disposition) : null);
}

function makePostRow(post) {
  const btn = el('button', 'row-card plain');
  btn.type = 'button';
  btn.dataset.kind = 'post';
  btn.dataset.id = post.id;
  const {heading, detail} = postListing(post);
  btn.title = heading;
  setRowSelection(btn);
  btn.addEventListener('click', () => navigate(`#post/${post.id}`));

  const tags = el('div', 'tag-row',
    el('span', 'mono small', post.id),
    el('span', 'tag kind', sentenceCase(post.kind || 'note')),
    el('span', 'tag track', post.track || 'inbox'),
    post.supersedes ? el('span', 'tag version', `v${post.version} · supersedes ${post.supersedes}`) : null,
    post.superseded_by ? el('span', 'tag superseded', 'Superseded') : null);

  const meta = el('div', 'row-meta',
    avatar(post.author || '?'),
    el('span', 'ellipsis', post.author || 'unknown'),
    timestamp(post.created_at, true),
    post.replies > 0 ? el('span', 'muted small', `${post.replies} ${post.replies === 1 ? 'reply' : 'replies'}`) : null);

  btn.append(tags, el('div', 'row-title', heading));
  if (detail) btn.append(el('div', 'row-summary muted ellipsis', detail));
  if (post.supersedes) meta.append(el('span', 'small', 'Read full post', icon('next')));
  btn.append(meta);
  return btn;
}

function makeItemRow(item) {
  const btn = el('button', 'row-card plain');
  btn.type = 'button';
  btn.dataset.kind = 'item';
  btn.dataset.id = item.id;
  btn.title = item.body;
  setRowSelection(btn);
  btn.addEventListener('click', () => navigate(`#item/${item.id}`));

  const top = el('div', 'row-top',
    el('span', 'mono small', `${item.id} · ${item.post_id}`),
    el('span', 'tag kind', sentenceCase(item.kind || 'review')),
    timestamp(item.updated_at || item.created_at, true));

  const metaParts = [];
  if (item.author) metaParts.push(`From ${item.author}`);
  if (item.recipient) metaParts.push(`To ${item.recipient}`);
  if (item.claimant) metaParts.push(`Claimed: ${item.claimant}`);

  btn.append(top, el('div', 'row-title', item.body), makeItemBadges(item));
  if (metaParts.length) {
    btn.append(el('div', 'row-meta muted small', metaParts.join(' · ')));
  }
  return btn;
}

// Readers and lists can complete in either order. A newer detail can expose
// changes by another client, including reviews that left the current filter.
// Re-read the list at most once for each newly observed event sequence.
function observeResult(res, source) {
  const seq = Number.isSafeInteger(res?.latest) ? res.latest : null;
  if (source === 'list') state.listLatest = seq;
  if (seq === null || seq >= state.latest) {
    if (seq !== null) state.latest = seq;
    if (typeof res?.pending === 'number') state.pendingCount = res.pending;
  }
  if (source === 'write' || state.listLatest === null || state.listView === 'drafts' ||
      state.latest <= state.listLatest || state.latest <= state.refreshThrough ||
      !['post', 'item'].includes(state.route.view)) return;

  state.refreshThrough = state.latest;
  const token = state.routeToken;
  queueMicrotask(() => {
    if (token === state.routeToken) refreshList();
  });
}

async function performAck(cursor, consumer, btn = null) {
  if (!cursor || state.ackInFlight) return;
  const epoch = state.sessionEpoch;
  const key = consumer + '\x00' + cursor;
  if (state.pendingAckKey !== key || !state.pendingAckRequestID) {
    state.pendingAckKey = key;
    state.pendingAckRequestID = newRequestID();
  }
  state.ackInFlight = true;
  if (btn) btn.disabled = true;
  try {
    await executeInSession({
      op: 'ack',
      actor: state.actor,
      consumer,
      cursor,
      request_id: state.pendingAckRequestID,
    });
    if (epoch !== state.sessionEpoch) return;
    state.pendingAckKey = '';
    state.pendingAckRequestID = '';
    announce('Changes marked read (ACK).');
  } catch (err) {
    if (err?.name === 'AbortError' || epoch !== state.sessionEpoch) return;
    handleError(err);
    return;
  } finally {
    if (epoch === state.sessionEpoch) {
      state.ackInFlight = false;
      if (btn) btn.disabled = false;
    }
  }
  // Build the next page after releasing the guard so a second page of
  // changes can be marked read without a manual refresh.
  await refreshCurrent();
}

function buildAckButton(catchupRes, consumer) {
  const events = Array.isArray(catchupRes?.events) ? catchupRes.events : [];
  const hasNew = events.length > 0;
  const btn = button(
    hasNew ? 'Mark changes read (ACK)' : catchupRes?.more ? 'No events shown' : 'All caught up',
    () => performAck(catchupRes.cursor, consumer, btn),
    'check',
    hasNew ? 'primary small' : 'subtle small',
  );
  btn.disabled = !hasNew || !catchupRes?.cursor || state.ackInFlight;
  return btn;
}

function showLoading(rowsEl) {
  state.listLatest = null;
  rowsEl.replaceChildren(el('p', 'loading-row muted', 'Loading…'));
}

async function renderOverview(token) {
  byId('view-title').textContent = 'Overview';
  const filters = byId('filters');
  filters.replaceChildren();
  if (state.session.capabilities?.fold_by_track) {
    const select = (fold) => {
      state.foldByTrack = fold;
      state.page = null;
      renderOverview(++state.routeToken);
    };
    filters.append(
      makeChip('Recent', !state.foldByTrack, () => select(false)),
      makeChip('Fold by track', state.foldByTrack, () => select(true)),
    );
    if (state.foldByTrack) {
      return renderResults(token, {op: 'brief', fold_by_track: true});
    }
  }
  const rowsEl = byId('rows');
  showLoading(rowsEl);
  state.activeRowIndex = -1;

  const consumer = getConsumer(state.session.project.id, state.actor);
  const epoch = state.sessionEpoch;
  try {
    const [briefRes, catchupRes] = await Promise.all([
      executeInSession({op: 'brief', actor: state.actor}),
      executeInSession({op: 'catchup', actor: state.actor, consumer, limit: 8}),
    ]);
    if (token !== state.routeToken || epoch !== state.sessionEpoch) return;
    clearSyncError();
    if (Array.isArray(briefRes.tracks)) state.tracks = briefRes.tracks;
    observeResult(briefRes, 'list');
    renderNav();

    rowsEl.replaceChildren(...overview({
      name: state.session.project.name,
      brief: briefRes,
      catchup: catchupRes,
      navigate,
      openQueue: state.session.capabilities?.review_queues ? openQueue : null,
      postRow: makePostRow,
      compose: openNewPost,
    }));
    const research = researchSummary(briefRes);
    if (research) rowsEl.prepend(research);
    markSelectedRows();
  } catch (err) {
    if (err?.name === 'AbortError' || token !== state.routeToken || epoch !== state.sessionEpoch) return;
    handleError(err, rowsEl);
  }
}

async function renderPostsView(token) {
  byId('view-title').textContent = 'Posts';
  const filters = byId('filters');
  filters.replaceChildren(
    makeChip('Active', !state.postsIncludeHistory, () => {
      state.postsIncludeHistory = false;
      renderPostsView(++state.routeToken);
    }),
    makeChip('Include superseded', state.postsIncludeHistory, () => {
      state.postsIncludeHistory = true;
      renderPostsView(++state.routeToken);
    }),
  );

  return renderResults(token, {op: 'list_posts', include_history: state.postsIncludeHistory});
}

function openQueue(filter) {
  state.reviewsFilter = filter;
  navigate('#reviews');
}

function renderReviewsView(token) {
  const post = state.listArg;
  byId('view-title').textContent = post ? 'Reviews · ' + post : 'Reviews';
  const filters = byId('filters');
  const queues = state.session.capabilities?.review_queues;
  renderReviewFilters(filters, state.reviewsFilter, queues, (filter) => {
    state.reviewsFilter = filter;
    renderReviewsView(++state.routeToken);
    const active = filters.querySelector('button[aria-pressed="true"]') ||
      filters.querySelector('select');
    active?.focus({preventScroll: true});
  });
  const query = reviewQuery(state.reviewsFilter, state.actor);
  if (post) {
    query.post_id = post;
    filters.append(button('Open ' + post, () => navigate('#post/' + post), 'posts', 'plain small'));
  }
  return renderResults(token, query);
}

async function renderCatchupView(token) {
  byId('view-title').textContent = 'Catchup';
  byId('filters').replaceChildren();
  const rowsEl = byId('rows');
  showLoading(rowsEl);
  state.activeRowIndex = -1;

  const consumer = getConsumer(state.session.project.id, state.actor);
  const epoch = state.sessionEpoch;
  try {
    const res = await executeInSession({
      op: 'catchup',
      actor: state.actor,
      consumer,
      limit: 50,
    });
    if (token !== state.routeToken || epoch !== state.sessionEpoch) return;
    clearSyncError();
    observeResult(res, 'list');
    renderNav();

    const events = Array.isArray(res.events) ? res.events : [];
    const needsYou = Array.isArray(res.needs_you) ? res.needs_you : [];
    const waiting = Array.isArray(res.waiting) ? res.waiting : [];

    const headerCard = el('div', 'info-card',
      el('div', 'info-card-top',
        el('strong', '', `Consumer: ${consumer}`),
        buildAckButton(res, consumer)),
      el('p', 'muted small',
        `Acked seq ${res.acked_seq || 0} of ${res.latest || 0}` +
        (res.more ? ' · More events available after ACK.' : ' · End of stream.')),
      el('p', 'muted small', 'Reading does not move your cursor. Unresolved items are never cleared by ACK.'));

    const nodes = [headerCard];
    if (res.truncated) {
      nodes.push(el('div', 'callout warning',
        `Response truncated (${res.omitted || 0} omitted). ` +
          (events.length ? 'Mark this page read to see the next batch.' :
            'No events can be acknowledged. Refresh or check the project in the CLI.')));
    }

    nodes.push(makeSection(
      'Events since ACK',
      events.length,
      events.length ? events.map((event) => eventRow(event, navigate)) :
        [el('p', 'muted empty-inline', res.more ? 'No events on this page.' : 'No new events since your last ACK.')],
    ));

    const queues = [
      ['needs-you', 'Needs you', needsYou, res.needs_you_total],
      ['waiting', 'Waiting on others', waiting, res.waiting_total],
    ];
    for (const [filter, title, items, total = items.length] of queues) {
      if (!total) continue;
      const all = total > items.length && state.session.capabilities?.review_queues ?
        queueLink(title, filter, openQueue) : null;
      nodes.push(makeSection(title, total, items.map(makeItemRow), all));
    }

    rowsEl.replaceChildren(...nodes);
  } catch (err) {
    if (err?.name === 'AbortError' || token !== state.routeToken || epoch !== state.sessionEpoch) return;
    handleError(err, rowsEl);
  }
}

function renderDraftsView() {
  byId('view-title').textContent = 'Drafts';
  byId('filters').replaceChildren();
  const rowsEl = byId('rows');
  state.activeRowIndex = -1;
  renderNav();

  const drafts = listDrafts(state.session.project.id, state.actor);
  if (!drafts.length) {
    rowsEl.replaceChildren(el('div', 'empty-state',
      el('p', 'muted', `No saved drafts for ${state.actor} in this project.`),
      button('New post', () => openNewPost(), 'compose', 'primary')));
    return;
  }

  const cards = drafts.map((draft) => {
    const title = draft.title || draft.slot || 'Untitled draft';
    const snippet = [draft.body, draft.replyBody, draft.note, draft.summary, draft.existingPostID]
      .map((s) => String(s || '').trim())
      .find(Boolean)?.slice(0, 140) || '';
    const isRespondDraft = draft.mode === 'respond' ||
      ((draft.mode === 'link' || draft.mode === 'new') && Boolean(draft.itemID)) ||
      String(draft.slot || '').startsWith('respond:');
    const respondItemID = draft.itemID ||
      (String(draft.slot || '').startsWith('respond:') ? String(draft.slot).slice('respond:'.length) : '');
    const resumeBtn = button('Resume', async () => {
      const epoch = state.sessionEpoch;
      const project = state.session?.project;
      const actor = state.actor;
      if (!project) return;
      if (isRespondDraft) {
        if (!respondItemID) {
          handleError(new Error('Saved respond draft is missing its item ID.'));
          return;
        }
        try {
          const res = await executeInSession({op: 'show', target: respondItemID});
          if (epoch !== state.sessionEpoch) return;
          if (!res?.item) {
            throw new Error('Item not found.');
          }
          openRespondModal(sessionOpts({
            item: res.item,
            project,
            actor,
            onInspectItem: (id) => navigate(`#item/${id}`),
            onSuccess: () => {
              renderNav();
              navigate(`#item/${respondItemID}`);
            },
          }));
        } catch (err) {
          if (err?.name === 'AbortError' || epoch !== state.sessionEpoch) return;
          handleError(err);
        }
        return;
      }

      if (draft.mode === 'ask' && draft.postID) {
        try {
          const res = await executeInSession({op: 'show', target: draft.postID});
          if (epoch !== state.sessionEpoch) return;
          if (!res?.post) {
            throw new Error('Post not found.');
          }
          openAskModal(sessionOpts({
            post: res.post,
            quote: draft.quote || '',
            anchor: draft.anchor || '',
            project,
            actor,
            tracks: state.tracks,
            draftSlot: draft.slot,
            onSuccess: (created) => {
              renderNav();
              if (created.item?.id) navigate(`#item/${created.item.id}`);
            },
          }));
        } catch (err) {
          if (err?.name === 'AbortError' || epoch !== state.sessionEpoch) return;
          handleError(err);
        }
        return;
      }

      let targetPost = null;
      if ((draft.mode === 'reply' || draft.mode === 'revise') && draft.targetID) {
        try {
          const res = await executeInSession({op: 'show', target: draft.targetID});
          if (epoch !== state.sessionEpoch) return;
          targetPost = res.post || null;
        } catch (err) {
          if (err?.name === 'AbortError' || epoch !== state.sessionEpoch) return;
          if (err instanceof ApiError && err.status === 401) {
            handleError(err);
            return;
          }
          if (draft.mode === 'revise' &&
              (!Number.isInteger(draft.pendingExpectedVersion) || draft.pendingExpectedVersion <= 0)) {
            handleError(err);
            return;
          }
          targetPost = {
            id: draft.targetID,
            version: draft.mode === 'revise' ? draft.pendingExpectedVersion : (draft.pendingExpectedVersion || 1),
            track: draft.track || 'inbox',
          };
        }
      }
      if (epoch !== state.sessionEpoch) return;
      openComposeModal(sessionOpts({
        mode: draft.mode || 'post',
        targetPost,
        tracks: state.tracks,
        project,
        actor,
        defaultTrack: draft.track || 'inbox',
        draftSlot: draft.slot,
        onInspectPost: (id) => navigate(`#post/${id}`),
        onSuccess: (created) => {
          renderNav();
          if (created.post?.id) navigate(`#post/${created.post.id}`);
        },
      }));
    }, 'compose', 'primary small');

    const discardBtn = button('Discard', () => {
      const cleared = clearDraft(state.session.project.id, state.actor, draft.slot);
      announce(cleared ? 'Draft discarded.' : 'Could not discard this draft.');
    }, 'close', 'plain small');

    return el('article', 'info-card draft-card',
      el('div', 'info-card-top',
        el('strong', 'ellipsis', title),
        draft.updatedAt ? timestamp(draft.updatedAt, true) : null),
      el('div', 'tag-row',
        el('span', 'tag kind', isRespondDraft ? 'respond' : (draft.mode || 'post')),
        el('span', 'mono small muted', draft.slot)),
      snippet ? el('p', 'muted', snippet) : null,
      el('div', 'item-actions compact', resumeBtn, discardBtn));
  });

  rowsEl.replaceChildren(...cards);
}

async function renderTrackView(trackName, token) {
  byId('view-title').textContent = `#${trackName}`;
  const filters = byId('filters');
  filters.replaceChildren(
    makeChip('Active', state.trackFilter === 'active', () => {
      state.trackFilter = 'active';
      renderTrackView(trackName, ++state.routeToken);
    }),
    makeChip('Include superseded', state.trackFilter === 'history', () => {
      state.trackFilter = 'history';
      renderTrackView(trackName, ++state.routeToken);
    }),
    makeChip('Items', state.trackFilter === 'items', () => {
      state.trackFilter = 'items';
      renderTrackView(trackName, ++state.routeToken);
    }),
  );

  const query = state.trackFilter === 'items' ?
    {op: 'list_items', track: trackName} :
    {op: 'list_posts', track: trackName, include_history: state.trackFilter === 'history'};
  return renderResults(token, query);
}

function recordHistory(query, initial) {
  if (!state.session?.capabilities?.history) return null;
  const session = state.session;
  const label = query.track ? 'Track history' : 'Review history';
  return historySection(label, async (offset) => {
    if (session !== state.session) return null;
    const page = await executeInSession({op: 'history', ...query, offset});
    return session === state.session ? page : null;
  }, initial);
}

function researchSummary(brief, track = '') {
  const research = brief?.extensions?.research;
  if (!research) return null;
  const {baselines, ledger, profile} = research;
  const panel = el('div', 'research-summary');
  const open = (section) => () => researchPanel(null, section);
  const label = (text, section) => button(text, open(section), null, 'plain small');
  if (profile?.objective) panel.append(el('strong', '', profile.objective));
  if (baselines) {
    for (const [title, slot] of [['Release', baselines.release], ['Research', baselines.research]]) {
      if (!slot) continue;
      const item = slot.baseline;
      const origin = slot.inherited ? 'Project default' : slot.scope === 'track' ? track : '';
      const detail = [item?.revision, item?.protocol, item?.dataset, slot.reason].filter(Boolean);
      panel.append(el('div', '',
          label([title, item ? item.id + ' · ' + item.title : 'Unknown', origin].filter(Boolean).join(' · '), 'baseline'),
          detail.length && el('p', 'muted small', detail.join(' · ')) || null));
    }
  }
  panel.append(el('div', 'plugin-actions',
      label('Baselines', 'baseline'),
      label('Ledger · ' + (ledger?.total ?? 0), 'ledger'),
      track ? label('Track profile', 'profile') : null));
  for (const entry of ledger?.entries || []) {
    panel.append(el('p', 'small',
        el('strong', '', entry.status === 'REOPENED' ? 'Reopened' : entry.verdict),
        ' · ' + entry.topic + ' · ' + entry.conditions));
  }
  return panel;
}

function trackCard(trackName, brief) {
  const meta = state.tracks.find((t) => t.name === trackName) || {name: trackName};
  return el('div', 'info-card track-card',
    el('div', 'info-card-top',
      el('strong', '', meta.headline || `Track #${trackName}`),
      button('Edit track', () => openTrackModal(sessionOpts({
        track: meta,
        project: state.session.project,
        actor: state.actor,
        onSuccess: (res) => {
          if (Array.isArray(res.tracks)) state.tracks = res.tracks;
          renderTrackView(trackName, ++state.routeToken);
        },
      })), 'settings', 'subtle small')),
    meta.state ? el('div', 'tag-row', el('span', 'tag kind', meta.state)) : null,
    meta.next_step ? el('p', 'muted', `Next step: ${meta.next_step}`) : null,
    researchSummary(brief, trackName),
    recordHistory({track: trackName}));
}

async function renderSearchView(query, token) {
  byId('view-title').textContent = `Search: ${query}`;
  const searchInput = byId('search-query');
  if (searchInput.value !== query) {
    searchInput.value = query;
  }
  byId('clear-search').hidden = !searchInput.value;

  const isSaved = getSavedSearches(state.session.project.id).includes(query);
  const filters = byId('filters');
  filters.replaceChildren(
    makeChip('Current', !state.searchIncludeHistory, () => {
      state.searchIncludeHistory = false;
      renderSearchView(query, ++state.routeToken);
    }),
    makeChip('Include history', state.searchIncludeHistory, () => {
      state.searchIncludeHistory = true;
      renderSearchView(query, ++state.routeToken);
    }),
    makeChip(isSaved ? 'Saved' : 'Save search', isSaved, () => {
      const update = isSaved ? removeSavedSearch : addSavedSearch;
      const saved = update(state.session.project.id, query).includes(query);
      if (isSaved === saved) {
        announce('Could not update saved searches. Check browser storage.');
        return;
      }
      announce(saved ? 'Search saved.' : 'Removed saved search.');
      renderNav();
      renderSearchView(query, ++state.routeToken);
    }),
  );

  return renderResults(token, {op: 'search', query, include_history: state.searchIncludeHistory});
}

// Each expanded track pages its own active posts. Keep this position local
// to the section so it never moves the outer track page or a Catchup cursor.
function foldedTrack(track, initial, send) {
  let latest = initial;
  const rows = el('div', '', makePostRow(latest));
  if (track.count === 1) return makeSection(track.name, track.count, [rows]);

  let expanded = false;
  const toggle = button('Expand', () => {
    if (expanded) {
      rows.replaceChildren(makePostRow(latest));
      setExpanded(false);
    } else {
      load();
    }
  }, null, 'small plain');
  function setExpanded(value) {
    expanded = value;
    toggle.textContent = value ? 'Collapse' : 'Expand';
    toggle.setAttribute('aria-label', toggle.textContent + ' ' + track.name);
    toggle.setAttribute('aria-expanded', String(value));
  }
  async function load(position) {
    if (toggle.disabled) return;
    toggle.disabled = true;
    rows.setAttribute('aria-busy', 'true');
    try {
      const page = await readPage(send, {op: 'list_posts', track: track.name}, position);
      if (!rows.isConnected) return;
      // Another writer can revise or move the head between the overview
      // and expansion. Never restore an old revision when collapsing.
      if (!page.records.length) return refreshList();
      if (!page.offset) latest = page.records[0];
      section.querySelector('.section-count').textContent = String(page.result.total);
      const pager = pageControls(page, load, track.name + ' post pages');
      rows.replaceChildren(...(pager ? [pager] : []), ...page.records.map(makePostRow));
      setExpanded(true);
      if (position) rows.querySelector('.row-card')?.focus();
    } catch (err) {
      if (err?.name === 'AbortError' || !rows.isConnected) return;
      handleError(err, rows);
      setExpanded(true);
    } finally {
      toggle.disabled = false;
      rows.removeAttribute('aria-busy');
    }
  }
  setExpanded(false);
  const section = makeSection(track.name, track.count, [rows], toggle);
  return section;
}

function emptyResults(query) {
  if (query.fold_by_track) {
    return el('p', 'muted empty-inline', 'No tracks with current posts.');
  }
  if (query.track) {
    return el('p', 'muted empty-inline', query.op === 'list_items' ?
      'No items on this track.' : 'No posts on this track yet.');
  }
  if (query.op === 'list_posts') {
    return el('div', 'empty-state',
      el('p', 'muted', 'No posts in this view yet.'),
      button('New post', openNewPost, 'compose', 'primary'));
  }
  return el('div', 'empty-state', el('p', 'muted', query.op === 'search' ?
    `No posts matched “${query.query}”.` : 'No matching review items.'));
}

async function renderResults(token, query) {
  const epoch = state.sessionEpoch;
  const current = () => epoch === state.sessionEpoch && token === state.routeToken;
  const rows = byId('rows');
  const filters = byId('filters');
  filters.querySelector('.pagination')?.remove();
  showLoading(rows);
  state.activeRowIndex = -1;
  try {
    const send = (request) => {
      if (!current()) throw new DOMException('Page changed', 'AbortError');
      return executeInSession(request);
    };
    const [page, metadata, brief] = await Promise.all([
      readPage(send, query, state.page),
      query.track ? send({op: 'list_tracks'}) : null,
      query.track && enabledPlugin('research') ?
        send({op: 'brief', track: query.track, actor: state.actor}).catch(() => null) : null,
    ]);
    if (!current()) return;
    state.page = page.current;
    if (Array.isArray(metadata?.tracks)) state.tracks = metadata.tracks;
    observeResult(page.result, 'list');
    clearSyncError();
    renderNav();

    const pager = pageControls(page, async (position) => {
      if (!current()) return;
      state.page = position;
      const next = ++state.routeToken;
      await renderResults(next, query);
      if (state.routeToken !== next || isModalOpen()) return;
      rows.scrollTop = 0;
      const first = rows.querySelector('.row-card');
      if (first) {
        state.activeRowIndex = 0;
        first.focus({preventScroll: true});
        first.scrollIntoView({block: 'nearest'});
      }
    });
    if (pager) filters.append(pager);
    const contents = [];
    if (query.track) contents.push(trackCard(query.track, brief));
    if (!page.records.length) {
      contents.push(emptyResults(query));
    } else if (query.fold_by_track) {
      contents.push(...page.records.map((track, i) => foldedTrack(track, page.result.posts[i], send)));
    } else {
      if (query.op === 'search' && !pager) {
        const count = page.result.total ?? page.records.length;
        contents.push(el('p', 'muted small empty-inline', `${count} matching ${count === 1 ? 'post' : 'posts'}`));
      }
      contents.push(...page.records.map(query.op === 'list_items' ? makeItemRow : makePostRow));
    }
    rows.replaceChildren(...contents);
  } catch (err) {
    if (err?.name === 'AbortError' || !current()) return;
    handleError(err, rows);
  }
}

function buildReaderActions() {
  const afterMutation = async (res, {skipDetail = false} = {}) => {
    if (Array.isArray(res?.tracks)) state.tracks = res.tracks;
    observeResult(res, 'write');
    renderNav();
    await (skipDetail ? refreshList() : refreshCurrent());
  };

  return {
    navigate,
    onReply: (post) => openComposeModal(sessionOpts({
      mode: 'reply',
      targetPost: post,
      tracks: state.tracks,
      project: state.session.project,
      actor: state.actor,
      defaultTrack: post.track,
      onInspectPost: (id) => navigate(`#post/${id}`),
      onSuccess: (res) => {
        const nextID = String(res.post?.id || '').trim();
        afterMutation(res, {skipDetail: Boolean(nextID)});
        if (nextID) navigate(`#post/${nextID}`);
      },
    })),
    onRevise: (post) => openComposeModal(sessionOpts({
      mode: 'revise',
      targetPost: post,
      tracks: state.tracks,
      project: state.session.project,
      actor: state.actor,
      defaultTrack: post.track,
      onInspectPost: (id) => navigate(`#post/${id}`),
      onSuccess: (res) => {
        const nextID = String(res.post?.id || '').trim();
        afterMutation(res, {skipDetail: Boolean(nextID)});
        if (nextID) navigate(`#post/${nextID}`);
      },
    })),
    onAsk: (post, selection = {}) => openAskModal(sessionOpts({
      post,
      quote: selection.quote || '',
      anchor: selection.anchor || '',
      project: state.session.project,
      actor: state.actor,
      tracks: state.tracks,
      onSuccess: afterMutation,
    })),
    onClaim: (item) => openClaimModal(sessionOpts({
      item,
      project: state.session.project,
      actor: state.actor,
      onInspectItem: (id) => navigate(`#item/${id}`),
      onSuccess: afterMutation,
    })),
    onRespond: (item) => openRespondModal(sessionOpts({
      item,
      project: state.session.project,
      actor: state.actor,
      onInspectItem: (id) => navigate(`#item/${id}`),
      onSuccess: afterMutation,
    })),
    onImplement: (item) => openImplementModal(sessionOpts({
      item,
      project: state.session.project,
      actor: state.actor,
      onInspectItem: (id) => navigate(`#item/${id}`),
      onSuccess: afterMutation,
    })),
    onVerify: (item) => openVerifyModal(sessionOpts({
      item,
      project: state.session.project,
      actor: state.actor,
      onInspectItem: (id) => navigate(`#item/${id}`),
      onSuccess: afterMutation,
    })),
    onResolve: (item) => openResolveModal(sessionOpts({
      item,
      project: state.session.project,
      actor: state.actor,
      onInspectItem: (id) => navigate(`#item/${id}`),
      onSuccess: afterMutation,
    })),
    onReopen: (item) => openReopenModal(sessionOpts({
      item,
      project: state.session.project,
      actor: state.actor,
      onInspectItem: (id) => navigate(`#item/${id}`),
      onSuccess: afterMutation,
    })),
    onToggleHistory: () => {
      state.detailHistory = !state.detailHistory;
      return state.detailHistory;
    },
  };
}

async function loadPostDetail(id, token) {
  const reading = byId('reading');
  const tools = byId('tools');
  const titleEl = byId('detail-title');
  titleEl.textContent = id;
  tools.replaceChildren();
  cleanupReader(reading);
  reading.replaceChildren(el('p', 'loading-row muted', 'Loading post…'));

  const epoch = state.sessionEpoch;
  try {
    const showRes = await executeInSession({op: 'show', target: id});
    if (token !== state.detailToken || epoch !== state.sessionEpoch) return;
    clearSyncError();
    observeResult(showRes, 'detail');
    renderNav();

    renderPostDetail({
      container: reading,
      tools,
      titleEl,
      data: {
        post: showRes.post,
        cards: showRes.extensions?.research?.entries || [],
        relations: showRes.relations || [],
        items: showRes.items || [],
        itemTotal: showRes.item_total,
        backlinks: showRes.backlinks || [],
        threadPages: state.session?.capabilities?.thread_pages,
        historyLoaded: state.detailHistory,
      },
      state,
      actions: {
        ...buildReaderActions(),
        onCard: researchPanel,
        onLedger: enabledPlugin('research') ? (post) => researchPanel(null, 'ledger', post) : null,
        // Keep slow or oversized threads independent from the requested post.
        async readThread(history, position) {
          const current = () => token === state.detailToken && epoch === state.sessionEpoch;
          if (!current()) return null;
          try {
            const page = await readPage(executeInSession,
                {op: 'thread', target: id, depth: 1, include_history: history}, position);
            if (!current()) return null;
            observeResult(page.result, 'detail');
            return page;
          } catch (err) {
            if (!current() || err?.name === 'AbortError') return null;
            if (err instanceof ApiError && err.status === 401) {
              handleError(err);
              return null;
            }
            throw err;
          }
        },
      },
    });
  } catch (err) {
    if (err?.name === 'AbortError' || token !== state.detailToken || epoch !== state.sessionEpoch) return;
    handleError(err, reading);
  }
}

async function loadItemDetail(id, token) {
  const reading = byId('reading');
  const tools = byId('tools');
  const titleEl = byId('detail-title');
  titleEl.textContent = id;
  tools.replaceChildren();
  cleanupReader(reading);
  reading.replaceChildren(el('p', 'loading-row muted', 'Loading item…'));

  const epoch = state.sessionEpoch;
  try {
    const res = await executeInSession({op: 'show', target: id});
    if (token !== state.detailToken || epoch !== state.sessionEpoch) return;
    clearSyncError();
    observeResult(res, 'detail');
    renderNav();

    renderItemDetail({
      container: reading,
      tools,
      titleEl,
      data: {
        item: res.item,
        post: res.post || null,
        history: recordHistory({target: id}, res),
      },
      state,
      actions: buildReaderActions(),
    });
  } catch (err) {
    if (err?.name === 'AbortError' || token !== state.detailToken || epoch !== state.sessionEpoch) return;
    handleError(err, reading);
  }
}

function clearReader() {
  byId('detail-title').textContent = '';
  byId('tools').replaceChildren();
  const reading = byId('reading');
  cleanupReader(reading);
  reading.replaceChildren();
}

function openNewPost() {
  const defaultTrack = state.route.view === 'track' && state.route.arg ? state.route.arg : 'inbox';
  openComposeModal(sessionOpts({
    mode: 'post',
    tracks: state.tracks,
    project: state.session.project,
    actor: state.actor,
    defaultTrack,
    onInspectPost: (id) => navigate(`#post/${id}`),
    onSuccess: async (res) => {
      await refreshList();
      if (res.post?.id) {
        navigate(`#post/${res.post.id}`);
      }
    },
  }));
}

function usesDarkPalette() {
  const mode = document.documentElement.dataset.theme;
  return mode ? mode === 'dark' : Boolean(window.matchMedia?.('(prefers-color-scheme: dark)')?.matches);
}

function renderAppearance() {
  const btn = byId('appearance');
  const dark = usesDarkPalette();
  btn.title = dark ? 'Use light theme' : 'Use dark theme';
  btn.setAttribute('aria-label', btn.title);
  btn.replaceChildren(icon(dark ? 'sun' : 'moon'));
}

export function applyTheme(mode) {
  if (mode === 'light' || mode === 'dark') {
    document.documentElement.dataset.theme = mode;
  } else {
    delete document.documentElement.dataset.theme;
  }
  renderAppearance();
}

function changeTheme(mode) {
  applyTheme(setTheme(mode));
  return getTheme() === mode;
}

async function projectPlugins(change) {
  const session = state.session;
  const request = ++state.pluginRequest;
  const result = await executeInSession(change ?
    {op: 'plugin_set', actor: state.actor, plugin: change} : {op: 'plugins'});
  if (session !== state.session) return [];
  if (request !== state.pluginRequest) return state.plugins;
  const changed = JSON.stringify(state.plugins) !== JSON.stringify(result.plugins || []);
  state.plugins = result.plugins || [];
  if (changed) renderNav();
  // Initial deep links can render before discovery. Reconcile only affected
  // content, without making ordinary navigation wait on an optional read.
  if (change || (changed && (state.listView === 'track' || state.route.view === 'post'))) {
    refreshCurrent();
  }
  return state.plugins;
}

function openSettings() {
  openSettingsModal({
    projectPlugins,
    session: state.session,
    actor: state.actor,
    theme: document.documentElement.dataset.theme || 'system',
    onActorChange: (next) => {
      state.actor = setActor(state.session.project.id, next);
      renderAccountButton();
      renderNav();
      refreshCurrent();
      return getActor(state.session.project.id) === state.actor;
    },
    onThemeChange: changeTheme,
    onSignOut: async () => {
      stopHeartbeat();
      const pending = logout();
      returnToSignIn('Signed out.');
      await pending;
    },
    onQuitUI: async () => {
      stopHeartbeat();
      try {
        await quitUI();
        returnToSignIn('Local UI server stopped. You can close this tab.');
      } catch (err) {
        handleError(err);
      }
    },
  });
}

async function refreshList() {
  const token = ++state.routeToken;
  byId('workspace').dataset.list = state.listView;
  switch (state.listView) {
    case 'posts':
      await renderPostsView(token);
      break;
    case 'reviews':
      await renderReviewsView(token);
      break;
    case 'catchup':
      await renderCatchupView(token);
      break;
    case 'drafts':
      renderDraftsView();
      break;
    case 'track':
      await renderTrackView(state.listArg, token);
      break;
    case 'search':
      await renderSearchView(state.listArg, token);
      break;
    default:
      await renderOverview(token);
      break;
  }
}

function refreshWorkspace() {
  if (sessionCapabilities(state.session).plugins) projectPlugins().catch(() => {});
  return refreshCurrent();
}

async function refreshCurrent() {
  if (!state.session) return;
  const tasks = [refreshList()];
  if (state.route.view === 'post' && state.route.arg) {
    tasks.push(loadPostDetail(state.route.arg, ++state.detailToken));
  } else if (state.route.view === 'item' && state.route.arg) {
    tasks.push(loadItemDetail(state.route.arg, ++state.detailToken));
  }
  await Promise.all(tasks);
}

function setRowSelection(row) {
  const selected = row.dataset.kind === state.route.view && row.dataset.id === state.route.arg;
  row.classList.toggle('selected', selected);
  if (selected) row.setAttribute('aria-current', 'true');
  else row.removeAttribute('aria-current');
}

function markSelectedRows() {
  for (const row of byId('rows').querySelectorAll('.row-card')) {
    setRowSelection(row);
  }
}

async function onRouteChange() {
  if (!state.session) return;
  const route = parseHash(location.hash);
  const workspace = byId('workspace');

  if (route.view === 'invalid-link' || (route.projectID && route.projectID !== state.session.project.id)) {
    // Invalidate in-flight reads and leave refresh with no target to retry.
    state.detailToken += 1;
    state.route = {view: 'invalid-link', arg: ''};
    workspace.dataset.view = 'detail';
    clearReader();
    markSelectedRows();
    renderNav();
    const title = byId('detail-title');
    title.textContent = 'Link unavailable';
    byId('reading').append(el('div', 'empty-state',
        el('p', '', route.projectID ?
          'This link belongs to another project. Check which host you opened.' :
          'The project link is incomplete. Ask for a new link.'),
        button('Open current overview', () => navigate('#overview'), 'project', 'subtle')));
    title.focus({preventScroll: true});
    return;
  }

  if (route.view === 'post' || route.view === 'item') {
    const targetChanged = state.route.view !== route.view || state.route.arg !== route.arg;
    if (targetChanged) {
      byId('reader')?.scrollTo?.(0, 0);
      state.detailHistory = false;
    }
    const prevView = workspace.dataset.view;
    state.route = route;
    workspace.dataset.view = 'detail';
    markSelectedRows();
    renderNav();
    if (prevView !== 'detail' || targetChanged) {
      // The split layout reflows long rows. Keep the open record in view
      // without moving focus away from the reader or scrolling a hidden list.
      if (!singlePaneReader()) {
        byId('rows').querySelector('.selected')?.scrollIntoView({block: 'nearest'});
      }
      byId('detail-title')?.focus?.({preventScroll: true});
    }
    if (!byId('rows').childNodes.length) {
      refreshList();
    }
    if (route.view === 'post') {
      await loadPostDetail(route.arg, ++state.detailToken);
    } else {
      await loadItemDetail(route.arg, ++state.detailToken);
    }
    return;
  }

  const sameList = state.listView === route.view && state.listArg === route.arg;
  const returning = sameList && ['post', 'item'].includes(state.route.view) ? state.route : null;
  if (!sameList) {
    // A post link includes closed requests. Leaving that scope returns
    // to the project queue, while returning from an item keeps the page.
    if (route.view === 'reviews') {
      if (route.arg) state.reviewsFilter = 'all';
      else if (state.listView === 'reviews' && state.listArg) state.reviewsFilter = 'open';
    }
    state.page = null;
    byId('feed')?.scrollTo?.(0, 0);
  }
  state.route = route;
  state.listView = route.view;
  state.listArg = route.arg;
  state.detailToken += 1;
  workspace.dataset.view = 'list';
  renderNav();
  clearReader();
  await refreshList();
  if (returning && state.route === route && !isModalOpen() && !isEditableTarget(document.activeElement)) {
    const rows = [...byId('rows').querySelectorAll('.row-card')];
    const index = rows.findIndex((r) => r.dataset.id === returning.arg && r.dataset.kind === returning.view);
    if (index >= 0) {
      state.activeRowIndex = index;
      rows[index].focus({preventScroll: true});
      rows[index].scrollIntoView({block: 'nearest'});
    }
  }
}

export function isEditableTarget(target) {
  if (!(target instanceof Element)) return false;
  if (target.isContentEditable) return true;
  const tag = String(target.tagName || '').toUpperCase();
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT';
}

function singlePaneReader() {
  return byId('workspace').dataset.view === 'detail' &&
    window.matchMedia?.('(max-width: 900px)').matches;
}

function moveActiveRow(delta) {
  const rows = [...byId('rows').querySelectorAll('.row-card')];
  if (!rows.length) return;
  // A narrow viewport hides the entire list. Follow the adjacent record
  // there instead of moving keyboard focus onto an invisible button.
  if (singlePaneReader()) {
    // A second key can arrive before the previous hashchange has fired.
    const target = parseHash(location.hash);
    const current = rows.findIndex((row) =>
      row.dataset.kind === target.view && row.dataset.id === target.arg);
    if (current >= 0) rows[current + delta]?.click();
    return;
  }
  const focused = rows.indexOf(document.activeElement);
  if (focused >= 0) {
    state.activeRowIndex = focused;
  } else if (byId('workspace').dataset.view === 'detail') {
    state.activeRowIndex = rows.findIndex((row) => row.classList.contains('selected'));
  }
  const next = state.activeRowIndex < 0 ?
    (delta > 0 ? 0 : rows.length - 1) :
    Math.max(0, Math.min(rows.length - 1, state.activeRowIndex + delta));
  state.activeRowIndex = next;
  const target = rows[next];
  rows.forEach((r, i) => r.classList.toggle('keyboard-focus', i === next));
  target.focus();
  target.scrollIntoView({block: 'nearest'});
}

function clearKeyboardFocus() {
  const rowsEl = byId('rows');
  if (!rowsEl) return;
  for (const row of rowsEl.querySelectorAll('.keyboard-focus')) {
    row.classList.remove('keyboard-focus');
  }
}

function wireShortcuts() {
  document.addEventListener('pointerdown', clearKeyboardFocus);
  document.addEventListener('keydown', (e) => {
    if (!state.session) return;
    if (e.isComposing || e.keyCode === 229) return;
    if (e.metaKey || e.ctrlKey || e.altKey) return;
    if (isModalOpen() || byId('navigation').open) return;
    if (isEditableTarget(e.target)) return;

    const key = e.key;
    if (key === 'n' || key === 'N') {
      e.preventDefault();
      openNewPost();
    } else if (key === '/') {
      e.preventDefault();
      if (singlePaneReader()) byId('go-back').click();
      byId('search-query').focus();
    } else if (key === 'Escape' && byId('workspace').dataset.view === 'detail') {
      e.preventDefault();
      byId('go-back').click();
    } else if (key === 'j' || key === 'J') {
      e.preventDefault();
      moveActiveRow(1);
    } else if (key === 'k' || key === 'K') {
      e.preventDefault();
      moveActiveRow(-1);
    } else if (key === 'r' || key === 'R') {
      e.preventDefault();
      refreshWorkspace();
    } else if (key === '?') {
      e.preventDefault();
      openShortcutsModal();
    }
  });
}

function wireWorkspaceControls() {
  byId('project').addEventListener('click', openSettings);
  byId('account').addEventListener('click', openSettings);
  byId('help').addEventListener('click', openShortcutsModal);
  byId('appearance').addEventListener('click', () => {
    if (!changeTheme(usesDarkPalette() ? 'light' : 'dark')) announce('Theme changed for this page only.');
  });
  window.matchMedia?.('(prefers-color-scheme: dark)')?.addEventListener?.('change', renderAppearance);
  byId('new-post').addEventListener('click', openNewPost);
  byId('mobile-post').addEventListener('click', openNewPost);
  byId('refresh').addEventListener('click', refreshWorkspace);
  byId('refresh-detail').addEventListener('click', refreshWorkspace);
  byId('retry-sync').addEventListener('click', refreshWorkspace);

  byId('skip').addEventListener('click', () => {
    const workspace = byId('workspace');
    const target = workspace.dataset.view === 'detail' ? byId('detail-title') : byId('view-title');
    target.focus();
  });

  byId('go-back').addEventListener('click', () => {
    byId('workspace').dataset.view = 'list';
    const suffix = state.listArg ? '/' + encodeURIComponent(state.listArg) : '';
    navigate('#' + (state.listView || 'overview') + suffix);
    byId('view-title').focus();
  });

  const searchForm = byId('search-form');
  const searchInput = byId('search-query');
  const clearBtn = byId('clear-search');

  searchInput.addEventListener('input', () => {
    clearBtn.hidden = !searchInput.value;
  });

  searchInput.addEventListener('keydown', (e) => {
    if (e.isComposing || e.keyCode === 229) return;
    if (e.key === 'Escape') {
      e.preventDefault();
      searchInput.blur();
    }
  });

  clearBtn.addEventListener('click', () => {
    searchInput.value = '';
    clearBtn.hidden = true;
    searchInput.focus();
    if (state.route.view === 'search') {
      navigate('#overview');
    }
  });

  searchForm.addEventListener('submit', (e) => {
    e.preventDefault();
    const q = searchInput.value.trim();
    if (!q) return;
    navigate(`#search/${encodeURIComponent(q)}`);
  });

  wireMobileDrawer();
  wireShortcuts();
  window.addEventListener('hashchange', onRouteChange);
}

function startWorkspace(session) {
  state.session = session;
  state.actor = getActor(session.project.id);
  clearSyncError();

  byId('entrance').hidden = true;
  byId('workspace').hidden = false;
  byId('project-name').textContent = session.project.name;
  byId('mobile-project').textContent = session.project.name;
  renderAccountButton();
  renderNav();
  startHeartbeat();
  if (sessionCapabilities(session).plugins) {
    // Settings lets the user retry discovery. Discussion stays available.
    projectPlugins().catch(() => {});
  }
  onRouteChange();
}

function wireSignIn() {
  const showBtn = byId('show-token');
  const tokenInput = byId('token');
  const errorEl = byId('sign-in-error');
  const form = byId('sign-in');

  const setReveal = (show) => {
    tokenInput.type = show ? 'text' : 'password';
    showBtn.setAttribute('aria-pressed', String(show));
    showBtn.setAttribute('aria-label', show ? 'Hide token' : 'Show token');
    showBtn.replaceChildren(icon(show ? 'hidden' : 'eye'));
  };
  setReveal(false);

  showBtn.addEventListener('click', () => {
    setReveal(tokenInput.type === 'password');
  });

  form.addEventListener('submit', async (e) => {
    e.preventDefault();
    errorEl.textContent = '';
    const cred = tokenInput.value.trim();
    if (!cred) {
      errorEl.textContent = 'Enter your sign-in code or token.';
      tokenInput.focus();
      return;
    }
    const submitBtn = form.querySelector('button[type="submit"]');
    if (submitBtn) submitBtn.disabled = true;
    try {
      const session = await login(cred);
      tokenInput.value = '';
      setReveal(false);
      startWorkspace(session);
    } catch (err) {
      errorEl.textContent = err?.message || 'Sign-in failed. Check your code or token.';
      tokenInput.focus();
    } finally {
      if (submitBtn) submitBtn.disabled = false;
    }
  });
}

export async function boot() {
  applyTheme(getTheme());
  hydrateIcons();
  byId('host').textContent = location.host;
  wireSignIn();
  wireWorkspaceControls();
  let draftsDirty = false;
  byId('modal').addEventListener('close', () => {
    if (!draftsDirty) return;
    draftsDirty = false;
    queueMicrotask(() => {
      if (state.session && state.listView === 'drafts') {
        renderDraftsView();
      }
    });
  });
  onDraftsChange(({projectID, actor}) => {
    if (!state.session || projectID !== state.session.project.id || actor !== state.actor) {
      return;
    }
    if (state.listView === 'drafts') {
      if (isModalOpen()) {
        draftsDirty = true;
        renderNav();
      } else {
        renderDraftsView();
      }
      return;
    }
    renderNav();
  });

  byId('loading').hidden = false;
  try {
    const session = await checkSession();
    byId('loading').hidden = true;
    if (session) {
      startWorkspace(session);
    } else {
      byId('sign-in').hidden = false;
      byId('token').focus();
    }
  } catch (err) {
    byId('loading').hidden = true;
    byId('sign-in').hidden = false;
    byId('sign-in-error').textContent = err?.message || 'Could not reach the server.';
  }
}

if (!globalThis.__ESPERANTO_NO_AUTO_BOOT__) {
  boot();
}
