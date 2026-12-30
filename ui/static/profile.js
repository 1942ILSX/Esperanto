import {button, el} from './elements.js';
import {actions, facts, field, pager} from './plugin-panel.js';

const fields = [
  ['objective', 'Research objective', 'area'],
  ['hypothesis', 'Current hypothesis', 'area'],
  ['protocol', 'Evaluation protocol', 'area'],
];

export function openProfile(view) {
  const {show, load, edit, tabs, tracks, stamp, card, limit, back} = view;

  function chooser(track) {
    const form = el('form', 'plugin-actions');
    const control = field('track', 'Track', tracks.length ? ['', ...tracks] : 'text', track);
    const input = control.querySelector('select, input');
    input.required = true;
    if (tracks.length) input.querySelector('option').textContent = 'Choose a track';
    const submit = el('button', 'subtle', 'View profile');
    submit.type = 'submit';
    form.append(control, submit);
    form.addEventListener('submit', (event) => {
      event.preventDefault();
      profile(input.value.trim());
    });
    return form;
  }

  function content(record, previous) {
    return el('article', 'plugin-entry',
        el('span', 'muted small', 'v' + record.version + ' · ' + stamp(record)),
        facts(record, fields),
        record.cards?.length > 0 && actions(el('span', 'muted small', 'References'),
            ...record.cards.map((id) => button(id, () => card(id, previous), 'bookmark', 'subtle small'))));
  }

  function profile(track) {
    if (!track) {
      show(tabs('profile', ''), el('h3', '', 'Track profile'), chooser(''));
      return;
    }
    const reload = () => profile(track);
    load('profile.show', {track}, (record) => {
      show(tabs('profile', track), el('h3', '', 'Track profile'), chooser(track),
          record.version ? content(record, reload) : el('p', 'muted', 'No research profile yet for ' + track + '.'),
          actions(button(record.version ? 'Edit profile' : 'Set profile', () => change(record, reload), 'compose', 'primary small'),
              record.version > 0 && button('History', () => history(track, reload), 'catchup', 'subtle small')));
    }, () => profile(''));
  }

  function history(track, previous, offset = 0) {
    const reload = () => history(track, previous, offset);
    load('profile.history', {track, offset, limit}, (page) => {
      show(back('Back to profile', previous), el('h3', '', track + ' · Profile history'),
          ...page.entries.map((record) => content(record, reload)),
          pager(page, (n) => history(track, previous, n)));
    }, previous);
  }

  function change(record, previous) {
    edit({action: 'profile.set', heading: 'Research profile · ' + record.track,
      description: 'Reference cards are pinned to their selected revision.',
      fields: [...fields, ['cards', 'Card IDs (comma-separated)']],
      values: {...record, cards: record.cards?.join(', ')},
      prepare: ({cards, ...values}) => ({
        ...values, track: record.track, expected_version: record.version,
        cards: cards.split(',').map((id) => id.trim()).filter(Boolean),
      }),
      save: 'Save profile', back: previous, done: previous});
  }

  profile(view.track);
}
