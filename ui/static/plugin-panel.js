// Plugin panels are trusted bundled components. Hosts supply data only.
import {execute, newRequestID} from './api.js';
import {button, el} from './elements.js';
import {closeModal, showModalContent} from './modals.js';

export const actions = (...nodes) => el('div', 'plugin-actions', ...nodes);

export function field(name, label, type = 'text', value = '') {
  const select = Array.isArray(type);
  const input = el(select ? 'select' : type === 'area' ? 'textarea' : 'input');
  if (select) {
    for (const choice of type) {
      const option = el('option', '', choice || 'All');
      option.value = choice;
      input.append(option);
    }
  } else if (type === 'area') {
    input.rows = name === 'body' ? 8 : 3;
  } else {
    input.type = type;
  }
  input.name = name;
  input.autocomplete = 'off';
  input.value = value ?? '';
  return el('label', 'field', label, input);
}

export function facts(obj, fields) {
  const list = el('dl', 'plugin-facts');
  for (const [key, label] of fields) {
    const value = obj[key];
    if (value == null || value === '') continue;
    list.append(el('dt', 'muted', label),
        el('dd', '', Array.isArray(value) ? value.join('\n') : String(value)));
  }
  return list;
}

export function pager(page, go, limit = 10) {
  const count = page.entries.length;
  const position = count ? (page.offset + 1) + '–' + (page.offset + count) + ' of ' + page.total :
    page.total ? 'No more results' : 'No records yet';
  return actions(
      page.offset > 0 && button('Previous', () => go(Math.max(0, page.offset - limit)), 'back', 'subtle small'),
      el('span', 'muted small', position),
      page.more && button('Next', () => go(page.offset + count), 'next', 'subtle small'));
}

export function pluginPanel({name, title, actor, signal, onChange, onPost, onAuthError}) {
  const body = el('div', 'plugin-panel');
  const error = el('p', 'error modal-error');
  error.setAttribute('role', 'alert');
  let generation = 0;
  let closed = false;
  showModalContent({title, body: el('div', 'modal-form', body, error), wide: true,
    cleanup: () => { closed = true; }});

  function show(...content) {
    if (closed || signal?.aborted) return;
    generation++;
    error.textContent = '';
    body.replaceChildren(...content.filter(Boolean));
    body.parentElement.parentElement.scrollTop = 0;
    const heading = body.querySelector('h3');
    if (heading) {
      heading.tabIndex = -1;
      heading.focus({preventScroll: true});
    }
  }

  function failure(err) {
    if (closed || signal?.aborted) return;
    if (err.status === 401 && onAuthError) return onAuthError(err);
    error.textContent = err.message + (err.currentVersion ? ' · Current v' + err.currentVersion : '') +
        (err.requestID ? ' · Request ID ' + err.requestID : '');
    error.scrollIntoView?.({block: 'nearest'});
  }

  async function call(op, action, input, requestID) {
    const result = await execute({op, actor, request_id: requestID,
      plugin: {name, version: 1, action, input}}, {signal});
    if (result.extensions?.[name] == null) throw new Error('Missing plugin result. Check the project host.');
    return result.extensions[name];
  }

  async function load(action, input, render, back) {
    show(el('p', 'muted', 'Loading…'));
    const current = generation;
    try {
      const data = await call('plugin_read', action, input);
      if (!closed && !signal?.aborted && current === generation) render(data);
    } catch (err) {
      if (current !== generation) return;
      show(actions(back && button('Back', back, 'back'),
          button('Retry', () => load(action, input, render, back), 'refresh', 'subtle')));
      failure(err);
    }
  }

  function edit({heading, action, fields, values = {}, description, before, prepare, save, done, back}) {
    const form = el('form', 'modal-form');
    const submit = el('button', 'primary', save);
    submit.type = 'submit';
    const cancel = button('Cancel', back, null, 'subtle');
    form.append(...fields.map(([key, label, type]) => field(key, label, type, values[key])));
    if (before) before(form, failure);
    form.append(actions(submit, cancel));
    show(el('h3', '', heading), description && el('p', 'muted small', description), form);
    const current = generation;
    let lastPayload;
    let requestID;
    form.addEventListener('submit', async (event) => {
      event.preventDefault();
      if (submit.disabled) return;
      error.textContent = '';
      const input = Object.fromEntries(new FormData(form));
      const controls = Array.from(form.elements).filter((control) => !control.disabled);
      for (const control of controls) control.disabled = true;
      try {
        const payload = prepare ? prepare(input) : input;
        const serialized = JSON.stringify(payload);
        if (serialized !== lastPayload) {
          requestID = newRequestID();
          lastPayload = serialized;
        }
        const result = await call('plugin_write', action, payload, requestID);
        if (signal?.aborted) return;
        onChange?.();
        if (!closed && current === generation) done(result);
      } catch (err) {
        if (current === generation) failure(err);
      } finally {
        for (const control of controls) control.disabled = false;
      }
    });
  }

  function post(id, label = id) {
    return button(label, () => {
      closeModal();
      onPost(id);
    }, 'posts', 'subtle small');
  }

  return {show, load, edit, post};
}
