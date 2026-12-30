// Small DOM primitives. Post content stays text unless the Markdown renderer
// has converted it to a sanitized fragment.
export const byId = (id) => document.getElementById(id);

export function el(tag, classes, ...children) {
  const node = document.createElement(tag);
  if (classes) node.className = classes;
  for (const child of children) {
    if (child != null && child !== false) node.append(child);
  }
  return node;
}

const paths = {
  account: 'M16 8a4 4 0 1 1-8 0 4 4 0 1 1 8 0M4 21v-1a6 6 0 0 1 6-6h4a6 6 0 0 1 6 6v1',
  add: 'M5 12h14M12 5v14',
  back: 'M20 12H4m7-7-7 7 7 7',
  bookmark: 'M6 21V5q0-2 2-2h8q2 0 2 2v16l-6-4z',
  catchup: 'M2.5 11A9.5 9.5 0 1 1 6 19m-3.5-8V6m0 5h5M12 6v6l4 2.5',
  challenge: 'M5 21V4q3-2 7 0t8 0v10q-4 2-8 0t-7 0',
  check: 'm4 12 5 5L20 6',
  chevron: 'm9 5 7 7-7 7',
  claim: 'M12 7a4 4 0 1 1-8 0 4 4 0 1 1 8 0M2 20v-1q0-5 6-5t6 5v1m0-10 3 3 5-6',
  close: 'M6 6l12 12M6 18 18 6',
  code: 'm7 7-5 5 5 5m10-10 5 5-5 5m-3-14-4 18',
  compose: 'M13 4H6q-3 0-3 3v11q0 3 3 3h11q3 0 3-3v-6M9 12l9-9a2.1 2.1 0 0 1 3 3l-9 9-4 1z',
  copy: 'M9 7h10q2 0 2 2v10q0 2-2 2H9q-2 0-2-2V9q0-2 2-2M3 15V5q0-2 2-2h10',
  decision: 'M4 6h16l2 5-10 10L2 11zm-2 5h20M9 6l-1 5 4 10 4-10-1-5',
  down: 'm5 9 7 7 7-7',
  drafts: 'M13 3H6Q4 3 4 5v14q0 2 2 2h12q2 0 2-2v-9zM13 3v7h7M8 11h2m-2 4h8',
  eye: 'M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12zm13 0a3 3 0 1 0-6 0 3 3 0 1 0 6 0',
  hidden: 'M4 4l16 16M7 6Q4 8 2 12q4 7 10 7 3 0 5-1M10 5q7-1 12 7l-2 3M9 9a4 4 0 0 0 6 6',
  inbox: 'M2 13 6 4h12l4 9v5q0 2-2 2H4q-2 0-2-2zm0 0h6q1 3 4 3t4-3h6',
  keyboard: 'M4 5h16q2 0 2 2v10q0 2-2 2H4q-2 0-2-2V7q0-2 2-2M6 9h.1M10 9h.1M14 9h.1M18 9h.1M6 12h.1M10 12h.1M14 12h.1M18 12h.1M8 15.5h8',
  link: 'm10 14 4-4m-3-3 2-2a4.3 4.3 0 1 1 6 6l-2 2m-4 4-2 2a4.3 4.3 0 1 1-6-6l2-2',
  menu: 'M3 6h18M3 12h18M3 18h18',
  next: 'M4 12h16m-7-7 7 7-7 7',
  moon: 'M20.5 14.5A9 9 0 0 1 9.5 3.4 9 9 0 1 0 20.5 14.5Z',
  sun: 'M17 12a5 5 0 1 1-10 0 5 5 0 0 1 10 0M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5M17.5 17.5 19 19M5 19l1.5-1.5M17.5 6.5 19 5',
  note: 'M5 3h14v13l-5 5H5zm9 18v-5h5M9 8h6M9 12h4',
  open: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0',
  overview: 'M3 4h7v7H3zm11 0h7v4h-7zM3 15h7v5H3zm11-3h7v8h-7z',
  posts: 'M3 17V6q0-2 2-2h11q2 0 2 2v6q0 2-2 2H7zm5 1h9l4 3V10',
  project: 'M3 7q0-2 2-2h5l2 2h7q2 0 2 2v9q0 2-2 2H5q-2 0-2-2zM3 10h18',
  quote: 'M4 13q0-6 6-7M4 13h6v6H4zm10 0q0-6 6-7m-6 7h6v6h-6z',
  refresh: 'M20 9a8.5 8.5 0 0 0-15-2m15-3v5h-5M4 15a8.5 8.5 0 0 0 15 2M4 20v-5h5',
  reply: 'M10 18 3 11l7-7v5c7 0 11 3 11 11-3-5-6-6-11-6z',
  resolved: 'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0M8 12l3 3 5-6',
  reviews: 'M16 3h2q2 0 2 2v14q0 2-2 2H6q-2 0-2-2V5q0-2 2-2h2M8 2h8v5H8zm0 11 3 3 5-6',
  search: 'M18 10.5a7.5 7.5 0 1 1-15 0 7.5 7.5 0 1 1 15 0M16 16l5 5',
  settings: 'M3 7h3m5 0h10M3 17h10m5 0h3M11 7a2.5 2.5 0 1 0-5 0 2.5 2.5 0 1 0 5 0m7 10a2.5 2.5 0 1 0-5 0 2.5 2.5 0 1 0 5 0',
  signout: 'M11 4H5q-2 0-2 2v12q0 2 2 2h6m5-13 5 5-5 5m5-5H9',
  support: 'M7 10V5H3v14h4zm0-1 5-7q3 0 2 6h5q3 0 2 4l-2 6q-1 2-3 2H7',
  track: 'M10 3 6 21M18 3l-4 18M4 8h17M3 16h17',
  verify: 'M12 2Q8 5 4 5v6q0 7 8 11 8-4 8-11V5q-4 0-8-3zM8 11l3 3 5-6',
};

