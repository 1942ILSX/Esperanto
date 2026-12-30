// Fetch neighbors independently so browsing replies never resets the post,
// the Markdown selection, or the reader's scroll position.
import {button, el, postListing, sentenceCase, timestamp} from './elements.js';
import {pageControls} from './pages.js';

function threadRow(post, navigate) {
  const relationStyle = post.relation === 'challenges' ? 'challenge' : 'subtle';
  const meta = el('div', 'thread-meta',
      el('span', 'mono small', post.id),
      el('span', 'tag kind', sentenceCase(post.kind || 'note')),
      post.supersedes ? el('span', 'tag version', `v${post.version} · supersedes ${post.supersedes}`) :
        post.relation && el('span', 'tag ' + relationStyle, post.relation),
      post.superseded_by && el('span', 'tag superseded', 'Superseded'),
      el('span', 'muted small', post.author || ''),
      timestamp(post.created_at, true));
  const row = button('', () => navigate('#post/' + post.id), null, 'thread-card plain');
  const {heading, detail} = postListing(post);
  row.append(meta, el('div', 'thread-title', heading));
  if (detail) row.append(el('div', 'thread-summary muted ellipsis', detail));
  return row;
}

export function threadSection(data, actions) {
  const heading = el('h2', '', 'Thread');
  const content = el('div', 'thread-list');
  const notice = el('div', 'thread-notice');
  notice.setAttribute('role', 'status');
  let history = data.historyLoaded;
  let busy = false;
  const toggle = button('', () => {
    if (busy) return;
    history = actions.onToggleHistory();
    content.replaceChildren();
    heading.textContent = 'Thread';
    renderToggle();
    load();
  }, 'catchup', 'plain small');
  const label = el('span');
  toggle.append(label);
  function renderToggle() {
    label.textContent = history ? 'Showing full history' : 'Show full history';
    toggle.setAttribute('aria-pressed', String(Boolean(history)));
    toggle.classList.toggle('active', Boolean(history));
  }
  renderToggle();
  const section = el('section', 'detail-section',
      el('div', 'section-head', heading,
          el('div', 'section-actions', toggle,
              button('Reply', () => actions.onReply(data.post), 'reply', 'subtle small'))),
      notice, content);

  async function load(position, moveFocus = false) {
    if (busy) return;
    busy = true;
    toggle.setAttribute('aria-disabled', 'true');
    notice.textContent = 'Loading thread…';
    content.setAttribute('aria-busy', 'true');
    try {
      const page = await actions.readThread(history, position);
      if (!page) return;
      const posts = page.records.filter((p) => p.id !== data.post.id);
      const total = page.result.total ?? posts.length;
      heading.textContent = 'Thread (' + total + ')';
      notice.textContent = '';
      content.replaceChildren(...posts.map((p) => threadRow(p, actions.navigate)));
      if (!posts.length) {
        content.append(el('p', 'muted', 'No linked replies or neighboring posts yet.'));
      }
      if (data.threadPages) {
        const pager = pageControls(page, (pos) => load(pos, true), 'Thread pages');
        if (pager) content.append(pager);
      } else if (page.result.more) {
        notice.textContent = 'Showing ' + posts.length + ' nearby posts. This server has no thread paging.';
      }
      if (moveFocus) {
        content.querySelector('.thread-card')?.focus({preventScroll: true});
        section.scrollIntoView?.({block: 'start'});
      }
    } catch (err) {
      const retry = button('Retry thread', () => load(position, true), 'refresh', 'subtle small');
      notice.replaceChildren(el('span', '', err?.message || 'Could not load this thread.'), retry);
    } finally {
      busy = false;
      toggle.removeAttribute('aria-disabled');
      content.removeAttribute('aria-busy');
    }
  }
  load();
  return section;
}
