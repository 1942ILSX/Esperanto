import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {test} from 'node:test';
import vm from 'node:vm';

const themeSource = readFileSync(
  new URL('../static/theme.js', import.meta.url),
  'utf8',
);

function runThemeScript(getItemImpl) {
  const dataset = {};
  const context = {
    document: {
      documentElement: {dataset},
    },
    localStorage: {
      getItem: getItemImpl,
    },
  };
  vm.runInNewContext(themeSource, context, {filename: 'theme.js'});
  return dataset;
}

test('theme.js applies explicit light and dark themes with trim/lowercase normalization', () => {
  const keys = [];
  const light = runThemeScript((key) => {
    keys.push(key);
    return 'light';
  });
  assert.deepEqual(keys, ['esperanto:theme']);
  assert.equal(light.theme, 'light');

  const dark = runThemeScript(() => 'dark');
  assert.equal(dark.theme, 'dark');

  const paddedDark = runThemeScript(() => '  DARK  ');
  assert.equal(paddedDark.theme, 'dark');

  const paddedLight = runThemeScript(() => '\tLiGhT\n');
  assert.equal(paddedLight.theme, 'light');
});

test('theme.js ignores system, missing, and invalid stored values', () => {
  for (const raw of ['system', '  SYSTEM  ', 'sepia', 'auto', '', '   ', null, undefined, 42]) {
    const dataset = runThemeScript(() => raw);
    assert.equal(Object.hasOwn(dataset, 'theme'), false, `unexpected theme for ${String(raw)}`);
    assert.equal(dataset.theme, undefined);
  }
});

test('theme.js swallows SecurityError from localStorage.getItem', () => {
  const securityError = new Error('Access denied');
  securityError.name = 'SecurityError';
  assert.doesNotThrow(() => {
    const dataset = runThemeScript(() => {
      throw securityError;
    });
    assert.equal(Object.hasOwn(dataset, 'theme'), false);
    assert.equal(dataset.theme, undefined);
  });
});

test('theme.js swallows SecurityError when accessing localStorage getter', () => {
  const securityError = new Error('Storage access blocked');
  securityError.name = 'SecurityError';
  const dataset = {};
  const context = {
    document: {
      documentElement: {dataset},
    },
  };
  Object.defineProperty(context, 'localStorage', {
    get() {
      throw securityError;
    },
  });
  assert.doesNotThrow(() => {
    vm.runInNewContext(themeSource, context, {filename: 'theme.js'});
  });
  assert.equal(Object.hasOwn(dataset, 'theme'), false);
  assert.equal(dataset.theme, undefined);
});
