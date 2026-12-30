import {button, el, markdown} from './elements.js';
import {openBaselines} from './baselines.js';
import {openLedger} from './ledger.js';
import {actions, facts, field, pager, pluginPanel} from './plugin-panel.js';
import {openProfile} from './profile.js';

const refID = (r) => r.id + '@v' + r.version;
const stamp = (r) => [r.actor, r.time].filter(Boolean).join(' · ');
const link = (label, open) => button(label, open, null, 'plain');
const add = (label, open) => button(label, open, 'add', 'primary small');
const back = (label, open) => button(label, open, 'back', 'plain small');

function filters(fields, values, apply) {
  const form = el('form', 'plugin-actions');
  const submit = el('button', 'subtle', 'Search');
  submit.type = 'submit';
  form.append(...fields.map(([key, label, type]) => field(key, label, type, values[key])), submit);
  form.addEventListener('submit', (event) => {
    event.preventDefault();
    apply(Object.fromEntries(new FormData(form)));
  });
  return form;
}

function attachImport(form, failure) {
  const upload = el('input');
  upload.type = 'file';
  upload.accept = '.md,.markdown,.txt,text/markdown,text/plain';
  const label = el('label', 'field', 'Import Markdown (optional, up to 256 KiB)', upload);
  form.prepend(label);
  // If the user replaces an import, follow the new file name only in
  // fields that still contain an automatically supplied default.
  const defaults = ['title', 'sources'].map((name) => form.elements.namedItem(name));
  const automatic = new Set();
  for (const input of defaults) input.addEventListener('input', () => automatic.delete(input));
  let generation = 0;
  upload.addEventListener('change', async () => {
    const current = ++generation;
    const file = upload.files[0];
    const submit = form.querySelector('button[type="submit"]');
    submit.disabled = Boolean(file);
    if (!file) return;
    try {
      if (file.size > 256 * 1024) throw new Error('Choose a file up to 256 KiB.');
      const body = new TextDecoder('utf-8', {fatal: true}).decode(await file.arrayBuffer());
      if (!form.isConnected || current !== generation || upload.files[0] !== file) return;
      form.elements.namedItem('body').value = body;
      for (const input of defaults) {
        if (input.value && !automatic.has(input)) continue;
        input.value = file.name;
        automatic.add(input);
      }
    } catch (err) {
      if (form.isConnected && current === generation) failure(err);
    } finally {
      if (current === generation) submit.disabled = false;
    }
  });
}

