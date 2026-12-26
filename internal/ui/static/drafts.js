// Drafts are scoped to the current project and display author.
import {cleanActor} from './preferences.js';
import {entriesWithPrefix, readItem, removeItem, writeItem} from './storage.js';

const DRAFT_PREFIX = 'esperanto:draft:';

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
 * @return {boolean}
 */
export function clearDraft(projectID, actor, slot) {
  if (!projectID || !slot) return false;
  const removed = removeItem(draftKey(projectID, actor, slot));
  if (removed) notifyDraftsChange(projectID, actor, slot);
  return removed;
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
  for (const [key, raw] of entriesWithPrefix(prefix)) {
    try {
      const parsed = JSON.parse(raw);
      if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
        drafts.push({...parsed, slot: key.slice(prefix.length)});
      }
    } catch {
      // One corrupt entry must not hide other drafts.
    }
  }
  drafts.sort((a, b) => String(b.updatedAt || '').localeCompare(String(a.updatedAt || '')));
  return drafts;
}
