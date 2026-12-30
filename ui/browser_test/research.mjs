import assert from 'node:assert/strict';
import {test} from 'node:test';

import {command, withProject} from './project.mjs';

async function research(browser, env, server, viewport) {
  const page = await browser.newPage({viewport, hasTouch: viewport.width < 600});
  const errors = [];
  page.on('pageerror', (e) => errors.push(e.message));
  page.on('response', (res) => {
    if (res.status() >= 400) errors.push(res.status() + ' ' + new URL(res.url()).pathname);
  });
  await page.route('**/*', (route) => {
    if (new URL(route.request().url()).origin === server.origin) return route.continue();
    errors.push('Unexpected external request');
    return route.abort();
  });
  page.setDefaultTimeout(5000);
  const modal = page.locator('#modal');
  const read = (...args) => command(env, args).extensions.research;
  const click = (root, name) => root.getByRole('button', {name, exact: true}).click();
  const press = (name) => click(modal, name);
  const close = async () => {
    await press('Close dialog');
    await modal.waitFor({state: 'hidden'});
  };
  const rail = async (selector) => {
    if (!await page.locator('#rail').isVisible()) await page.locator('#open-menu').click();
    await page.locator(selector).click();
  };
  const fit = async () => {
    assert.ok(await modal.evaluate((d) => d.scrollWidth <= d.clientWidth + 1 &&
      d.querySelector('.modal-body').scrollWidth <= d.querySelector('.modal-body').clientWidth + 1),
    'Plugin dialogs fit the viewport');
  };
  const fill = async (values) => {
    for (const [key, value] of Object.entries(values)) {
      await modal.locator('[name="' + key + '"]').fill(value);
    }
  };
  await page.goto(server.origin);
  await page.locator('#token').fill(server.login_code);
  await click(page, 'Sign in');
  await page.locator('#workspace').waitFor();
  await rail('#project');
  await press('Enable Research Enhancement');
  await modal.getByRole('button', {name: 'Disable Research Enhancement'}).waitFor();
  await press('Done');
  if (await page.locator('#close-menu').isVisible()) await page.locator('#close-menu').click();
  assert.equal(command(env, ['plugin', 'list']).plugins.find((p) => p.name === 'research').enabled, true);

  // Upload only a fixture, then verify markdown, links and revision pinning.
  await rail('#sections button:has-text("Research")');
  await press('New card');
  await modal.locator('input[type=file]').setInputFiles({
    name: 'paper.md', mimeType: 'text/markdown', buffer: Buffer.from('**Initial evidence**'),
  });
  const title = modal.locator('[name=title]');
  await page.waitForFunction(() => document.querySelector('#modal [name=title]')?.value === 'paper.md');
  await title.fill('Study A&B');
  await fill({topic: 'Methods', conditions: 'Panel X', limitations: 'Version 1'});
  await fit();
  await press('Save card');
  await modal.getByText('Initial evidence', {exact: true}).waitFor();
  assert.equal(read('ref', 'show', 'R0001').card.body, '**Initial evidence**');
  await close();
  await rail('#new-post');
  await modal.locator('.editor-input').fill('An experiment on X');
  await modal.getByText('References & links (optional)').click();
  await modal.getByLabel('Reference cards (comma-separated)').fill('R0001');
  await press('Publish post');
  const reader = page.locator('#reading');
  await click(reader, 'R0001@v1 · Study A&B');
  await press('Revise card');
  await fill({title: 'Study corrected', body: 'A narrower conclusion'});
  await press('Save card');
  await modal.getByRole('heading', {name: 'Study corrected'}).waitFor();
  const pinned = read('ref', 'show', 'R0001@v1');
  assert.equal(pinned.current_version, 2);
  assert.equal(pinned.backlinks.entries[0].post_id, 'P0002');
  await close();
  await click(reader, 'R0001@v1 · Study A&B · Updated to v2');
  await modal.getByText('Initial evidence', {exact: true}).waitFor();
  await fit();
  await close();

  await click(reader, 'Add to ledger');
  assert.equal(await modal.locator('[name=from]').inputValue(), 'P0002');
  await fill({topic: 'Window', hypothesis: 'Larger is faster', conditions: 'v1 on X',
    reason: 'No clear effect', retry_when: 'Protocol v2'});
  await modal.locator('[name=verdict]').selectOption('NULL');
  await fit();
  await press('Save entry');
  await press('Reopen');
  await fill({change_reason: 'New v2 rules'});
  await press('Confirm reopen');
  await modal.getByRole('button', {name: 'Record verdict'}).waitFor();
  assert.equal(read('ledger', 'show', 'L0001').status, 'REOPENED');
  assert.equal(read('ledger', 'history', 'L0001').entries.at(-1).verdict, 'NULL');
  await close();
  await page.evaluate(() => { location.hash = 'track/trial'; });
  await page.locator('.track-card .research-summary').waitFor();
  await click(page.locator('.track-card'), 'Baselines');
  await press('New baseline');
  await fill({title: 'Version B', dataset: 'Panel Y', result: '65%', post_id: 'P0001'});
  await press('Save baseline');
  await press('Back');
  const slot = modal.getByRole('group', {name: 'Research baseline · trial'});
  await click(slot, 'Choose baseline');
  await press('Select B0001');
  await fill({reason: 'Independent target'});
  await press('Confirm selection');
  await modal.getByText('Independent target', {exact: false}).first().waitFor();
  await fit();
  await press('Track profile');
  await press('Set profile');
  await fill({objective: 'Study the window size', hypothesis: 'Version two may help', cards: 'R0001@v1'});
  await press('Save profile');
  await modal.getByText('Study the window size').waitFor();
  await close();
  const summary = read('brief', '--track', 'trial');
  assert.equal(summary.baselines.research.baseline.id, 'B0001');
  assert.equal(summary.baselines.release.source, 'unknown');
  assert.equal(summary.profile.objective, 'Study the window size');
  await page.locator('.track-card').getByText('Study the window size').waitFor();
  // A deep link must load even when discovery is late. Hold only the
  // discovery request until the ordinary track has already been rendered.
  let release;
  const unblock = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/v1/execute', async (route) => {
    if (route.request().postDataJSON().op === 'plugins') await unblock;
    await route.fallback();
  });
  await page.reload();
  try {
    await page.locator('.track-card').waitFor();
  } finally {
    release();
  }
  await page.locator('.track-card').getByText('Study the window size').waitFor();
  command(env, ['plugin', 'disable', 'research']);
  await page.locator('#refresh').click();
  await page.locator('.track-card .research-summary').waitFor({state: 'detached'});
  assert.deepEqual(errors, []);
}

for (const viewport of [{width: 1440, height: 900}, {width: 375, height: 752}]) {
  test('Research workflow at width ' + viewport.width, {timeout: 60000}, async () => {
    await withProject(viewport, (env) => command(env, ['post', '--track', 'trial', 'Initial findings']), research);
  });
}
