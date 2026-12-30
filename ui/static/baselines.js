// A Baseline is immutable. A selection is a separate, versioned choice for a
// particular scope. Never infer a choice by ordering results or timestamps.
import {button, el} from './elements.js';
import {actions, facts, field, pager} from './plugin-panel.js';

const fields = [
  ['revision', 'Version'],
  ['digest', 'Artifact digest'],
  ['protocol', 'Evaluation protocol'],
  ['dataset', 'Dataset / panel'],
  ['result', 'Result'],
];

function selectionLabel(selection) {
  if (selection.scope === 'release') return 'Official release';
  if (selection.scope === 'default') return 'Project research default';
  return 'Research baseline · ' + selection.track;
}

function sourceLabel(source) {
  switch (source) {
    case 'release': return 'Official release';
    case 'default': return 'Project default';
    case 'track': return 'Track override';
    default: return 'Unassigned';
  }
}

function scopeOf(selection) {
  return selection.scope === 'track' ?
    {scope: 'track', track: selection.track} : {scope: selection.scope};
}

function caption(record) {
  return record.id + ' · ' + record.title;
}

export function openBaselines(view) {
  const {show, load, edit, post, tabs, filters, tracks, limit, stamp, link, add, back} = view;

  function chooser(track) {
    const form = el('form', 'plugin-actions');
    const control = field('track', 'View research baseline for', tracks.length ? ['', ...tracks] : 'text', track);
    const select = control.querySelector('select');
    if (select) select.querySelector('option').textContent = 'Project default';
    else control.querySelector('input').placeholder = 'Leave blank for project default';
    const apply = el('button', 'subtle', 'View');
    apply.type = 'submit';
    form.append(control, apply);
    form.addEventListener('submit', (event) => {
      event.preventDefault();
      overview(new FormData(form).get('track').trim());
    });
    return form;
  }

  function overview(track) {
    const reload = () => overview(track);
    load('baseline.show', {track}, ({release, research}) => {
      show(tabs('baseline', track),
          actions(el('h3', '', 'Baselines'), add('New baseline', () => create(reload)),
              button('All records', () => records(null, reload), 'search', 'subtle small')),
          chooser(track), slot(release, reload), slot(research, reload));
    }, () => overview(''));
  }

  function slot(selection, reload) {
    const record = selection.baseline;
    const label = selectionLabel(selection);
    const summary = el('article', 'plugin-entry',
        el('h4', '', label),
        el('span', 'muted small', selection.inherited ? 'Inherited from project default' :
          sourceLabel(selection.source)),
        record ? link(caption(record), () => detail(record.id, reload)) : el('span', 'muted', 'No selection'),
        record && facts(record, fields),
        selection.reason && facts(selection, [['reason', 'Reason']]),
        selection.actor && el('span', 'muted small', stamp(selection)));
    const choose = button(record ? 'Change selection' : 'Choose baseline',
        () => records(selection, reload), 'compose', 'subtle small');
    const history = button('History', () => changes(selection, reload), 'catchup', 'subtle small');
    const clear = record && selection.source === selection.scope &&
      button('Clear selection', () => change(selection, null, reload, reload), null, 'subtle small');
    const controls = actions(choose, history, clear);
    controls.setAttribute('role', 'group');
    controls.setAttribute('aria-label', label);
    summary.append(controls);
    return summary;
  }

  function records(selection, previous, query = {}, offset = 0) {
    const reload = () => records(selection, previous, query, offset);
    load('baseline.list', {...query, offset, limit}, (page) => {
      show(actions(back('Baselines', previous), add('New baseline', () => create(reload, selection, previous))),
          el('h3', '', selection ? 'Choose for ' + selectionLabel(selection) : 'All records'),
          filters([['query', 'Keyword']], query, (q) => records(selection, previous, q)),
          ...page.entries.map((record) => el('article', 'plugin-entry',
              link(caption(record), () => detail(record.id, reload, selection, previous)),
              facts(record, fields),
              selection && button('Select ' + record.id,
                  () => change(selection, record, previous, reload), 'check', 'subtle small'))),
          pager(page, (n) => records(selection, previous, query, n)));
    }, previous);
  }

  function detail(id, previous, selection, overviewPage) {
    load('baseline.show', {id}, (record) => {
      show(back('Back', previous), el('h3', '', caption(record)), el('span', 'muted small', stamp(record)),
          facts(record, fields), record.post_id && actions(post(record.post_id, 'Source · ' + record.post_id)),
          selection && actions(button('Select ' + id,
              () => change(selection, record, overviewPage, previous), 'check', 'primary small')));
    }, previous);
  }

  function create(previous, selection, overviewPage) {
    edit({heading: 'New baseline', action: 'baseline.add',
      description: 'Save an immutable record. Blank fields stay unknown. Select the record separately to use it.',
      fields: [['title', 'Title'], ...fields, ['post_id', 'Source post ID']],
      before: (form) => { form.querySelector('input').required = true; },
      save: 'Save baseline', back: previous,
      done: (record) => detail(record.id, previous, selection, overviewPage)});
  }

  function change(selection, record, overviewPage, previous) {
    const label = selectionLabel(selection);
    const from = selection.baseline ? caption(selection.baseline) : 'Unassigned';
    const to = record ? caption(record) :
      selection.scope === 'track' ? 'Inherit the project default' : 'Unassigned';
    // Capture the exact token returned for the displayed slot. When it
    // inherits, that token includes the version of the project default.
    const expected = selection.version;
    edit({heading: (record ? 'Select for ' : 'Clear ') + label,
      action: record ? 'baseline.select' : 'baseline.clear',
      fields: [['reason', 'Reason for change', 'area']],
      before: (form) => {
        form.querySelector('textarea').required = true;
        form.prepend(facts({from, to}, [['from', 'Previous'], ['to', 'Next']]));
        if (record) form.prepend(facts(record, fields));
      },
      prepare: ({reason}) => ({...scopeOf(selection), id: record?.id, reason, expected_version: expected}),
      save: record ? 'Confirm selection' : 'Confirm clear',
      back: previous, done: overviewPage});
  }

  function changes(selection, previous, offset = 0) {
    const reload = () => changes(selection, previous, offset);
    load('baseline.history', {...scopeOf(selection), offset, limit}, (page) => {
      function value(id, source) {
        return id ? link(id + ' · ' + sourceLabel(source), () => detail(id, reload)) :
          el('span', 'muted', 'Unassigned');
      }
      show(back('Baselines', previous), el('h3', '', selectionLabel(selection) + ' · History'),
          ...page.entries.map((change) => el('article', 'plugin-entry',
              el('span', 'muted small', 'v' + change.version + ' · ' + stamp(change)),
              actions(value(change.old_id, change.old_source), el('span', 'muted', '→'),
                  value(change.new_id, change.new_source)),
              facts(change, [['reason', 'Reason']]))),
          pager(page, (n) => changes(selection, previous, n)));
    }, previous);
  }

  overview(view.track);
}
