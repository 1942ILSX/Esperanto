// Browser preferences and public connection details. The server owns the session
// capabilities. Changing the author here never edits the CLI profile.
import {sessionCapabilities} from './api.js';
import {announce, button, copyText, el, icon} from './elements.js';

const THEMES = new Map([['system', 'System'], ['light', 'Light'], ['dark', 'Dark']]);

function connectionRow(label, value) {
  const copy = button('Copy', () => copyText(value, copy), 'copy', 'plain small');
  copy.setAttribute('aria-label', 'Copy ' + label);
  return el('div', 'connection-row',
      el('dt', '', label), el('dd', '', el('code', '', value), copy));
}

function connectionInfo({project, ephemeral}) {
  const mode = ephemeral ? 'Local ephemeral UI' : 'Persistent server';
  return el('div', 'connection',
      el('div', 'connection-heading', icon('project'),
          el('strong', '', project.name), el('span', '', mode)),
      el('dl', '', connectionRow('Project ID', project.id), connectionRow('Origin', location.origin)));
}

function appearance(theme, onThemeChange) {
  const group = el('div', 'theme-options');
  group.setAttribute('role', 'group');
  group.setAttribute('aria-labelledby', 'appearance-label');
  const label = el('span', 'field-label', 'Appearance');
  label.id = 'appearance-label';
  const hint = el('p', 'field-hint');
  hint.setAttribute('role', 'status');
  const options = new Map();
  function select(current) {
    for (const [value, btn] of options) {
      btn.setAttribute('aria-pressed', String(value === current));
    }
  }
  for (const [value, name] of THEMES) {
    const btn = button('', () => {
      select(value);
      const saved = onThemeChange?.(value);
      hint.textContent = saved === false ? 'Storage unavailable. Theme applies to this page only.' : '';
    }, null, 'theme-choice');
    const swatch = el('span', 'theme-swatch');
    swatch.dataset.sample = value;
    swatch.setAttribute('aria-hidden', 'true');
    btn.append(swatch, el('span', 'theme-name', name, icon('check')));
    options.set(value, btn);
    group.append(btn);
  }
  select(THEMES.has(theme) ? theme : 'system');
  return el('div', 'field', label, group, hint);
}

function quitControls(onQuitUI, close) {
  const hint = el('p', 'field-hint');
  hint.setAttribute('role', 'status');
  let armed = false;
  const quit = button('Quit local UI server', () => {
    if (!armed) {
      armed = true;
      quit.textContent = 'Confirm quit local UI server';
      hint.textContent = 'This stops the local server for every connected tab.';
      return;
    }
    close();
    onQuitUI();
  }, null, 'plain danger');
  return el('div', 'settings-quit', quit, hint);
}

function pluginSettings(load) {
  const list = el('div', 'field-hint', 'Loading plugins…');
  const message = el('p', 'error');
  message.setAttribute('role', 'alert');
  async function refresh(change) {
    message.textContent = '';
    try {
      const plugins = await load(change);
      list.replaceChildren();
      if (!plugins.length) list.textContent = 'No plugins installed on this host.';
      for (const plugin of plugins) {
        const action = plugin.enabled ? 'Disable' : 'Enable';
        const toggle = button(action, async () => {
          toggle.disabled = true;
          await refresh({name: plugin.name, version: plugin.protocol, action: action.toLowerCase()});
          toggle.disabled = false;
        }, null, 'subtle small');
        toggle.setAttribute('aria-label', action + ' ' + plugin.title);
        toggle.disabled = !plugin.available && !plugin.enabled;
        list.append(el('div', 'inline-field',
            el('span', '', plugin.title, plugin.available ? '' : ' (unavailable)'), toggle));
      }
    } catch (err) {
      if (!change) list.replaceChildren(button('Retry', () => refresh(), null, 'subtle small'));
      message.textContent = err.message;
    }
  }
  refresh();
  return el('div', 'field', el('span', 'field-label', 'Project plugins'), list,
      el('p', 'field-hint', 'Changes apply to everyone on this project. Disabling keeps the records.'), message);
}

export function settingsPanel({
  session, actor, theme, projectPlugins, onActorChange, onThemeChange, onSignOut, onQuitUI,
}, close) {
  const form = el('form', 'modal-form settings');
  form.noValidate = true;

  const input = el('input');
  input.type = 'text';
  input.autocomplete = 'off';
  input.spellcheck = false;
  input.value = actor || 'human';
  input.placeholder = 'human';
  input.id = 'settings-author';
  const label = el('label', '', 'Browser author name');
  label.htmlFor = input.id;
  const hint = el('p', 'field-hint',
      'Selects this project’s drafts and Catchup cursor. CLI settings and permissions stay the same.');
  hint.id = 'author-hint';
  input.setAttribute('aria-describedby', hint.id);
  const save = el('button', 'primary', 'Save author name');
  save.type = 'submit';
  const saveActor = (event) => {
    event.preventDefault();
    const next = input.value.trim() || 'human';
    const saved = onActorChange?.(next);
    announce(saved === false ? 'Author changed for this page only.' : 'Author name set to ' + next + '.');
    close();
  };
  form.addEventListener('submit', saveActor);
  save.addEventListener('click', saveActor);

  form.append(connectionInfo(session),
      el('div', 'field', label, el('div', 'inline-field', input, save), hint),
      appearance(theme, onThemeChange));
  if (sessionCapabilities(session).plugins && projectPlugins) form.append(pluginSettings(projectPlugins));
  if (sessionCapabilities(session).can_quit && typeof onQuitUI === 'function') {
    form.append(quitControls(onQuitUI, close));
  }
  const signOut = button('Sign out', () => {
    close();
    onSignOut?.();
  }, 'signout', 'plain');
  return {
    title: 'Project & author settings',
    body: form,
    foot: el('div', 'foot-actions settings-actions', signOut, button('Done', close, null, 'subtle')),
  };
}
