import {button, el, markdown} from './elements.js';
import {actions, facts, field, pager, pluginPanel} from './plugin-panel.js';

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
  upload.addEventListener('change', async () => {
    const file = upload.files[0];
    if (!file) return;
    const submit = form.querySelector('button[type="submit"]');
    submit.disabled = true;
    try {
      if (file.size > 256 * 1024) throw new Error('Choose a file up to 256 KiB.');
      const body = new TextDecoder('utf-8', {fatal: true}).decode(await file.arrayBuffer());
      if (upload.files[0] !== file) return;
      form.elements.namedItem('body').value = body;
      form.elements.namedItem('title').value ||= file.name;
      form.elements.namedItem('sources').value ||= file.name;
    } catch (err) {
      failure(err);
    } finally {
      if (upload.files[0] === file) submit.disabled = false;
    }
  });
}

export function openResearch(options) {
  const {show, load, edit, post} = pluginPanel({...options, name: 'research', title: 'Research Enhancement'});
  const track = options.track || '';
  const limit = 10;
  const tabs = () => actions(button('Reference Library', () => library(), 'bookmark', 'subtle small'));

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
            ['availability', 'Last known'], ['checked_at', 'Checked at']]),
          card.body && markdown(card.body),
          el('h4', '', id.includes('@') ? 'Posts citing this revision' : 'Posts citing this card'),
          actions(...backlinks.entries.map((c) => post(c.post_id,
              c.post_id + ' · ' + c.track + ' · v' + c.version))),
          pager(backlinks, (n) => detail(id, previous, n)));
    }, previous);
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
  else library();
}
