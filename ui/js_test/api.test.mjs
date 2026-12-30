import assert from 'node:assert/strict';
import {after, before, beforeEach, test} from 'node:test';

const TEST_ORIGIN = 'http://127.0.0.1:8080';
const SESSION_KEY = `esperanto:session:${TEST_ORIGIN}`;

class MemoryStorage {
  constructor() {
    this.map = new Map();
    this.calls = [];
  }

  get length() {
    return this.map.size;
  }

  key(index) {
    this.calls.push(['key', index]);
    const keys = Array.from(this.map.keys());
    return index >= 0 && index < keys.length ? keys[index] : null;
  }

  getItem(key) {
    this.calls.push(['getItem', key]);
    return this.map.has(key) ? this.map.get(key) : null;
  }

  setItem(key, value) {
    this.calls.push(['setItem', key, String(value)]);
    this.map.set(String(key), String(value));
  }

  removeItem(key) {
    this.calls.push(['removeItem', key]);
    this.map.delete(String(key));
  }

  clear() {
    this.map.clear();
  }
}

const originalLocationDesc = Object.getOwnPropertyDescriptor(globalThis, 'location');
const originalSessionDesc = Object.getOwnPropertyDescriptor(
  globalThis,
  'sessionStorage',
);
const originalLocalDesc = Object.getOwnPropertyDescriptor(globalThis, 'localStorage');
const originalFetchDesc = Object.getOwnPropertyDescriptor(globalThis, 'fetch');
const originalCryptoDesc = Object.getOwnPropertyDescriptor(globalThis, 'crypto');

function restoreDescriptor(name, desc) {
  if (desc) {
    Object.defineProperty(globalThis, name, desc);
  } else {
    delete globalThis[name];
  }
}

function jsonResponse(body, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: {'Content-Type': 'application/json'},
  });
}

function textResponse(body, status = 200) {
  return new Response(body, {
    status,
    headers: {'Content-Type': 'text/plain'},
  });
}

let api;
let sessionStore;
let localStore;
let fetchCalls;
let fetchImpl;

function seedSession({
  token = 'sess_tok_123',
  project = {id: 'proj_1', name: 'Esperanto Test'},
  ephemeral = false,
} = {}) {
  sessionStore.setItem(SESSION_KEY, JSON.stringify({token, project, ephemeral}));
}

function assertLocalStorageUntouched() {
  assert.equal(localStore.length, 0);
  assert.deepEqual(localStore.calls, []);
}

before(async () => {
  Object.defineProperty(globalThis, 'location', {
    value: {origin: TEST_ORIGIN},
    configurable: true,
    writable: true,
  });
  // Dynamically import after setting location.origin because api.js computes SESSION_KEY at load time.
  api = await import('../static/api.js');
});

beforeEach(() => {
  sessionStore = new MemoryStorage();
  localStore = new MemoryStorage();
  fetchCalls = [];
  fetchImpl = async () => jsonResponse({});

  Object.defineProperty(globalThis, 'sessionStorage', {
    value: sessionStore,
    configurable: true,
    writable: true,
  });
  Object.defineProperty(globalThis, 'localStorage', {
    value: localStore,
    configurable: true,
    writable: true,
  });
  Object.defineProperty(globalThis, 'fetch', {
    value: async (url, options) => {
      fetchCalls.push({url, options});
      return fetchImpl(url, options);
    },
    configurable: true,
    writable: true,
  });
});

after(() => {
  restoreDescriptor('location', originalLocationDesc);
  restoreDescriptor('sessionStorage', originalSessionDesc);
  restoreDescriptor('localStorage', originalLocalDesc);
  restoreDescriptor('fetch', originalFetchDesc);
  restoreDescriptor('crypto', originalCryptoDesc);
});

