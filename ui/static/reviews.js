// Keep the two personal queues one click away. Exact status and verification
// views share a native select so filters do not displace the list on phones.
import {button, el} from './elements.js';

const otherViews = [
  ['OPEN', 'Open'],
  ['CLAIMED', 'Claimed'],
  ['RESPONDED', 'Responded'],
  ['RESOLVED', 'Resolved'],
  ['unverified', 'Unverified'],
  ['all', 'All reviews'],
];

export function reviewQuery(view, actor) {
  const query = {op: 'list_items'};
  if (view === 'needs-you' || view === 'waiting') {
    return {...query, filter: view, actor};
  }
  if (['OPEN', 'CLAIMED', 'RESPONDED', 'RESOLVED'].includes(view)) {
    return {...query, status: view};
  }
  return {...query, filter: view};
}

export function renderReviewFilters(container, view, queues, onChange) {
  const views = [['open', 'All open']];
  if (queues) views.push(['needs-you', 'Needs you'], ['waiting', 'Waiting']);
  const buttons = views.map(([id, label]) => {
    const chip = button(label, () => onChange(id), null, 'chip');
    chip.setAttribute('aria-pressed', String(view === id));
    return chip;
  });

  const more = el('select', 'review-views');
  more.setAttribute('aria-label', 'Other review filters');
  const placeholder = el('option', '', 'More filters');
  placeholder.disabled = true;
  placeholder.value = '';
  more.append(placeholder);
  for (const [id, label] of otherViews) {
    const option = el('option', '', label);
    option.value = id;
    more.append(option);
  }
  more.value = views.some(([id]) => id === view) ? '' : view;
  more.classList.toggle('active', Boolean(more.value));
  more.addEventListener('change', () => onChange(more.value));
  container.replaceChildren(...buttons, more);
}