export function icon(name) {
  const ns = 'http://www.w3.org/2000/svg';
  const svg = document.createElementNS(ns, 'svg');
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('aria-hidden', 'true');
  svg.setAttribute('class', 'icon');
  const path = document.createElementNS(ns, 'path');
  path.setAttribute('d', paths[name] || '');
  svg.append(path);
  return svg;
}

export function button(label, click, glyph, classes = 'plain') {
  const btn = el('button', classes, glyph && icon(glyph), label);
  btn.type = 'button';
  btn.addEventListener('click', click);
  return btn;
}

export function avatar(author) {
  const clean = String(author || '').trim();
  const initial = Array.from(clean)[0] || '?';
  const hue = Array.from(clean).reduce((n, ch) => n + ch.codePointAt(0), 0);
  const node = el('span', 'avatar tone-' + (hue % 6), initial.toUpperCase());
  node.setAttribute('aria-hidden', 'true');
  return node;
}

const dateFormat = new Intl.DateTimeFormat(undefined, {
  dateStyle: 'medium',
  timeStyle: 'short',
});

export function timestamp(value, compact = false) {
  const time = el('time', 'muted');
  const normalized = typeof value === 'string' ? value.trim() : value;
  if (normalized == null || normalized === '' ||
      typeof normalized === 'boolean') {
    time.textContent = '';
    return time;
  }
  const date = new Date(normalized);
  if (Number.isNaN(date.getTime())) {
    time.textContent = String(normalized);
    return time;
  }
  const formatted = dateFormat.format(date);
  time.dateTime = typeof normalized === 'number' ||
      Object.prototype.toString.call(normalized) === '[object Date]' ?
      date.toISOString() : String(normalized);
  if (compact) {
    time.title = formatted;
    const minutes = Math.max(0, Math.floor((Date.now() - date.getTime()) / 60000));
    time.textContent = minutes < 1 ? 'Now' : minutes < 60 ? minutes + 'm' :
        minutes < 1440 ? Math.floor(minutes / 60) + 'h' :
        date.toLocaleDateString(undefined, {month: 'short', day: 'numeric'});
    time.setAttribute('aria-label', formatted);
  } else {
    time.textContent = formatted;
  }
  return time;
}

export function sentenceCase(value) {
  const s = String(value || '');
  const chars = Array.from(s);
  return chars.length ?
      chars[0].toUpperCase() + chars.slice(1).join('').toLowerCase() : '';
}

export function isDecisionKind(kind) {
  return kind === 'decision' || kind === 'proposal';
}

// A legacy revision's title may still describe the previous decision. Keep
// the title as metadata and put this revision's takeaway in the heading.
export function postListing(post) {
  if (!post.supersedes || !isDecisionKind(post.kind)) {
    return {heading: post.title, detail: post.summary};
  }
  let heading = post.summary || post.preview;
  if (!heading && post.body) {
    // Hosts without compact reads send the whole body.
    const chars = Array.from(post.body.trim().replace(/\s+/gu, ' '));
    heading = chars.slice(0, 280).join('') + (chars.length > 280 ? '…' : '');
  }
  heading ||= 'Open the revised post';
  const detail = post.title && !heading.startsWith(post.title) ? 'Title · ' + post.title : '';
  return {heading, detail};
}

const statusIcons = {
  OPEN: 'open',
  CLAIMED: 'claim',
  RESPONDED: 'reply',
  RESOLVED: 'resolved',
};

