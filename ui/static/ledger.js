import {button, el} from './elements.js';
import {actions, facts, pager} from './plugin-panel.js';

const verdicts = ['', 'REFUTED', 'NULL', 'CLOSED'];
const sourceFields = [['from', 'Source post ID'], ['evidence', 'Evidence', 'area']];

function verdict(entry) {
  return entry.status === 'REOPENED' ? 'REOPENED · Previous verdict ' + entry.verdict : entry.verdict;
}

function revision(entry) {
  return entry.id + '@v' + entry.version;
}

export function openLedger(view, sourcePost) {
  const {show, load, edit, post, tabs, filters, track, tracks, limit, stamp, link, add, back} = view;
  const trackType = tracks.length ? ['', ...tracks] : 'text';
  const initial = {track};
  const home = () => list(initial);

  function list(query, offset = 0) {
    const reload = () => list(query, offset);
    const action = query.query?.trim() ? 'ledger.search' : 'ledger.list';
    load(action, {...query, limit, offset}, (page) => {
      show(tabs('ledger', query.track), actions(el('h3', '', 'Do-Not-Rerun Ledger'),
          add('New entry', () => assess({track: query.track, topic: query.topic}, reload))),
          el('p', 'muted small', 'Check the conditions and retry criteria before repeating an experiment.'),
          filters([['track', 'Track', trackType], ['topic', 'Topic'], ['verdict', 'Verdict', verdicts],
            ['state', 'Status', ['', 'RECORDED', 'REOPENED']], ['query', 'Keyword']], query, list),
          ...page.entries.map((entry) => el('article', 'plugin-entry',
              el('span', 'muted small', [revision(entry), entry.track, entry.topic].join(' · ')),
              link(entry.hypothesis, () => detail(entry.id, reload)),
              el('strong', '', verdict(entry)),
              facts(entry, [['conditions', 'Conditions'], ['retry_when', 'Retry when']]))),
          pager(page, (n) => list(query, n)));
    }, home);
  }

  function detail(id, previous) {
    const pinned = id.includes('@');
    const reload = () => detail(id, previous);
    load('ledger.show', {id}, (entry) => {
      const reopened = entry.status === 'REOPENED';
      const controls = actions(back('Back', previous));
      if (pinned) {
        controls.append(button('View current', () => detail(entry.id, previous), 'next', 'subtle small'));
      } else {
        controls.append(button('History', () => history(entry.id, reload), 'catchup', 'subtle small'),
            button(reopened ? 'Record verdict' : 'Correct entry', () => assess(entry, reload), 'compose', 'subtle small'));
        if (!reopened) controls.append(button('Reopen', () => reopen(entry, reload), 'refresh', 'subtle small'));
      }
      show(controls,
          el('p', 'muted small', [pinned && 'Historical revision', revision(entry), stamp(entry)].filter(Boolean).join(' · ')),
          el('h3', '', entry.hypothesis), el('strong', '', verdict(entry)),
          facts(entry, [['track', 'Track'], ['topic', 'Topic'], ['conditions', 'Conditions'],
            ['reason', reopened ? 'Previous reason' : 'Reason'], ['retry_when', 'Retry when'],
            ['evidence', 'Evidence'], ['change_reason', reopened ? 'Why reopened' : 'Why changed']]),
          entry.from && actions(post(entry.from, 'Source · ' + entry.from)));
    }, previous);
  }

  function history(id, previous, offset = 0) {
    const reload = () => history(id, previous, offset);
    load('ledger.history', {id, offset, limit}, (page) => {
      show(back('Back to entry', previous), el('h3', '', id + ' history'),
          ...page.entries.map((entry) => el('article', 'plugin-entry',
              el('span', 'muted small', stamp(entry)),
              link(revision(entry) + ' · ' + verdict(entry), () => detail(revision(entry), reload)),
              facts(entry, [['track', 'Track'], ['conditions', 'Conditions'], ['change_reason', 'Why changed']]))),
          pager(page, (n) => history(id, previous, n)));
    }, previous);
  }

  function assess(entry, previous) {
    const reopened = entry.status === 'REOPENED';
    const title = reopened ? 'Record verdict for ' : 'Correct ';
    const fields = [['track', 'Track', trackType], ['topic', 'Topic'],
      ['hypothesis', 'Hypothesis', 'area'], ['conditions', 'Conditions', 'area'],
      ['verdict', 'Verdict', verdicts], ['reason', 'Reason', 'area'],
      ...sourceFields, ['retry_when', 'Retry when', 'area']];
    if (entry.id) fields.push(['change_reason', 'Reason for change', 'area']);
    edit({heading: entry.id ? title + revision(entry) : 'New ledger entry',
      action: entry.id ? 'ledger.revise' : 'ledger.add',
      description: 'REFUTED means evidence contradicted the hypothesis. NULL means no clear effect. ' +
        'CLOSED records a decision to stop. Provide a source post or evidence.',
      fields, values: {...entry, verdict: reopened ? '' : entry.verdict, change_reason: ''},
      before: (form) => {
        for (const control of form.querySelectorAll('input, select, textarea')) {
          control.required = !['from', 'evidence', 'track'].includes(control.name);
          if (control.name === 'track' && tracks.length) {
            control.querySelector('option').textContent = 'Use source post track';
          }
          if (control.name === 'verdict') control.querySelector('option').textContent = 'Choose a verdict';
        }
      },
      prepare: (values) => ({...values, id: entry.id, expected_version: entry.version}),
      save: 'Save entry', back: previous, done: (saved) => detail(saved.id, () => list({track: saved.track}))});
  }

  function reopen(entry, previous) {
    edit({heading: 'Reopen ' + revision(entry), action: 'ledger.reopen',
      description: 'The previous verdict stays in history. Explain which conditions or evidence have changed.',
      fields: [['change_reason', 'Reason for reopening', 'area'], ...sourceFields],
      values: {from: entry.from, evidence: entry.evidence},
      before: (form) => { form.querySelector('textarea').required = true; },
      prepare: (values) => ({...values, id: entry.id, expected_version: entry.version}),
      save: 'Confirm reopen', back: previous, done: previous});
  }

  if (sourcePost) assess({track: sourcePost.track, from: sourcePost.id}, home);
  else home();
}
