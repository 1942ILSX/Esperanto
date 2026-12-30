// Optional live handoff against the actual executable. The runtime and the
// ordinary JS unit tests have no dependency on Playwright or a browser.
import assert from 'node:assert/strict';
import {execFileSync, spawn} from 'node:child_process';
import {once} from 'node:events';
import {mkdtemp, rm} from 'node:fs/promises';
import {createRequire} from 'node:module';
import {tmpdir} from 'node:os';
import {join, resolve} from 'node:path';
import {createInterface} from 'node:readline';
import {test} from 'node:test';

const {chromium} = createRequire(import.meta.url)('playwright');
const binary = resolve(process.env.ESPERANTO_TEST_BIN ||
    (process.platform === 'win32' ? 'esperanto.exe' : 'esperanto'));

function command(env, args, input = '') {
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

async function handoff(browser, env, server, viewport) {
  const page = await browser.newPage({viewport, hasTouch: viewport.width < 600});
  const failures = [];
  page.on('pageerror', (err) => failures.push(err.message));
  page.on('response', (res) => {
    if (res.status() >= 400) failures.push(res.status() + ' ' + new URL(res.url()).pathname);
  });
  await page.route('**/*', (route) => {
    if (new URL(route.request().url()).origin === server.origin) return route.continue();
    failures.push('Unexpected external request');
    return route.abort();
  });
  // Keep both the test and its synthetic data off the system clipboard.
  await page.addInitScript(() => {
    Object.defineProperty(navigator, 'clipboard', {
      value: {async writeText(text) { window.copied = text; }},
    });
  });
  page.setDefaultTimeout(5000);
  const modal = page.locator('#modal');
  const reader = page.locator('#reading');
  const click = (root, name) => root.getByRole('button', {name, exact: true}).click();
  const submit = async (name) => {
    await click(modal, name);
    await modal.waitFor({state: 'hidden'});
  };
  await page.goto(server.origin);
  await page.getByLabel('Sign-in code or token', {exact: true}).fill(server.login_code);
  await click(page, 'Sign in');
  await page.locator('#workspace').waitFor();
  await page.evaluate(() => { location.hash = 'posts'; });
  await page.locator('#rows [data-id="P0001"]').waitFor();
  await page.evaluate(() => { location.hash = 'post/P0001'; });
  if (viewport.width > 900) {
    const row = page.locator('#rows [data-id="P0001"][aria-current="true"]');
    await row.waitFor();
    assert.ok(await row.evaluate((el) => {
      const list = document.querySelector('#rows').getBoundingClientRect();
      const rect = el.getBoundingClientRect();
      return rect.top >= list.top - 1 && rect.bottom <= list.bottom + 1;
    }), 'Selected row must stay visible in split view');
    await page.keyboard.press('k');
    assert.equal(await page.evaluate(() => document.activeElement.dataset.id), 'P0002');
  }
  await click(page.locator('#tools'), 'Request review');
  await modal.getByLabel('Recipient (optional)').fill('Delta');
  await modal.getByLabel('Request', {exact: true}).fill('Verify the two-character query.');
  await submit('Create request');
  await click(reader, 'I001');
  await click(reader, 'Copy reference for I001');

  const reference = await page.evaluate(() => window.copied);
  const item = command(env, ['show', '-', '--compact'], reference).item;
  assert.equal(item.recipient, 'Delta');
  const evidence = command(env, ['reply', item.post_id, '--kind', 'evidence', '找到了「对空」。']).post;
  command(env, ['respond', item.id, '--post', evidence.id]);
  const build = command(env, ['implement', item.id, '--evidence', 'build-a']).item;

  await page.reload();
  await reader.getByText('Responded', {exact: true}).first().waitFor();
  await click(reader, 'Verify');
  await modal.getByLabel('Evidence (required post ID or ref)').fill(evidence.id);
  await submit('Mark Verified');
  await reader.getByText('Verified', {exact: true}).first().waitFor();
  const checked = command(env, ['show', item.id]).item;
  assert.equal(checked.status, 'RESPONDED');
  assert.equal(checked.verified, true);
  assert.equal(checked.evidence_id, evidence.id);
  assert.equal(checked.verified_implementation_version, build.version);
  assert.equal(checked.verification_kind, 'ordinary');
  await reader.getByText('Ordinary verification.', {exact: false}).first().waitFor();
  command(env, ['implement', item.id, '--evidence', 'build-b']);
  await page.reload();
  await reader.getByText('Needs re-verify', {exact: true}).first().waitFor();
  const facts = reader.locator('.item-facts');
  assert.match(await facts.innerText(), /Previous verification/i);
  assert.ok((await facts.innerText()).includes('Implementation v' + build.version));
  command(env, ['resolve', item.id, '--disposition', 'DEFER']);
  await page.reload();
  await reader.getByRole('button', {name: 'Reopen', exact: true}).waitFor();
  assert.equal(await reader.getByRole('button', {name: 'Implemented', exact: true}).count(), 0);

  // Reverse the roles. The browser must preserve the draft across a reload
  // and leave verification to the requester on the CLI.
  const request = command(env, [
    'ask', item.post_id, '--to', 'human', '--kind', 'action', 'Confirm the search result.',
  ]).item;
  await page.evaluate((id) => { location.hash = 'item/' + id; }, request.id);
  const badge = reader.getByRole('button', {name: 'Copy reference for ' + request.id});
  const openReply = async () => {
    await badge.waitFor();
    await click(reader, 'Respond');
    await modal.getByRole('tab', {name: 'Write new reply'}).click();
  };
  const body = '搜索「对空」能找到原文。';
  const draft = modal.getByPlaceholder('Write your reply…');
  await openReply();
  await draft.fill(body);
  await modal.getByText('Draft saved locally.', {exact: true}).waitFor();
  await click(modal, 'Cancel');
  await page.reload();
  await openReply();
  assert.equal(await draft.inputValue(), body);
  await submit('Submit response');
  await reader.getByText('Responded', {exact: true}).first().waitFor();
  const answered = command(env, ['show', request.id]).item;
  assert.equal(answered.status, 'RESPONDED');
  assert.ok(!answered.verified);
  assert.equal(command(env, ['show', answered.response_id]).post.body, body);
  command(env, ['verify', request.id, '--evidence', answered.response_id]);
  await page.reload();
  await reader.getByText('Verified', {exact: true}).first().waitFor();
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1));

  // Reading changes in one consumer must not advance another's cursor.
  await page.evaluate(() => { location.hash = 'catchup'; });
  await click(page, 'Mark changes read (ACK)');
  await page.getByText('All caught up', {exact: true}).first().waitFor();
  assert.ok(command(env, ['catchup', '--consumer', 'delta-independent']).events.length > 0);
  assert.equal(command(env, ['show', request.id]).item.verified, true);

  const review = command(env, ['ask', item.post_id, 'Keep earlier answers.']).item;
  const note = 'First answer <em>literal</em>';
  command(env, ['respond', review.id, '--note', note]);
  for (let i = 0; i < 6; i++) {
    command(env, ['verify', review.id, '--evidence', 'test-' + i, '--note', 'Check ' + i]);
  }
  command(env, ['resolve', review.id, '--disposition', 'DEFER', '--note', 'Next sprint']);
  await page.evaluate((id) => { location.hash = 'item/' + id; }, review.id);
  await reader.locator('summary').filter({hasText: 'Review history (9)'}).click();
  const history = reader.locator('.history-entries');
  await history.getByText(note, {exact: true}).waitFor();
  assert.equal(await history.locator('em').count(), 0);
  await click(reader, 'Show more');
  await history.getByText('Next sprint').waitFor();
  assert.equal(await history.locator('.event-row').count(), 9);
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1));

  // Expanding a busy track keeps the quieter track visible and independent.
  command(env, ['post', '--track', 'quiet', 'Quiet update']);
  command(env, ['post', '--track', 'busy', 'Earlier update']);
  const head = command(env, ['post', '--track', 'busy', 'Latest update']).post;
  for (let i = 0; i < 6; i++) command(env, ['post', '--track', 'x' + i, 'Track update ' + i]);
  await page.evaluate(() => { location.hash = 'overview'; });
  const filters = page.locator('#filters');
  const folded = page.locator('#rows');
  await click(filters, 'Fold by track');
  await folded.getByText('Quiet update', {exact: true}).waitFor();
  await folded.getByText('Latest update', {exact: true}).waitFor();
  assert.equal(await folded.getByText('Earlier update', {exact: true}).count(), 0);
  command(env, ['revise', head.id, '--title', 'Updated during expansion', 'New details']);
  await click(folded, 'Expand busy');
  await folded.getByText('Earlier update', {exact: true}).waitFor();
  await click(folded, 'Collapse busy');
  await folded.getByText('Updated during expansion', {exact: true}).waitFor();
  assert.equal(await folded.getByText('Latest update', {exact: true}).count(), 0);
  assert.equal(await folded.getByText('Earlier update', {exact: true}).count(), 0);
  await click(filters, 'Next page');
  await folded.getByText('Track update 5', {exact: true}).waitFor();
  await click(filters, 'Previous page');
  await folded.getByText('Quiet update', {exact: true}).waitFor();
  await click(filters, 'Recent');
  await folded.locator('.overview-columns').waitFor();

  command(env, ['track', 'set', 'search', '--headline', 'Find terms', '--next', 'Old plan']);
  command(env, ['track', 'set', 'search', '--next', 'New plan']);
  await page.evaluate(() => { location.hash = 'track/search'; });
  await page.locator('summary').filter({hasText: 'Track history'}).click();
  const track = page.locator('.track-card .history-entries');
  await track.getByText('Old plan').waitFor();
  await track.getByText('New plan').waitFor();

  // Reproduce a saved revision with an obsolete inherited title.
  const decision = command(env, ['post', '--kind', 'decision', '--title', 'Start', 'Start']).post;
  const revisedText = 'Pause until reviewed. ' + 'Details. '.repeat(40) + 'End of decision.';
  const revision = command(env, ['revise', decision.id, '--title', decision.title, revisedText]).post;
  await page.evaluate(() => { location.hash = 'overview'; });
  const row = page.locator(`#rows [data-id="${revision.id}"]`);
  await row.waitFor();
  assert.match(await row.locator('.row-title').textContent(), /^Pause until reviewed.*…$/);
  assert.ok((await row.textContent()).includes('supersedes ' + decision.id));
  await row.getByText('Read full post').click();
  await reader.getByText(revisedText, {exact: true}).waitFor();
  assert.deepEqual(failures, []);
}