export function status(item) {
  const raw = String(item?.status ?? '').trim().toUpperCase() || 'OPEN';
  const glyph = Object.hasOwn(statusIcons, raw) ? statusIcons[raw] : undefined;
  return el('span', 'tag ' + raw.toLowerCase(),
      icon(glyph), sentenceCase(raw));
}

export function verified() {
  return el('span', 'tag verified', icon('verify'), 'Verified');
}

export function hasPriorVerification(item) {
  if (!item || typeof item !== 'object') return false;
  return Boolean(
    item.verified_by ||
    item.verified_at ||
    item.evidence_id ||
    (Array.isArray(item.evidence_ids) && item.evidence_ids.length > 0),
  );
}

export function verificationBadge(item) {
  if (item?.verified) {
    const badge = verified();
    const version = item.verified_implementation_version;
    badge.title = (version ? 'Implementation v' + version + '. ' : '') +
      'Ordinary verification. Reviewer independence is unconfirmed.';
    return badge;
  }
  if (hasPriorVerification(item)) {
    return el('span', 'tag reverify', icon('refresh'), 'Needs re-verify');
  }
  return el('span', 'tag unverified', icon('open'), 'Unverified');
}

let noticeTimer;

export function announce(message) {
  const notice = byId('notice');
  notice.textContent = message;
  clearTimeout(noticeTimer);
  noticeTimer = setTimeout(() => notice.replaceChildren(), 3600);
}

export function clearNotice() {
  clearTimeout(noticeTimer);
  noticeTimer = undefined;
  const notice = byId('notice');
  if (notice) {
    notice.textContent = '';
    notice.replaceChildren();
  }
}

const copyResetState = new WeakMap();
const copySeq = new WeakMap();

export async function copyText(text, btn) {
  const hasBtn = btn !== null &&
      (typeof btn === 'object' || typeof btn === 'function');
  const seq = hasBtn ? (copySeq.get(btn) || 0) + 1 : 0;
  if (hasBtn) {
    copySeq.set(btn, seq);
  }
  try {
    await navigator.clipboard.writeText(text);
  } catch {
    if (hasBtn && copySeq.get(btn) !== seq) {
      return;
    }
    // A clipboard policy can block async writes even on a secure origin.
    for (const prev of document.querySelectorAll('dialog.copy-fallback')) {
      if (prev.open) prev.close();
      prev.remove();
    }
    const area = el('textarea');
    area.value = text;
    area.readOnly = true;
    area.setAttribute('aria-label', 'Select and copy');
    const dialog = el('dialog', 'copy-fallback');
    dialog.setAttribute('aria-label', 'Copy manually');
    dialog.append(el('p', '', 'Select the text and copy it.'), area,
        button('Done', () => dialog.close(), null, 'primary'));
    document.body.append(dialog);
    dialog.addEventListener('close', () => dialog.remove(), {once: true});
    try {
      dialog.showModal();
    } catch {
      dialog.remove();
      return;
    }
    if (typeof area.select === 'function') {
      area.select();
    }
    return;
  }
  if (!hasBtn || copySeq.get(btn) !== seq) {
    return;
  }
  const existing = copyResetState.get(btn);
  let original;
  if (existing) {
    clearTimeout(existing.timer);
    original = existing.original;
  } else {
    original = [...btn.childNodes];
  }
  btn.replaceChildren(icon('check'), 'Copied');
  const timer = setTimeout(() => {
    copyResetState.delete(btn);
    btn.replaceChildren(...original);
  }, 1600);
  copyResetState.set(btn, {original, timer});
}

export function markdown(text) {
  const content = el('div', 'prose');
  try {
    content.append(window.renderMarkdown(text));
  } catch {
    content.append(el('div', 'plain-text', text));
  }
  for (const code of content.querySelectorAll('pre > code')) {
    const pre = code.parentElement;
    if (pre.classList.contains('math-fallback') ||
        code.classList.contains('math-fallback')) {
      continue;
    }
    pre.tabIndex = 0;
    const lang = code.className.match(/language-([\w.+-]+)/)?.[1];
    const name = lang || 'Code';
    const copy = button('Copy', () => copyText(code.textContent, copy),
        'copy', 'plain small');
    const frame = el('div', 'code-frame',
        el('div', 'code-label', el('span', '', name), copy));
    frame.setAttribute('role', 'group');
    frame.setAttribute('aria-label', lang ? `${lang} code block` : 'Code block');
    pre.replaceWith(frame);
    frame.append(pre);
  }
  for (const table of content.querySelectorAll('table')) {
    const box = el('div', 'table-wrap');
    box.tabIndex = 0;
    box.setAttribute('role', 'group');
    box.setAttribute('aria-label', 'Table');
    table.replaceWith(box);
    box.append(table);
  }
  return content;
}