export function openResearch(options) {
  const panel = pluginPanel({...options, name: 'research', title: 'Research Enhancement'});
  const {show, load, edit, post} = panel;
  let track = options.sourcePost?.track || options.track || '';
  const names = (options.tracks || []).map((t) => typeof t === 'string' ? t : t.name);
  const tracks = [...new Set([...names, track].filter(Boolean))];
  const limit = 10;
  const sections = [
    ['ref', 'Reference Library', 'bookmark'],
    ['baseline', 'Baselines', 'decision'],
    ['ledger', 'Ledger', 'reviews'],
    ['profile', 'Track profile', 'track'],
  ];

  function tabs(active = 'ref', selected = track) {
    track = selected;
    return actions(...sections.map(([key, label, glyph]) => {
      const tab = button(label, () => open(key), glyph, active === key ? 'primary small' : 'subtle small');
      tab.setAttribute('aria-pressed', String(active === key));
      return tab;
    }));
  }

  function open(section, sourcePost) {
    const view = {...panel, tabs, filters, track, tracks, limit, stamp, link, add, back, card: detail};
    switch (section) {
      case 'baseline':
        openBaselines(view);
        break;
      case 'ledger':
        openLedger(view, sourcePost);
        break;
      case 'profile':
        openProfile(view);
        break;
      default:
        library();
    }
  }

  function library(query = {}, offset = 0) {
    const reload = () => library(query, offset);
    load('ref.list', {...query, limit, offset}, (page) => {
      show(tabs(), actions(el('h3', '', 'Reference Library'), add('New card', () => editCard({}, reload)),
          button('Citations by track', () => used({track}), null, 'subtle small')),
          filters([['topic', 'Topic'], ['query', 'Keyword']], query, library),
          ...page.entries.map((card) => el('article', 'plugin-entry',
              el('span', 'muted small', [refID(card), card.topic].filter(Boolean).join(' · ')),
              link(card.title, () => detail(card.id, reload)), card.summary && el('p', '', card.summary))),
          pager(page, (n) => library(query, n)));
    });
  }

  function used(query, offset = 0) {
    load('ref.used', {...query, offset, limit}, (page) => {
      show(tabs(), el('h3', '', 'Citations by track'), filters([['track', 'Track']], query, used),
          ...page.entries.map((c) => actions(post(c.post_id, c.post_id + ' · ' + c.track),
              link(refID(c) + ' · ' + c.title, () => detail(refID(c), () => used(query, offset))))),
          pager(page, (n) => used(query, n)));
    }, library);
  }

  function history(id, previous, offset = 0) {
    load('ref.history', {id, limit, offset}, (page) => {
      show(back('Back to card', previous), el('h3', '', id + ' history'),
          ...page.entries.map((c) => el('article', 'plugin-entry',
              el('span', 'muted small', stamp(c)),
              link(refID(c) + ' · ' + c.title, () => detail(refID(c), () => history(id, previous, offset))))),
          pager(page, (n) => history(id, previous, n)));
    }, previous);
  }

  function detail(id, previous = () => library(), offset = 0) {
    const reload = () => detail(id, previous, offset);
    load('ref.show', {id, offset, limit}, ({card, current_version: current, backlinks}) => {
      show(actions(back('Back', previous),
          button('History', () => history(card.id, reload), 'catchup', 'subtle small'),
          current === card.version ?
            button('Revise card', () => editCard(card, reload), 'compose', 'subtle small') :
            button('Updated · View v' + current, () => detail(card.id, reload), 'next', 'subtle small')),
          el('p', 'muted small', refID(card) + ' · ' + stamp(card)), el('h3', '', card.title),
          facts(card, [['topic', 'Topic'], ['summary', 'Summary'], ['sources', 'Sources'],
            ['conditions', 'Conditions'], ['limitations', 'Limitations'], ['external', 'External file'],
            ['availability', 'Last known availability'], ['checked_at', 'Checked at']]),
          current === card.version && card.external &&
            actions(button('Report file availability', () => reportFile(card, reload), 'check', 'subtle small')),
          card.body && markdown(card.body),
          el('h4', '', id.includes('@') ? 'Posts citing this revision' : 'Posts citing this card'),
          actions(...backlinks.entries.map((c) => post(c.post_id,
              c.post_id + ' · ' + c.track + ' · v' + c.version))),
          pager(backlinks, (n) => detail(id, previous, n)));
    }, previous);
  }

  function reportFile(card, previous) {
    edit({heading: 'Report file availability · ' + refID(card), action: 'ref.check',
      description: 'Record your own check of “' + card.external +
        '”. This saves a new revision. The file stays closed and no contents are uploaded.',
      fields: [['availability', 'Last known availability', ['', 'available', 'unavailable']]],
      before: (form) => {
        const select = form.querySelector('select');
        select.required = true;
        select.querySelector('option').textContent = 'Choose availability';
      },
      prepare: ({availability}) => ({
        id: card.id, expected_version: card.version, external: card.external, availability,
      }),
      save: 'Save availability', back: previous, done: (result) => detail(result.id)});
  }

  function editCard(card, previous) {
    edit({heading: card.id ? 'Revise ' + refID(card) : 'New reference card',
      action: card.id ? 'ref.revise' : 'ref.add',
      values: {...card, sources: card.sources?.join('\n')}, save: 'Save card', back: previous,
      fields: [['title', 'Title'], ['topic', 'Topic'], ['sources', 'Sources (one per line)', 'area'],
        ['summary', 'Summary', 'area'], ['conditions', 'Conditions', 'area'],
        ['limitations', 'Limitations', 'area'], ['external', 'External file name (optional)'],
        ['body', 'Body (Markdown)', 'area']],
      before: card.id ? null : attachImport,
      prepare: (fields) => ({...fields,
        sources: fields.sources.split('\n').map((s) => s.trim()).filter(Boolean),
        id: card.id, expected_version: card.version}),
      done: (result) => detail(result.id)});
  }

  if (options.card) detail(options.card);
  else if (options.sourcePost) open('ledger', options.sourcePost);
  else open(options.section);
}
