// HTTP API client for Esperanto's single-project backend.
// Keep credentials in this tab. If sessionStorage is disabled, the login
// survives only until the page closes or reloads.

const API_VERSION = '1';
const SCHEMA_VERSION = 1;
const SESSION_KEY = 'esperanto:session:' + location.origin;

// undefined uses sessionStorage. null masks a token we could not remove.
let tabSession;

const WRITE_OPS = new Set([
  'post',
  'reply',
  'revise',
  'ask',
  'claim',
  'respond',
  'implement',
  'verify',
  'resolve',
  'reopen',
  'ack',
  'set_track',
  'plugin_set',
  'plugin_write',
]);

/**
 * Represents a structured API, HTTP, or network failure returned by Esperanto.
 */
export class ApiError extends Error {
  /**
   * @param {{
   *   code?: string,
   *   message?: string,
   *   status?: number,
   *   currentVersion?: number,
   *   currentPost?: object|null,
   *   currentItem?: object|null,
   *   requestID?: string,
   * }} details
   */
  constructor({
    code = 'internal',
    message = 'Request failed.',
    status = 0,
    currentVersion = 0,
    currentPost = null,
    currentItem = null,
    requestID = '',
  } = {}) {
    super(message);
    this.name = 'ApiError';
    this.code = code;
    this.status = status;
    this.currentVersion = currentVersion;
    this.currentPost = currentPost;
    this.currentItem = currentItem;
    this.requestID = requestID;
  }
}

/**
 * Returns true if the given operation mutates project state.
 * @param {string} op
 * @return {boolean}
 */
export function isWriteOp(op) {
  return WRITE_OPS.has(String(op || '').trim().toLowerCase());
}

/**
 * Generates a unique idempotency key for write operations.
 * @return {string}
 */
export function newRequestID() {
  if (globalThis.crypto && typeof globalThis.crypto.randomUUID === 'function') {
    return 'web_' + globalThis.crypto.randomUUID();
  }
  if (globalThis.crypto && typeof globalThis.crypto.getRandomValues === 'function') {
    const bytes = new Uint8Array(16);
    globalThis.crypto.getRandomValues(bytes);
    bytes[6] = (bytes[6] & 0x0f) | 0x40;
    bytes[8] = (bytes[8] & 0x3f) | 0x80;
    const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
    const uuid = `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-` +
        `${hex.slice(16, 20)}-${hex.slice(20)}`;
    return 'web_' + uuid;
  }
  return 'web_' + Date.now().toString(36) + '_' +
      (Math.random().toString(36).slice(2) || '0');
}

function nonBlankString(value) {
  return typeof value === 'string' && value.trim() ? value : '';
}

// M56 sent only ephemeral. New hosts advertise their lifecycle explicitly.
// Pick individual fields so a server cannot persist unrelated configuration.
export function sessionCapabilities(session) {
  if (!session?.capabilities) {
    return {heartbeat_ms: session?.ephemeral ? 20000 : 0, can_quit: Boolean(session?.ephemeral)};
  }
  const {heartbeat_ms: delay, can_quit: canQuit} = session.capabilities;
  return {
    heartbeat_ms: Number.isSafeInteger(delay) && delay > 0 && delay <= 2147483647 ? delay : 0,
    can_quit: canQuit === true,
    ...(session.capabilities.plugins === true && {plugins: true}),
    ...(session.capabilities.compact_reads === true && {compact_reads: true}),
    ...(session.capabilities.thread_pages === true && {thread_pages: true}),
    ...(session.capabilities.review_queues === true && {review_queues: true}),
    ...(session.capabilities.history === true && {history: true}),
    ...(session.capabilities.fold_by_track === true && {fold_by_track: true}),
  };
}

/**
 * Reads the current browser session for this tab.
 * @return {{token: string, project: {id: string, name: string}, ephemeral: boolean}|null}
 */
export function getSession() {
  if (tabSession !== undefined) return tabSession;
  try {
    const raw = sessionStorage.getItem(SESSION_KEY);
    if (!raw) return null;
    const parsed = JSON.parse(raw);
    const token = nonBlankString(parsed?.token);
    const projectID = nonBlankString(parsed?.project?.id);
    if (!token || !projectID) {
      return null;
    }
    return {
      token,
      project: {
        id: projectID,
        name: nonBlankString(parsed.project.name).trim() || projectID,
      },
      ephemeral: Boolean(parsed.ephemeral),
      ...(parsed.capabilities && {capabilities: sessionCapabilities(parsed)}),
    };
  } catch {
    return null;
  }
}

