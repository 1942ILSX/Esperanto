// Non-secret client preferences, saved searches, and drafts in localStorage.
// Every storage access is wrapped in try/catch for private mode and quota limits.

const ACTOR_PREFIX = 'esperanto:actor:';
const DRAFT_PREFIX = 'esperanto:draft:';
const SEARCH_PREFIX = 'esperanto:searches:';
const THEME_KEY = 'esperanto:theme';
const THEMES = new Set(['system', 'light', 'dark']);

function readItem(key) {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

function writeItem(key, value) {
  try {
    localStorage.setItem(key, value);
    return true;
  } catch {
    return false;
  }
}

function removeItem(key) {
  try {
    localStorage.removeItem(key);
    return true;
  } catch {
    return false;
  }
}

function cleanActor(name) {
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

function draftPrefix(projectID, actor) {
  return DRAFT_PREFIX + encodeURIComponent(projectID) + ':' +
      encodeURIComponent(cleanActor(actor)) + ':';
}

/**
 * Builds the localStorage key for one draft slot.
 * Escapes projectID and actor so colons cannot cause cross-actor collisions.
 * @param {string} projectID
 * @param {string} actor
 * @param {string} slot
 * @return {string}
 */
export function draftKey(projectID, actor, slot) {
  return draftPrefix(projectID, actor) + slot;
}

const draftsListeners = new Set();

/**
 * Subscribes to local draft save/clear changes. Returns an unsubscribe callback.
 * @param {function({projectID: string, actor: string, slot: string}): void} listener
 * @return {function(): void}
 */
export function onDraftsChange(listener) {
  if (typeof listener !== 'function') return () => {};
  draftsListeners.add(listener);
  return () => draftsListeners.delete(listener);
}

function notifyDraftsChange(projectID, actor, slot) {
  const detail = {projectID, actor: cleanActor(actor), slot};
  for (const listener of draftsListeners) {
    try {
      listener(detail);
    } catch {
      // Ignore listener errors so storage operations remain reliable.
    }
  }
}

/**
 * Saves draft fields for a specific project, actor, and slot.
 * @param {string} projectID
 * @param {string} actor
 * @param {string} slot
 * @param {object} data
 * @return {boolean}
 */
export function saveDraft(projectID, actor, slot, data) {
  if (!projectID || !slot || !data || typeof data !== 'object' || Array.isArray(data)) return false;
  const record = {
    ...data,
    slot,
    actor: cleanActor(actor),
    projectID,
    updatedAt: new Date().toISOString(),
  };
  let serialized;
  try {
    serialized = JSON.stringify(record);
  } catch {
    return false;
  }
  const saved = writeItem(draftKey(projectID, actor, slot), serialized);
  if (saved) notifyDraftsChange(projectID, actor, slot);
  return saved;
}

/**
 * Loads a saved draft object or returns null.
 * @param {string} projectID
 * @param {string} actor
 * @param {string} slot
 * @return {object|null}
 */
export function loadDraft(projectID, actor, slot) {
  if (!projectID || !slot) return null;
  const raw = readItem(draftKey(projectID, actor, slot));
  if (!raw) return null;
  try {
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === 'object' && !Array.isArray(parsed) ? parsed : null;
  } catch {
    return null;
  }
}

/**
 * Deletes a saved draft slot.
 * @param {string} projectID
 * @param {string} actor
 * @param {string} slot
 */
export function clearDraft(projectID, actor, slot) {
  if (!projectID || !slot) return;
  const removed = removeItem(draftKey(projectID, actor, slot));
  if (removed) notifyDraftsChange(projectID, actor, slot);
}

/**
 * Lists all saved drafts for a project and actor, newest first.
 * @param {string} projectID
 * @param {string} actor
 * @return {Array<object>}
 */
export function listDrafts(projectID, actor) {
  if (!projectID) return [];
  const prefix = draftPrefix(projectID, actor);
  const drafts = [];
  try {
    for (let i = 0; i < localStorage.length; i++) {
      const key = localStorage.key(i);
      if (!key || !key.startsWith(prefix)) continue;
      const raw = localStorage.getItem(key);
      if (!raw) continue;
      try {
        const parsed = JSON.parse(raw);
        if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
          drafts.push({
            ...parsed,
            slot: parsed.slot || key.slice(prefix.length),
          });
        }
      } catch {
        // Skip corrupt draft entries.
      }
    }
  } catch {
    return [];
  }
  drafts.sort((a, b) => String(b.updatedAt || '').localeCompare(String(a.updatedAt || '')));
  return drafts;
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
  writeItem(SEARCH_PREFIX + encodeURIComponent(projectID), JSON.stringify(next));
  return next;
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
  writeItem(SEARCH_PREFIX + encodeURIComponent(projectID), JSON.stringify(next));
  return next;
}
