// A portable reference is data. A browser link is specific to one host.
// Neither includes the author's text, authentication or a local alias.
import {button, copyText, el} from './elements.js';

export function recordBadge(project, target) {
  if (!project?.id || !project.name) return el('span', 'post-id mono', target);
  const {id, name} = project;
  const reference = JSON.stringify({project: {id, name}, target});
  const badge = button(target, () => copyText(reference, badge), 'copy', 'post-id mono plain');
  badge.title = 'Copy reference for the CLI · esperanto -p PROJECT show -';
  badge.setAttribute('aria-label', 'Copy reference for ' + target);
  return badge;
}

export function copyLinkButton(project, view, target) {
  const scope = project?.id ? 'project/' + encodeURIComponent(project.id) + '/' : '';
  const url = location.origin + location.pathname + '#' + scope + view + '/' + encodeURIComponent(target);
  const copy = button('Copy link', () => copyText(url, copy), 'link', 'plain small');
  copy.title = 'Copy link';
  copy.setAttribute('aria-label', 'Copy link');
  return copy;
}

// Keep the project ID in the fragment so it stays out of HTTP access logs.
export function sharedRoute(raw) {
  const parts = /^project\/([^/]+)\/(post\/P\d+|item\/I\d+)$/i.exec(raw);
  if (parts) {
    try {
      const [view, id] = parts[2].split('/');
      return {view: view.toLowerCase(), arg: id.toUpperCase(), projectID: decodeURIComponent(parts[1])};
    } catch {
      // A malformed link must not degrade to a project-local lookup.
    }
  }
  return {view: 'invalid-link', arg: ''};
}