function saveSession(data, status = 200, expectedID = null) {
  const token = nonBlankString(data?.session_token) || nonBlankString(data?.token);
  const projectID = nonBlankString(data?.project?.id);
  if (!token || !projectID) {
    throw new ApiError({
      code: 'internal',
      message: 'Server returned an incomplete session response.',
      status,
    });
  }
  if (expectedID && projectID !== expectedID) {
    throw new ApiError({
      code: 'conflict',
      message: 'The project changed. Sign in again to continue.',
      status: 409,
    });
  }
  const session = {
    token,
    project: {
      id: projectID,
      name: nonBlankString(data.project?.name).trim() || projectID,
    },
    ephemeral: Boolean(data.ephemeral),
    ...(data.capabilities && {capabilities: sessionCapabilities(data)}),
  };
  try {
    sessionStorage.setItem(SESSION_KEY, JSON.stringify(session));
    tabSession = undefined;
  } catch {
    clearSession();
    tabSession = session;
  }
  return session;
}

/**
 * Forgets this tab’s session, including any in-memory fallback.
 */
function clearSession() {
  try {
    sessionStorage.removeItem(SESSION_KEY);
    tabSession = undefined;
  } catch {
    tabSession = null;
  }
}

function baseHeaders(extra = {}) {
  return {
    'X-Esperanto-Version': API_VERSION,
    ...extra,
  };
}

function errorCodeForStatus(status) {
  switch (status) {
    case 400:
      return 'invalid';
    case 401:
      return 'unauthorized';
    case 403:
      return 'forbidden';
    case 404:
      return 'not_found';
    case 405:
      return 'invalid';
    case 409:
      return 'conflict';
    case 413:
      return 'too_large';
    case 429:
    case 503:
      return 'unavailable';
    default:
      return 'internal';
  }
}

async function parseJSONResponse(response, fallbackRequestID = '') {
  let data;
  try {
    data = await response.json();
  } catch {
    throw new ApiError({
      code: 'unavailable',
      message: 'Server returned an invalid JSON response. Check the server and retry.',
      status: response.status,
      requestID: fallbackRequestID,
    });
  }
  if (!data || typeof data !== 'object' || Array.isArray(data)) {
    throw new ApiError({
      code: 'unavailable',
      message: 'Server returned an unexpected response payload. Check the server and retry.',
      status: response.status,
      requestID: fallbackRequestID,
    });
  }
  return data;
}

async function parseError(response, fallbackRequestID = '') {
  let payload = null;
  try {
    payload = await response.json();
  } catch {
    payload = null;
  }
  const err = payload && typeof payload === 'object' ? payload.error : null;
  if (err && typeof err === 'object') {
    return new ApiError({
      code: String(err.code || 'internal'),
      message: String(err.message || `Request failed (${response.status}).`),
      status: response.status,
      currentVersion: Number(err.current_version || 0),
      currentPost: err.current_post || null,
      currentItem: err.current_item || null,
      requestID: String(err.request_id || fallbackRequestID || ''),
    });
  }
  return new ApiError({
    code: errorCodeForStatus(response.status),
    message: `Request failed with HTTP ${response.status}.`,
    status: response.status,
    requestID: fallbackRequestID,
  });
}

async function sendRequest(path, options, fallbackRequestID = '') {
  const sentToken = options?.headers?.['X-Session-Token'] || '';
  let response;
  try {
    response = await fetch(path, {
      credentials: 'omit',
      mode: 'same-origin',
      redirect: 'error',
      cache: 'no-store',
      ...options,
    });
  } catch (err) {
    if (err?.name === 'AbortError') {
      throw err;
    }
    if (options?.signal?.aborted) {
      const abortErr = new Error('The operation was aborted.');
      abortErr.name = 'AbortError';
      throw abortErr;
    }
    throw new ApiError({
      code: 'unavailable',
      message: 'Could not reach the Esperanto server. Check your connection and retry.',
      status: 0,
      requestID: fallbackRequestID,
    });
  }
  if (!response.ok) {
    const err = await parseError(response, fallbackRequestID);
    if (response.status === 401) {
      if (sentToken && getSession()?.token === sentToken) {
        clearSession();
      }
    }
    throw err;
  }
  const version = response.headers?.get('X-Esperanto-Version');
  if (version != null && version !== API_VERSION) {
    throw new ApiError({
      code: 'unavailable',
      message: 'Incompatible server API version. Reload the page.',
      status: response.status,
      requestID: fallbackRequestID,
    });
  }
  return response;
}

/**
 * Exchanges a one-time UI login code or bearer token for a browser session.
 * @param {string} credential
 * @return {Promise<{token: string, project: {id: string, name: string}, ephemeral: boolean}>}
 */
