// Optional live handoff against the actual executable. The runtime and the
// ordinary JS unit tests have no dependency on Playwright or a browser.
import {execFileSync, spawn} from 'node:child_process';
import {once} from 'node:events';
import {mkdtemp, rm} from 'node:fs/promises';
import {createRequire} from 'node:module';
import {tmpdir} from 'node:os';
import {join, resolve} from 'node:path';
import {createInterface} from 'node:readline';

const {chromium} = createRequire(import.meta.url)('playwright');
const binary = resolve(process.env.ESPERANTO_TEST_BIN ||
    (process.platform === 'win32' ? 'esperanto.exe' : 'esperanto'));

export function command(env, args, input = '') {
  const data = execFileSync(binary, ['-p', 'atlas', '--as', 'Delta', '--json', ...args],
      {env, input, encoding: 'utf8', timeout: 10000});
  return JSON.parse(data);
}

async function startup(host) {
  let output = '';
  for await (const line of createInterface({input: host.stdout})) {
    output += line;
    if (!line.trimEnd().endsWith('}')) continue;
    try {
      const data = JSON.parse(output);
      if (data.origin && data.login_code) return data;
    } catch {
      // A pretty-printed nested object can end before the outer object.
    }
  }
  throw new Error('Local UI exited before sending its sign-in code.');
}

export async function withProject(viewport, seed, run) {
  const home = await mkdtemp(join(tmpdir(), 'esperanto-browser-'));
  const env = {...process.env, ESPERANTO_HOME: home};
  let host;
  let browser;
  try {
    seed(env);
    const args = ['-p', 'atlas', '--json', 'ui', '--addr', '127.0.0.1:0', '--no-open'];
    if (env.ESPERANTO_TEST_UI_DIR) args.push('--ui-dir', env.ESPERANTO_TEST_UI_DIR);
    host = spawn(binary, args, {env, stdio: ['ignore', 'pipe', 'inherit'], timeout: 55000});
    const server = await startup(host);
    browser = await chromium.launch({executablePath: env.ESPERANTO_TEST_BROWSER});
    await run(browser, env, server, viewport);
  } finally {
    if (host?.pid && host.exitCode === null && host.signalCode === null) {
      const stopped = once(host, 'exit');
      host.kill();
      await stopped;
    }
    await browser?.close();
    await rm(home, {recursive: true, force: true});
  }
}