test('newRequestID works with native randomUUID, getRandomValues fallback, and no-crypto fallback', () => {
  // 1. Native randomUUID path.
  const idA = api.newRequestID();
  const idB = api.newRequestID();
  assert.match(
    idA,
    /^web_[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/,
  );
  assert.notEqual(idA, idB);

  // 2. getRandomValues fallback (randomUUID removed).
  let getRandomValuesCalls = 0;
  try {
    Object.defineProperty(globalThis, 'crypto', {
      value: {
        getRandomValues(bytes) {
          getRandomValuesCalls++;
          for (let i = 0; i < bytes.length; i++) {
            bytes[i] = (i + getRandomValuesCalls * 17) & 0xff;
          }
          return bytes;
        },
      },
      configurable: true,
      writable: true,
    });
    const fallbackA = api.newRequestID();
    const fallbackB = api.newRequestID();
    assert.equal(getRandomValuesCalls, 2);
    // getRandomValues fallback emits 'web_' + hyphenated RFC-4122 v4 UUID.
    const uuidV4Pattern =
      /^web_[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
    assert.match(fallbackA, uuidV4Pattern);
    assert.match(fallbackB, uuidV4Pattern);
    assert.notEqual(fallbackA, fallbackB);
  } finally {
    restoreDescriptor('crypto', originalCryptoDesc);
  }

  // 3. No crypto available fallback.
  const originalRandom = Math.random;
  try {
    Object.defineProperty(globalThis, 'crypto', {
      value: undefined,
      configurable: true,
      writable: true,
    });
    const weakA = api.newRequestID();
    const weakB = api.newRequestID();
    assert.match(weakA, /^web_[a-z0-9]+_[a-z0-9]+$/);
    assert.match(weakB, /^web_[a-z0-9]+_[a-z0-9]+$/);
    assert.notEqual(weakA, weakB);

    Math.random = () => 0;
    const zeroRand = api.newRequestID();
    assert.match(zeroRand, /^web_[a-z0-9]+_0$/);
  } finally {
    Math.random = originalRandom;
    restoreDescriptor('crypto', originalCryptoDesc);
  }
});

test('login posts trimmed credential and stores session only in sessionStorage', async () => {
  fetchImpl = async () =>
    jsonResponse({
      session_token: 'tok_from_server',
      project: {id: 'proj_alpha', name: 'Alpha Project'},
      ephemeral: true,
    });

  const session = await api.login('  one-time-code  ');
  assert.deepEqual(session, {
    token: 'tok_from_server',
    project: {id: 'proj_alpha', name: 'Alpha Project'},
    ephemeral: true,
  });

  assert.equal(fetchCalls.length, 1);
  const {url, options} = fetchCalls[0];
  assert.equal(url, '/api/v1/session');
  assert.equal(options.method, 'POST');
  assert.equal(options.credentials, 'omit');
  assert.equal(options.cache, 'no-store');
  assert.deepEqual(options.headers, {
    'X-Esperanto-Version': '1',
    'Content-Type': 'application/json',
  });
  assert.deepEqual(JSON.parse(options.body), {token: 'one-time-code'});

  assert.deepEqual(api.getSession(), session);
  assertLocalStorageUntouched();
});

test('getSession rejects corrupt or incomplete sessionStorage payloads', () => {
  assert.equal(api.getSession(), null);

  sessionStore.setItem(SESSION_KEY, '{invalid');
  assert.equal(api.getSession(), null);

  sessionStore.setItem(SESSION_KEY, JSON.stringify({project: {id: 'p1'}}));
  assert.equal(api.getSession(), null);

  sessionStore.setItem(SESSION_KEY, JSON.stringify({token: '   ', project: {id: 'p1'}}));
  assert.equal(api.getSession(), null);

  sessionStore.setItem(SESSION_KEY, JSON.stringify({token: 't1', project: {}}));
  assert.equal(api.getSession(), null);

  sessionStore.setItem(SESSION_KEY, JSON.stringify({token: 't1', project: {id: ' \t\n '}}));
  assert.equal(api.getSession(), null);

  // Missing, whitespace-only, or non-string truthy project.name falls back to project.id.
  for (const name of [undefined, '', '   ', 123, {}]) {
    sessionStore.setItem(SESSION_KEY, JSON.stringify({token: 't1', project: {id: 'p1', name}}));
    assert.deepEqual(api.getSession(), {
      token: 't1',
      project: {id: 'p1', name: 'p1'},
      ephemeral: false,
    });
  }

  // Non-blank opaque tokens and project IDs are preserved verbatim without trimming.
  sessionStore.setItem(SESSION_KEY, JSON.stringify({
    token: '  tok_opaque  ',
    project: {id: ' p1 ', name: '  Trimmed Name  '},
    ephemeral: true,
  }));
  assert.deepEqual(api.getSession(), {
    token: '  tok_opaque  ',
    project: {id: ' p1 ', name: 'Trimmed Name'},
    ephemeral: true,
  });
});

test('checkSession validates active session, clears on 401, and retains on non-401', async () => {
  // Missing session does not hit the network.
  assert.equal(await api.checkSession(), null);
  assert.equal(fetchCalls.length, 0);

  // Valid session refreshes stored data using X-Session-Token.
  seedSession({token: 'tok_old', project: {id: 'proj_1', name: 'Old'}});
  fetchImpl = async () =>
    jsonResponse({
      session_token: 'tok_new',
      project: {id: 'proj_1', name: 'Renamed'},
      ephemeral: true,
    });
  const refreshed = await api.checkSession();
  assert.deepEqual(refreshed, {
    token: 'tok_new',
    project: {id: 'proj_1', name: 'Renamed'},
    ephemeral: true,
  });
  assert.equal(fetchCalls.length, 1);
  assert.equal(fetchCalls[0].url, '/api/v1/session');
  assert.equal(fetchCalls[0].options.method, 'GET');
  assert.equal(fetchCalls[0].options.credentials, 'omit');
  assert.equal(fetchCalls[0].options.cache, 'no-store');
  assert.deepEqual(fetchCalls[0].options.headers, {
    'X-Esperanto-Version': '1',
    'X-Session-Token': 'tok_old',
  });
  assert.equal(fetchCalls[0].options.headers.Authorization, undefined);

  // Transient 503 throws without clearing session.
  fetchImpl = async () =>
    jsonResponse({error: {code: 'unavailable', message: 'busy'}}, 503);
  await assert.rejects(
    () => api.checkSession(),
    (err) => err instanceof api.ApiError && err.status === 503 && err.code === 'unavailable',
  );
  assert.equal(api.getSession().token, 'tok_new');

  // 401 clears session and resolves to null.
  fetchImpl = async () =>
    jsonResponse({error: {code: 'unauthorized', message: 'expired'}}, 401);
  assert.equal(await api.checkSession(), null);
  assert.equal(api.getSession(), null);
  assertLocalStorageUntouched();
});

test('logout clears sessionStorage immediately and performs best-effort DELETE', async () => {
  await api.logout();
  assert.equal(fetchCalls.length, 0);

  seedSession({token: 'tok_bye'});
  fetchImpl = async () => {
    // Session must already be cleared before the network call resolves.
    assert.equal(api.getSession(), null);
    throw new TypeError('offline');
  };

  await api.logout();
  assert.equal(fetchCalls.length, 1);
  assert.equal(fetchCalls[0].url, '/api/v1/session');
  assert.equal(fetchCalls[0].options.method, 'DELETE');
  assert.equal(fetchCalls[0].options.credentials, 'omit');
  assert.equal(fetchCalls[0].options.cache, 'no-store');
  assert.deepEqual(fetchCalls[0].options.headers, {
    'X-Esperanto-Version': '1',
    'X-Session-Token': 'tok_bye',
  });
  assert.equal(api.getSession(), null);
  assertLocalStorageUntouched();
});

test('isWriteOp accurately classifies write and read operations', () => {
  const writes = [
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
    'plugin_write',
    'plugin_set',
    '  POST  ',
    'Set_Track',
  ];
  for (const op of writes) {
    assert.equal(api.isWriteOp(op), true, `Expected write op: ${op}`);
  }
  const reads = ['plugins', 'plugin_read', 'list', 'get', 'search', 'catchup', '', null, undefined];
  for (const op of reads) {
    assert.equal(api.isWriteOp(op), false, `Expected read op: ${op}`);
  }
});

test('execute requires session, sends exact headers/body, and assigns request_id to writes', async () => {
  await assert.rejects(
    () => api.execute({op: 'list'}),
    (err) => err instanceof api.ApiError && err.status === 401 && err.code === 'unauthorized',
  );
  assert.equal(fetchCalls.length, 0);

  seedSession({token: 'tok_exec', project: {id: 'proj_exec', name: 'Exec'}});

  // Read op does not inject request_id.
  fetchImpl = async (_, options) => jsonResponse({
    schema_version: 1, project: {id: 'proj_exec', name: 'Exec'}, items: [],
    request_id: JSON.parse(options.body).request_id,
  });
  await api.execute({op: 'list', limit: 20});
  assert.equal(fetchCalls.length, 1);
  assert.equal(fetchCalls[0].url, '/api/v1/execute');
  assert.equal(fetchCalls[0].options.method, 'POST');
  assert.equal(fetchCalls[0].options.credentials, 'omit');
  assert.equal(fetchCalls[0].options.cache, 'no-store');
  assert.deepEqual(fetchCalls[0].options.headers, {
    'X-Esperanto-Version': '1',
    'Content-Type': 'application/json',
    'X-Session-Token': 'tok_exec',
    'X-Project-ID': 'proj_exec',
    'X-Esperanto-Page-Info': '1',
    'X-Esperanto-History': '1',
    'X-Esperanto-Review-Context': '1',
  });
  assert.equal(fetchCalls[0].options.headers.Authorization, undefined);
  assert.deepEqual(JSON.parse(fetchCalls[0].options.body), {op: 'list', limit: 20});

  // Write op auto-generates request_id without mutating caller object.
  const writeReq = {op: 'post', title: '中文标题', body: '内容'};
  await api.execute(writeReq);
  assert.equal('request_id' in writeReq, false);
  const writeBody = JSON.parse(fetchCalls[1].options.body);
  assert.equal(writeBody.op, 'post');
  assert.equal(writeBody.title, '中文标题');
  assert.match(writeBody.request_id, /^web_/);

  // Caller-supplied request_id is preserved.
  await api.execute({op: 'reply', post_id: 'P0001', body: 'ok', request_id: 'custom_id'});
  assert.equal(JSON.parse(fetchCalls[2].options.body).request_id, 'custom_id');
  assertLocalStorageUntouched();
});

test('heartbeat and quitUI send authenticated POST requests and manage session lifecycle', async () => {
  await assert.rejects(
    () => api.heartbeat(),
    (err) => err instanceof api.ApiError && err.status === 401 && err.code === 'unauthorized',
  );
  await assert.rejects(
    () => api.quitUI(),
    (err) => err instanceof api.ApiError && err.status === 401 && err.code === 'unauthorized',
  );

  seedSession({token: 'tok_hb', project: {id: 'proj_hb', name: 'HB'}});
  await api.heartbeat();
  assert.equal(fetchCalls[0].url, '/api/v1/heartbeat');
  assert.equal(fetchCalls[0].options.method, 'POST');
  assert.equal(fetchCalls[0].options.credentials, 'omit');
  assert.equal(fetchCalls[0].options.cache, 'no-store');
  assert.deepEqual(fetchCalls[0].options.headers, {
    'X-Esperanto-Version': '1',
    'X-Session-Token': 'tok_hb',
  });
  assert.equal(api.getSession().token, 'tok_hb');

  // Failed quitUI (500) preserves session.
  fetchImpl = async () => textResponse('boom', 500);
  await assert.rejects(
    () => api.quitUI(),
    (err) => err instanceof api.ApiError && err.status === 500 && err.code === 'internal',
  );
  assert.equal(api.getSession().token, 'tok_hb');

  // Successful quitUI clears session.
  fetchImpl = async () => jsonResponse({ok: true});
  await api.quitUI();
  assert.equal(fetchCalls[2].url, '/api/v1/quit');
  assert.equal(fetchCalls[2].options.method, 'POST');
  assert.equal(fetchCalls[2].options.credentials, 'omit');
  assert.equal(fetchCalls[2].options.cache, 'no-store');
  assert.deepEqual(fetchCalls[2].options.headers, {
    'X-Esperanto-Version': '1',
    'X-Session-Token': 'tok_hb',
  });
  assert.equal(api.getSession(), null);

  // Heartbeat 401 clears session.
  seedSession({token: 'tok_expired'});
  fetchImpl = async () => textResponse('unauthorized', 401);
  await assert.rejects(
    () => api.heartbeat(),
    (err) => err instanceof api.ApiError && err.status === 401 && err.code === 'unauthorized',
  );
  assert.equal(api.getSession(), null);
  assertLocalStorageUntouched();
});

test('ApiError preserves full conflict fields on HTTP 409', async () => {
  seedSession({token: 'tok_c', project: {id: 'proj_c', name: 'Conflict'}});

  const currentPost = {id: 'P0001', version: 4, title: '最新标题'};
  const currentItem = {id: 'I001', version: 2, status: 'verified'};
  fetchImpl = async () =>
    jsonResponse(
      {
        error: {
          code: 'conflict',
          message: 'Version mismatch.',
          request_id: 'srv_req_42',
          current_version: 4,
          current_post: currentPost,
          current_item: currentItem,
        },
      },
      409,
    );

  await assert.rejects(
    () => api.execute({op: 'revise', post_id: 'P0001', body: 'stale'}),
    (err) => {
      assert.equal(err instanceof api.ApiError, true);
      assert.equal(err.name, 'ApiError');
      assert.equal(err.status, 409);
      assert.equal(err.code, 'conflict');
      assert.equal(err.message, 'Version mismatch.');
      assert.equal(err.requestID, 'srv_req_42');
      assert.equal(err.currentVersion, 4);
      assert.deepEqual(err.currentPost, currentPost);
      assert.deepEqual(err.currentItem, currentItem);
      return true;
    },
  );
  // 409 does not clear the session.
  assert.equal(api.getSession().token, 'tok_c');

  // When server omits error.request_id, ApiError falls back to the outgoing request_id.
  fetchImpl = async () =>
    jsonResponse({error: {code: 'conflict', message: 'Retry.'}}, 409);
  await assert.rejects(
    () => api.execute({op: 'revise', post_id: 'P0001', request_id: 'client_req_7'}),
    (err) =>
      err instanceof api.ApiError &&
      err.status === 409 &&
      err.requestID === 'client_req_7' &&
      err.currentVersion === 0 &&
      err.currentPost === null &&
      err.currentItem === null,
  );
  assertLocalStorageUntouched();
});

test('ApiError preserves details on HTTP 429 and handles non-JSON fallback bodies', async () => {
  seedSession({token: 'tok_r', project: {id: 'proj_r', name: 'Rate'}});

  fetchImpl = async () =>
    jsonResponse(
      {
        error: {
          code: 'unavailable',
          message: 'Too many requests.',
          request_id: 'req_429',
        },
      },
      429,
    );

  await assert.rejects(
    () => api.execute({op: 'post', body: 'fast'}),
    (err) => {
      assert.equal(err instanceof api.ApiError, true);
      assert.equal(err.status, 429);
      assert.equal(err.code, 'unavailable');
      assert.equal(err.message, 'Too many requests.');
      assert.equal(err.requestID, 'req_429');
      return true;
    },
  );

  // Non-JSON 429 body maps to code 'unavailable' (aligned with protocol.go).
  fetchImpl = async () => textResponse('rate limited', 429);
  await assert.rejects(
    () => api.execute({op: 'post', body: 'burst', request_id: 'req_burst'}),
    (err) => {
      assert.equal(err instanceof api.ApiError, true);
      assert.equal(err.status, 429);
      assert.equal(err.code, 'unavailable');
      assert.equal(err.message, 'Request failed with HTTP 429.');
      assert.equal(err.requestID, 'req_burst');
      return true;
    },
  );

  // Verify all non-JSON HTTP status mappings match internal/web/protocol.go.
  const cases = [
    [400, 'invalid'],
    [401, 'unauthorized'],
    [403, 'forbidden'],
    [404, 'not_found'],
    [405, 'invalid'],
    [409, 'conflict'],
    [413, 'too_large'],
    [429, 'unavailable'],
    [503, 'unavailable'],
    [500, 'internal'],
  ];
  for (const [status, expectedCode] of cases) {
    seedSession({token: 'tok_r', project: {id: 'proj_r', name: 'Rate'}});
    fetchImpl = async () => textResponse('error', status);
    await assert.rejects(
      () => api.execute({op: 'list'}),
      (err) => err instanceof api.ApiError && err.status === status && err.code === expectedCode,
    );
    if (status === 401) {
      assert.equal(api.getSession(), null);
    } else {
      assert.equal(api.getSession().token, 'tok_r');
    }
  }
  assertLocalStorageUntouched();
});

test('network rejection yields ApiError with status 0 and 401 on execute clears token', async () => {
  seedSession({token: 'tok_net', project: {id: 'proj_net', name: 'Net'}});

  fetchImpl = async () => {
    throw new TypeError('Failed to fetch');
  };
  await assert.rejects(
    () => api.execute({op: 'post', body: 'offline', request_id: 'req_offline'}),
    (err) => {
      assert.equal(err instanceof api.ApiError, true);
      assert.equal(err.status, 0);
      assert.equal(err.code, 'unavailable');
      assert.equal(err.requestID, 'req_offline');
      return true;
    },
  );
  // Network error keeps the session intact for retry.
  assert.equal(api.getSession().token, 'tok_net');

  // 401 clears stored session token.
  fetchImpl = async () =>
    jsonResponse({error: {code: 'unauthorized', message: 'Invalid session'}}, 401);
  await assert.rejects(
    () => api.execute({op: 'list'}),
    (err) => err instanceof api.ApiError && err.status === 401 && err.code === 'unauthorized',
  );
  assert.equal(api.getSession(), null);
  assertLocalStorageUntouched();
});

test('non-JSON and non-object JSON 200 OK responses throw unavailable ApiError without corrupting session', async () => {
  const invalidResponses = [
    {
      label: 'empty body',
      make: () => new Response('', {
        status: 200,
        headers: {'Content-Type': 'application/json'},
      }),
      expectedMessage: 'Server returned an invalid JSON response. Check the server and retry.',
    },
    {
      label: 'whitespace-only body',
      make: () => new Response('   \n', {
        status: 200,
        headers: {'Content-Type': 'application/json'},
      }),
      expectedMessage: 'Server returned an invalid JSON response. Check the server and retry.',
    },
    {
      label: 'HTML body',
      make: () => new Response('<html>bad gateway</html>', {
        status: 200,
        headers: {'Content-Type': 'text/html'},
      }),
      expectedMessage: 'Server returned an invalid JSON response. Check the server and retry.',
    },
    {
      label: 'plain text body',
      make: () => textResponse('not json', 200),
      expectedMessage: 'Server returned an invalid JSON response. Check the server and retry.',
    },
    {
      label: 'JSON null',
      make: () => jsonResponse(null, 200),
      expectedMessage: 'Server returned an unexpected response payload. Check the server and retry.',
    },
    {
      label: 'JSON array',
      make: () => jsonResponse([], 200),
      expectedMessage: 'Server returned an unexpected response payload. Check the server and retry.',
    },
    {
      label: 'JSON string',
      make: () => jsonResponse('ok', 200),
      expectedMessage: 'Server returned an unexpected response payload. Check the server and retry.',
    },
  ];

  for (const tc of invalidResponses) {
    // login with no existing session must not write to sessionStorage.
    sessionStore.clear();
    fetchImpl = async () => tc.make();
    await assert.rejects(
      () => api.login('code'),
      (err) =>
        err instanceof api.ApiError &&
        err.code === 'unavailable' &&
        err.status === 200 &&
        err.message === tc.expectedMessage &&
        err.requestID === '',
      `login failed check for ${tc.label}`,
    );
    assert.equal(api.getSession(), null, `login should not persist session for ${tc.label}`);

    // checkSession must preserve existing valid session.
    const existing = {
      token: 'tok_keep',
      project: {id: 'proj_keep', name: 'Keep Me'},
      ephemeral: false,
    };
    seedSession(existing);
    fetchImpl = async () => tc.make();
    await assert.rejects(
      () => api.checkSession(),
      (err) =>
        err instanceof api.ApiError &&
        err.code === 'unavailable' &&
        err.status === 200 &&
        err.message === tc.expectedMessage &&
        err.requestID === '',
      `checkSession failed check for ${tc.label}`,
    );
    assert.deepEqual(api.getSession(), existing, `checkSession should preserve session for ${tc.label}`);

    // execute must preserve fallback requestID and existing session.
    fetchImpl = async () => tc.make();
    await assert.rejects(
      () => api.execute({op: 'post', body: 'hi', request_id: 'req_bad_200'}),
      (err) =>
        err instanceof api.ApiError &&
        err.code === 'unavailable' &&
        err.status === 200 &&
        err.message === tc.expectedMessage &&
        err.requestID === 'req_bad_200',
      `execute failed check for ${tc.label}`,
    );
    assert.deepEqual(api.getSession(), existing, `execute should preserve session for ${tc.label}`);
  }
  assertLocalStorageUntouched();
});

test('incomplete 200 OK session payloads throw internal ApiError without overwriting sessionStorage', async () => {
  const incompletePayloads = [
    {label: 'empty object', body: {}},
    {label: 'missing session_token', body: {project: {id: 'proj_new', name: 'New'}}},
    {label: 'empty session_token', body: {session_token: '', project: {id: 'proj_new'}}},
    {label: 'whitespace session_token', body: {session_token: '   ', project: {id: 'proj_new'}}},
    {label: 'whitespace token fallback', body: {session_token: '  ', token: '\t\n', project: {id: 'proj_new'}}},
    {label: 'missing project.id', body: {session_token: 'tok_new', project: {name: 'No ID'}}},
    {label: 'whitespace project.id', body: {session_token: 'tok_new', project: {id: '   ', name: 'Blank ID'}}},
    {label: 'non-object project', body: {session_token: 'tok_new', project: 'proj_new'}},
  ];

  for (const tc of incompletePayloads) {
    sessionStore.clear();
    fetchImpl = async () => jsonResponse(tc.body, 200);
    await assert.rejects(
      () => api.login('code'),
      (err) =>
        err instanceof api.ApiError &&
        err.code === 'internal' &&
        err.status === 200 &&
        err.message === 'Server returned an incomplete session response.',
      `login failed check for ${tc.label}`,
    );
    assert.equal(api.getSession(), null, `login must not store session for ${tc.label}`);

    const existing = {
      token: 'tok_valid',
      project: {id: 'proj_valid', name: 'Valid Project'},
      ephemeral: true,
    };
    seedSession(existing);
    fetchImpl = async () => jsonResponse(tc.body, 200);
    await assert.rejects(
      () => api.checkSession(),
      (err) =>
        err instanceof api.ApiError &&
        err.code === 'internal' &&
        err.status === 200 &&
        err.message === 'Server returned an incomplete session response.',
      `checkSession failed check for ${tc.label}`,
    );
    assert.deepEqual(api.getSession(), existing, `checkSession must preserve session for ${tc.label}`);
  }

  // Fallback token field and project.id-as-name normalization still work.
  sessionStore.clear();
  fetchImpl = async () => jsonResponse({token: 'tok_legacy', project: {id: 'proj_only', name: ''}}, 200);
  const saved = await api.login('code');
  assert.deepEqual(saved, {
    token: 'tok_legacy',
    project: {id: 'proj_only', name: 'proj_only'},
    ephemeral: false,
  });
  assert.deepEqual(api.getSession(), saved);

  // Whitespace-only session_token falls through to valid token, and blank or non-string project.name falls back to project.id.
  for (const name of ['   ', 123, {}]) {
    sessionStore.clear();
    fetchImpl = async () => jsonResponse({
      session_token: '   ',
      token: '  tok_opaque_fallback  ',
      project: {id: 'proj_norm', name},
    }, 200);
    const normalized = await api.login('code');
    assert.deepEqual(normalized, {
      token: '  tok_opaque_fallback  ',
      project: {id: 'proj_norm', name: 'proj_norm'},
      ephemeral: false,
    });
    assert.deepEqual(api.getSession(), normalized);
  }
  assertLocalStorageUntouched();
});

test('stale 401 with old token does not clear newer session token', async () => {
  seedSession({
    token: 'tok_old',
    project: {id: 'proj_a', name: 'Project A'},
    ephemeral: false,
  });

  let releaseOld401;
  fetchImpl = () => new Promise((resolve) => {
    releaseOld401 = () => resolve(jsonResponse({
      error: {code: 'unauthorized', message: 'Expired old session'},
    }, 401));
  });

  const oldRequest = api.execute({op: 'brief'});
  // Simulate user signing into a new session before the old 401 resolves.
  seedSession({
    token: 'tok_new',
    project: {id: 'proj_b', name: 'Project B'},
    ephemeral: false,
  });
  releaseOld401();

  await assert.rejects(
    () => oldRequest,
    (err) => err instanceof api.ApiError && err.status === 401,
  );
  assert.equal(api.getSession()?.token, 'tok_new');
  assert.equal(api.getSession()?.project.id, 'proj_b');

  // A 401 matching the active token still clears sessionStorage.
  fetchImpl = async () => jsonResponse({
    error: {code: 'unauthorized', message: 'Expired active session'},
  }, 401);
  await assert.rejects(
    () => api.execute({op: 'brief'}),
    (err) => err instanceof api.ApiError && err.status === 401,
  );
  assert.equal(api.getSession(), null);
});

test('tokenless 401 from login does not clear an existing session', async () => {
  seedSession({
    token: 'tok_active',
    project: {id: 'proj_active', name: 'Active Project'},
    ephemeral: false,
  });

  fetchImpl = async () => jsonResponse({
    error: {code: 'unauthorized', message: 'Invalid login credential'},
  }, 401);

  await assert.rejects(
    () => api.login('bad-code'),
    (err) => err instanceof api.ApiError && err.status === 401 && err.code === 'unauthorized',
  );
  assert.deepEqual(api.getSession(), {
    token: 'tok_active',
    project: {id: 'proj_active', name: 'Active Project'},
    ephemeral: false,
  });
  assertLocalStorageUntouched();
});

test('execute and heartbeat forward AbortSignal and preserve AbortError', async () => {
  seedSession({
    token: 'tok_abort',
    project: {id: 'proj_abort', name: 'Abort Test'},
    ephemeral: true,
  });

  const controller = new AbortController();
  let seenSignal = null;
  fetchImpl = async (_url, options) => {
    seenSignal = options.signal;
    const err = new Error('The operation was aborted.');
    err.name = 'AbortError';
    throw err;
  };

  await assert.rejects(
    () => api.execute({op: 'brief'}, {signal: controller.signal}),
    (err) => err?.name === 'AbortError',
  );
  assert.equal(seenSignal, controller.signal);

  // Even if fetch throws a generic error while signal is already aborted, normalize to AbortError.
  const aborted = new AbortController();
  aborted.abort();
  fetchImpl = async () => {
    throw new TypeError('aborted socket');
  };
  await assert.rejects(
    () => api.heartbeat({signal: aborted.signal}),
    (err) => err?.name === 'AbortError',
  );

  // Calling execute without signal omits the signal key from fetch options.
  let hasSignalKey = false;
  fetchImpl = async (_url, options) => {
    hasSignalKey = Object.hasOwn(options, 'signal');
    return jsonResponse({
      schema_version: 1, project: {id: 'proj_abort', name: 'Abort Test'},
    });
  };
  await api.execute({op: 'brief'});
  assert.equal(hasSignalKey, false);
});

test('session capabilities are explicit, bounded, and safe to keep in a tab', async () => {
  fetchImpl = async () => jsonResponse({
    project: {id: 'proj', name: 'Test'},
    session_token: 'session-only',
    ephemeral: true,
    capabilities: {heartbeat_ms: 5000, can_quit: false, compact_reads: true, thread_pages: true, review_queues: true, private: 'not-for-storage'},
  });
  const session = await api.login('sample');
  assert.deepEqual(api.sessionCapabilities(session), {heartbeat_ms: 5000, can_quit: false, compact_reads: true, thread_pages: true, review_queues: true});
  assert.deepEqual(api.getSession(), session);
  assert.doesNotMatch(sessionStore.getItem(SESSION_KEY), /not-for-storage/);
  assert.deepEqual(api.sessionCapabilities({ephemeral: true}), {heartbeat_ms: 20000, can_quit: true});
  assert.deepEqual(api.sessionCapabilities({ephemeral: false}), {heartbeat_ms: 0, can_quit: false});
  for (const delay of [-1, 0.7, '250', Infinity, 2 ** 31]) {
    assert.deepEqual(
      api.sessionCapabilities({ephemeral: true, capabilities: {heartbeat_ms: delay, can_quit: 1, compact_reads: 'true', thread_pages: 1, review_queues: 'true'}}),
      {heartbeat_ms: 0, can_quit: false});
  }
});

test('rejects a different project, schema, or receipt even on HTTP 200', async () => {
  const project = {id: 'p1', name: 'Alpha'};
  seedSession({project});
  const result = {project, schema_version: 1, request_id: 'first'};
  for (const changed of [
    {project: {id: 'p2', name: 'Alpha'}},
    {project: {id: 'p1', name: 'Other'}},
    {project: null},
    {schema_version: 2},
    {request_id: undefined},
    {request_id: 'second'},
  ]) {
    fetchImpl = async () => jsonResponse({...result, ...changed});
    await assert.rejects(
      api.execute({op: 'post', body: 'Example', request_id: 'first'}),
      (err) => err.code === 'conflict' && err.requestID === 'first');
  }
  assert.deepEqual(api.getSession().project, project);
  fetchImpl = async () => new Response(JSON.stringify(result), {
    headers: {'X-Esperanto-Version': '2'},
  });
  await assert.rejects(
    api.execute({op: 'post', request_id: 'first'}),
    (err) => err.code === 'unavailable' && err.requestID === 'first');
});

test('a session refresh cannot silently change projects or undo sign out', async () => {
  seedSession({project: {id: 'p1', name: 'Alpha'}});
  fetchImpl = async () => jsonResponse({
    session_token: 'wrong', project: {id: 'p2', name: 'Beta'},
  });
  await assert.rejects(api.checkSession(), (err) => err.code === 'conflict');
  assert.equal(api.getSession().project.id, 'p1');

  let release;
  fetchImpl = () => new Promise((resolve) => {
    release = () => resolve(jsonResponse({
      session_token: 'old', project: {id: 'p1', name: 'Alpha'},
    }));
  });
  const checking = api.checkSession();
  fetchImpl = async () => jsonResponse({});
  await api.logout();
  release();
  assert.equal(await checking, null);
  assert.equal(api.getSession(), null);
});

test('a blocked sessionStorage keeps only a page-local login', async () => {
  seedSession({token: 'previous'});
  const project = {id: 'p1', name: 'Alpha'};
  const denied = () => { throw new Error('Storage disabled'); };
  sessionStore.getItem = sessionStore.setItem = sessionStore.removeItem = denied;
  try {
    fetchImpl = async () => jsonResponse({project, session_token: 'temporary'});
    await api.login('code');
    assert.equal(api.getSession().token, 'temporary');
    fetchImpl = async (url, options) => {
      assert.equal(options.headers['X-Session-Token'], 'temporary');
      assert.equal(options.redirect, 'error');
      assert.equal(options.mode, 'same-origin');
      return jsonResponse({schema_version: 1, project});
    };
    assert.deepEqual((await api.execute({op: 'brief'})).project, project);
    await api.logout();
    delete sessionStore.getItem;
    assert.equal(api.getSession(), null);
    assertLocalStorageUntouched();
  } finally {
    delete sessionStore.removeItem;
    await api.logout();
  }
});

test('plugin negotiation only sends the opt-in header to capable hosts', async () => {
  const project = {name: 'Atlas', id: 'atlas-id'};
  sessionStore.setItem(SESSION_KEY, JSON.stringify({token: 'plugin', project, capabilities: {plugins: true}}));
  fetchImpl = async (_, options) => jsonResponse({
    schema_version: 1, project, request_id: JSON.parse(options.body).request_id,
  });
  await api.execute({op: 'plugin_write', plugin: {version: 1, name: 'demo', action: 'save'}});
  assert.equal(fetchCalls[0].options.headers['X-Esperanto-Plugins'], '1');
  assert.match(JSON.parse(fetchCalls[0].options.body).request_id, /^web_/);
});