export async function login(credential) {
  const response = await sendRequest('/api/v1/session', {
    method: 'POST',
    headers: baseHeaders({'Content-Type': 'application/json'}),
    body: JSON.stringify({token: String(credential || '').trim()}),
  });
  const data = await parseJSONResponse(response);
  return saveSession(data, response.status);
}

/**
 * Validates the currently stored session token with the server.
 * Clears the session and returns null when missing or rejected with 401.
 * @return {Promise<{token: string, project: {id: string, name: string}, ephemeral: boolean}|null>}
 */
export async function checkSession() {
  const session = getSession();
  if (!session) return null;
  try {
    const response = await sendRequest('/api/v1/session', {
      method: 'GET',
      headers: baseHeaders({'X-Session-Token': session.token}),
    });
    const data = await parseJSONResponse(response);
    const current = getSession();
    if (current?.token !== session.token) return current;
    return saveSession(data, response.status, session.project.id);
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) {
      if (getSession()?.token === session.token) {
        clearSession();
      }
      return null;
    }
    throw err;
  }
}

/**
 * Best-effort server logout followed by clearing local sessionStorage.
 * @param {{signal?: AbortSignal}=} options
 * @return {Promise<void>}
 */
export async function logout({signal} = {}) {
  const session = getSession();
  clearSession();
  if (!session) return;
  try {
    const fetchOptions = {
      method: 'DELETE',
      credentials: 'omit',
      mode: 'same-origin',
      redirect: 'error',
      cache: 'no-store',
      headers: baseHeaders({'X-Session-Token': session.token}),
    };
    if (signal) fetchOptions.signal = signal;
    await fetch('/api/v1/session', fetchOptions);
  } catch {
    // Session token is already removed locally.
  }
}

/**
 * Sends a keep-alive heartbeat for an ephemeral local UI server.
 * @param {{signal?: AbortSignal}=} options
 * @return {Promise<void>}
 */
export async function heartbeat({signal} = {}) {
  const session = getSession();
  if (!session) {
    throw new ApiError({
      code: 'unauthorized',
      message: 'Session missing or expired. Sign in again.',
      status: 401,
    });
  }
  const fetchOptions = {
    method: 'POST',
    headers: baseHeaders({'X-Session-Token': session.token}),
  };
  if (signal) fetchOptions.signal = signal;
  await sendRequest('/api/v1/heartbeat', fetchOptions);
}

/**
 * Requests graceful shutdown of an ephemeral local UI server.
 * @return {Promise<void>}
 */
export async function quitUI() {
  const session = getSession();
  if (!session) {
    throw new ApiError({
      code: 'unauthorized',
      message: 'Session missing or expired. Sign in again.',
      status: 401,
    });
  }
  await sendRequest('/api/v1/quit', {
    method: 'POST',
    headers: baseHeaders({'X-Session-Token': session.token}),
  });
  if (getSession()?.token === session.token) clearSession();
}

/**
 * Executes one Esperanto core read or write operation.
 * Automatically assigns a request_id to write ops if omitted.
 * @param {object} req
 * @param {{signal?: AbortSignal}=} options
 * @return {Promise<object>}
 */
export async function execute(req, {signal} = {}) {
  const session = getSession();
  if (!session) {
    throw new ApiError({
      code: 'unauthorized',
      message: 'Session missing or expired. Sign in again.',
      status: 401,
    });
  }
  const payload = {...req};
  if (isWriteOp(payload.op) && !payload.request_id) {
    payload.request_id = newRequestID();
  }
  const fallbackRequestID = String(payload.request_id || '');
  const fetchOptions = {
    method: 'POST',
    headers: baseHeaders({
      'Content-Type': 'application/json',
      'X-Session-Token': session.token,
      'X-Project-ID': session.project.id,
      'X-Esperanto-Page-Info': '1',
      'X-Esperanto-History': '1',
      'X-Esperanto-Review-Context': '1',
      ...(sessionCapabilities(session).plugins && {'X-Esperanto-Plugins': '1'}),
    }),
    body: JSON.stringify(payload),
  };
  if (signal) fetchOptions.signal = signal;
  const response = await sendRequest(
    '/api/v1/execute',
    fetchOptions,
    fallbackRequestID,
  );
  const result = await parseJSONResponse(response, fallbackRequestID);
  if (result.schema_version !== SCHEMA_VERSION ||
      result.project?.id !== session.project.id ||
      result.project?.name !== session.project.name ||
      (result.request_id ?? '') !== fallbackRequestID) {
    throw new ApiError({
      code: 'conflict',
      message: 'The project, schema, or request ID did not match. Check the project before retrying.',
      status: 409,
      requestID: fallbackRequestID,
    });
  }
  return result;
}