for (const viewport of [{width: 1440, height: 900}, {width: 375, height: 752}]) {
  test('Web and CLI handoff at width ' + viewport.width, {timeout: 60000}, async () => {
    const home = await mkdtemp(join(tmpdir(), 'esperanto-browser-'));
    const env = {...process.env, ESPERANTO_HOME: home};
    let host;
    let browser;
    try {
      command(env, ['post', 'Check search results for 对空.']);
      // In split view the first post starts below the fold.
      if (viewport.width > 900) {
        for (let n = 0; n < 10; n++) command(env, ['post', 'Later note ' + n]);
      }
      const args = ['-p', 'atlas', '--json', 'ui', '--addr', '127.0.0.1:0', '--no-open'];
      if (env.ESPERANTO_TEST_UI_DIR) args.push('--ui-dir', env.ESPERANTO_TEST_UI_DIR);
      host = spawn(binary, args, {env, stdio: ['ignore', 'pipe', 'inherit'], timeout: 45000});
      const server = await startup(host);
      browser = await chromium.launch({executablePath: env.ESPERANTO_TEST_BROWSER});
      await handoff(browser, env, server, viewport);
    } finally {
      if (host?.pid && host.exitCode === null && host.signalCode === null) {
        const stopped = once(host, 'exit');
        host.kill();
        await stopped;
      }
      await browser?.close();
      await rm(home, {recursive: true, force: true});
    }
  });
}
