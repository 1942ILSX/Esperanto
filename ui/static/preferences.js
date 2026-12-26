// Display preferences belong to the browser. They never change a principal,
// a host profile or project content.
import {readItem, removeItem, writeItem} from './storage.js';

const ACTOR_PREFIX = 'esperanto:actor:';
const SEARCH_PREFIX = 'esperanto:searches:';
const THEME_KEY = 'esperanto:theme';
const THEMES = new Set(['system', 'light', 'dark']);

export function cleanActor(name) {
  const trimmed = String(name || '').trim();
  return trimmed || 'human';
}

function normalizeTheme(mode) {
  const value = String(mode || '').trim().toLowerCase();
  return THEMES.has(value) ? value : 'system';
}

/**
 * Returns the saved color theme preference ('system', 'light', or 'dark').
 * @return {'system'|'light'|'dark'}
 */
export function getTheme() {
  return normalizeTheme(readItem(THEME_KEY));
}

/**
 * Persists the color theme preference. Choosing 'system' clears the override
 * so the interface follows the operating system preference.
 * @param {string} mode
 * @return {'system'|'light'|'dark'}
 */
export function setTheme(mode) {
  const theme = normalizeTheme(mode);
  if (theme === 'system') {
    removeItem(THEME_KEY);
  } else {
    writeItem(THEME_KEY, theme);
  }
  return theme;
}

/**
 * Returns the saved display author name (--as) for the project.
 * @param {string} projectID
 * @return {string}
 */
export function getActor(projectID) {
  if (!projectID) return 'human';
  return cleanActor(readItem(ACTOR_PREFIX + encodeURIComponent(projectID)));
}

/**
 * Persists the display author name (--as) for the project.
 * @param {string} projectID
 * @param {string} name
 * @return {string}
 */
export function setActor(projectID, name) {
  const actor = cleanActor(name);
  if (projectID) {
    writeItem(ACTOR_PREFIX + encodeURIComponent(projectID), actor);
  }
  return actor;
}

/**
 * Returns the catchup consumer identifier bound to this actor.
 * @param {string} projectID
 * @param {string=} actor
 * @return {string}
 */
export function getConsumer(projectID, actor) {
  const explicit = String(actor || '').trim();
  return 'web-' + (explicit || getActor(projectID));
}

/**
 * Returns saved search queries for a project.
 * @param {string} projectID
 * @return {Array<string>}
 */
export function getSavedSearches(projectID) {
  if (!projectID) return [];
  const raw = readItem(SEARCH_PREFIX + encodeURIComponent(projectID));
  if (!raw) return [];
  try {
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    const seen = new Set();
    const result = [];
    for (const entry of parsed) {
      if (typeof entry !== 'string') continue;
      const trimmed = entry.trim();
      if (!trimmed || seen.has(trimmed)) continue;
      seen.add(trimmed);
      result.push(trimmed);
    }
    return result;
  } catch {
    return [];
  }
}

/**
 * Adds a search query to the saved list and returns the updated list.
 * @param {string} projectID
 * @param {string} query
 * @return {Array<string>}
 */
export function addSavedSearch(projectID, query) {
  const cleaned = String(query || '').trim();
  const existing = getSavedSearches(projectID);
  if (!projectID || !cleaned) return existing;
  const next = [cleaned, ...existing.filter((q) => q !== cleaned)];
  const saved = writeItem(SEARCH_PREFIX + encodeURIComponent(projectID), JSON.stringify(next));
  return saved ? next : existing;
}

/**
 * Removes a search query from the saved list and returns the updated list.
 * @param {string} projectID
 * @param {string} query
 * @return {Array<string>}
 */
export function removeSavedSearch(projectID, query) {
  const existing = getSavedSearches(projectID);
  const cleaned = String(query || '').trim();
  if (!projectID || !cleaned) return existing;
  const next = existing.filter((q) => q !== cleaned);
  const saved = writeItem(SEARCH_PREFIX + encodeURIComponent(projectID), JSON.stringify(next));
  return saved ? next : existing;
}
