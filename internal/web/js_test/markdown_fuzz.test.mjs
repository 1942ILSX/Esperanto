// Deterministic seeded property/fuzz tests for the local Markdown & KaTeX
// renderer (internal/web/static/lib/markdown.js). Verifies strict tag/attribute
// allowlisting, safe href handling, no exceptions, and no ReDoS across 2,000
// adversarial inputs.

import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import {after, before, test} from 'node:test';
import {fileURLToPath} from 'node:url';
import vm from 'node:vm';

import {installDomGlobals} from './dom_stub.mjs';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const MARKDOWN_JS_PATH = path.resolve(__dirname, '../static/lib/markdown.js');
const MARKDOWN_SOURCE = fs.readFileSync(MARKDOWN_JS_PATH, 'utf8');

const FUZZ_SEED = 0xE59E4A07;
const FUZZ_COUNT = 2000;
const MAX_DURATION_MS = 5000;

const ALLOWED_TAGS = new Set([
  'div',
  'p',
  'h1',
  'h2',
  'h3',
  'h4',
  'h5',
  'h6',
  'hr',
  'blockquote',
  'ul',
  'ol',
  'li',
  'pre',
  'code',
  'table',
  'thead',
  'tbody',
  'tr',
  'th',
  'td',
  'a',
  'strong',
  'em',
  'del',
  'span',
  'br',
]);

const ALLOWED_ATTRS_BY_TAG = new Map([
  ['a', new Set(['href', 'target', 'rel', 'class', 'data-ref'])],
  ['code', new Set(['class'])],
  ['pre', new Set(['class'])],
  ['span', new Set(['class'])],
  ['div', new Set(['class'])],
  ['td', new Set(['class'])],
  ['th', new Set(['scope', 'class'])],
  ['ol', new Set(['start'])],
]);

const EMPTY_ATTRS = new Set();

const FORBIDDEN_TAGS = new Set([
  'script',
  'iframe',
  'object',
  'embed',
  'img',
  'style',
  'svg',
  'form',
  'input',
]);

const FRAGMENTS = [
  '<script>alert(1)</script>',
  '<img src=x onerror=1>',
  '<svg onload=1>',
  '<iframe src="https://evil.example/frame"></iframe>',
  '<object data="javascript:alert(1)"></object>',
  '<embed src="data:text/html,boom">',
  '<style>body{display:none}</style>',
  '<form action="https://evil.example"><input name="pw"></form>',
  '[click](javascript:alert(1))',
  '[click](JaVa\tScRiPt\x00:alert(1))',
  '[vb](vbscript:msgbox(1))',
  '[data](data:text/html,<script>alert(1)</script>)',
  '[cred](https://user:pass@evil.example/path)',
  '[cred2](http://admin:secret@127.0.0.1:9000/)',
  '[proto](//evil.example/x)',
  '[ok](https://example.com/a_(b)?c=1#d)',
  '[x](<javascript:alert(1)>)',
  '[x](<https://user:pass@evil.example>)',
  '[x](https://example.com "title")',
  '[mail](mailto:alice@example.com)',
  '[badmail](mailto:alice@example.com evil)',
  '![alt <script>](https://evil.example/track.png)',
  '![img](javascript:alert(1))',
  '[**nested** [inner](https://example.com)](https://example.org)',
  '> '.repeat(50) + 'deep quote',
  Array.from({length: 40}, (_, d) => '  '.repeat(d) + '- item ' + d).join('\n'),
  Array.from({length: 30}, (_, d) => '  '.repeat(d) + '1. ordered ' + d).join('\n'),
  '```js\nconst x = "<script>";\n',
  '~~~math\n\\frac{a}{b}',
  '```<script>alert(1)</script>\ncode body\n```',
  '$$\n\\sum_{i=1}^n x_i\n',
  '$$100 budget note\nSee P0001\n\n# Heading',
  'Intro\n$$\nunclosed math\n\n# Still heading',
  '$$x^2 + y^2$$',
  'inline $a + b$ and $5 to $10',
  '| a | b | c |\n| :--- | :---: | ---: |\n| 1 | 2 |',
  '| unclosed | table |\n| --- | --- |\n| `<img src=x onerror=1>` | P0001 |',
  '\x00\x01\x07\x0b\x0c\x1f\x7f',
  'line1\r\nline2\rline3\r\n\r\n',
  '中文讨论P0001和I001以及P99999',
  '测试表格：参见 P0001，关联 I001（不要破坏中文输入法）',
  '日本語と中文混合 [链接](https://example.com/路径) I002',
  '*'.repeat(120),
  '_'.repeat(120),
  '~'.repeat(120),
  '|'.repeat(120),
  '['.repeat(120),
  '$'.repeat(120),
  '`'.repeat(80),
  '\\'.repeat(80),
  '*a_b~c|d[e$f'.repeat(25),
  '[[[[[[[[[[a](javascript:alert(1))]]]]]]]]]',
  '**[a](https://user:pass@evil.example)** ~~*test*~~',
  '###### heading <svg onload=1> ###',
  '--- \r\n *** \r\n ___',
];

const SEEDED_EDGE_CASES = [
  '',
  '   \r\n\t  ',
  '> '.repeat(60) + '<script>alert(1)</script>',
  Array.from({length: 50}, (_, d) => '  '.repeat(d) + '- ' + d).join('\n'),
  '```js\nunclosed fence with <img src=x onerror=1>\n$$\nunclosed math',
  '$$\n' + '\\frac{1}{2}\n'.repeat(40),
  '| a | b |\n| - | - |\n' + '| x | y |\n'.repeat(20) + '| unclosed',
  '[x](javascript:alert(1)) [y](vbscript:1) [z](data:text/html,1) [u](https://user:pass@evil.example)',
  '中文P0001与I001\x00\x01\r\n<svg onload=1>',
  '*'.repeat(300) + 'a' + '*'.repeat(300),
  '_'.repeat(300) + 'a' + '_'.repeat(300),
  '~'.repeat(300) + 'a' + '~'.repeat(300),
  '|'.repeat(300),
  '['.repeat(300) + '](https://example.com)',
  '$'.repeat(300),
  '`'.repeat(200) + 'code' + '`'.repeat(199),
  'a'.repeat(100) + '\r\n' + 'b'.repeat(100),
  '![x](https://evil.example/a.png)\n<iframe src="https://evil.example"></iframe>',
  'P0001 I001 P0002 I999 P00001 fooP0001 I01 P01',
  '**'.repeat(500) + 'inner' + '**'.repeat(500),
  '*'.repeat(500) + 'inner' + '*'.repeat(500),
  '~~'.repeat(500) + 'inner' + '~~'.repeat(500),
  '__'.repeat(500) + 'inner' + '__'.repeat(500),
  '_'.repeat(500) + 'inner' + '_'.repeat(500),
  '~~' + '**'.repeat(500) + 'inner' + '**'.repeat(500) + '~~',
  '~~a '.repeat(500) + 'core' + ' b~~'.repeat(500),
  '~~a '.repeat(500) + 'core' + '~~'.repeat(500),
  '$$100 budget note\nSome text\n\n```\n$$\n```',
  '$$100 budget note\n$$x^2$$',
  '$$\na+b\n$$\v',
  '$$100 budget note\nSee P0001\n\n# Heading',
  [
    'Alpha beta gamma selected phrase for review check.',
    '',
    '$$100 budget note without closing delimiter',
    '',
    'See P0002 for details.',
    '',
    '$$',
    '\\sum_{k=1}^n k = \\frac{n(n+1)}{2}',
    '$$',
  ].join('\n'),
  'Intro\n$$\nunclosed math\n\n# Heading',
  '[a](https://user:pass@evil.example) [b](http://user@evil.example) [c](http://:pass@evil.example)',
];

/**
 * Deterministic seeded PRNG (mulberry32).
 * @param {number} seed
 * @return {function(): number}
 */
function mulberry32(seed) {
  let state = seed >>> 0;
  return () => {
    state = (state + 0x6D2B79F5) >>> 0;
    let t = state;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

/**
 * Picks a random integer in [0, max).
 * @param {function(): number} rand
 * @param {number} max
 * @return {number}
 */
function randInt(rand, max) {
  return Math.floor(rand() * max);
}

/**
 * Builds an adversarial Markdown/KaTeX document from corpus fragments.
 * @param {function(): number} rand
 * @return {string}
 */
function buildAdversarialInput(rand) {
  const parts = [];
  const count = 1 + randInt(rand, 8);
  const separators = ['\n', '\n\n', '\r\n', ' ', '', '\t', '\x00'];
  const prefixes = ['', '> ', '> > ', '- ', '1. ', '# ', '### ', '  ', '$$', '```'];

  for (let i = 0; i < count; i++) {
    const prefix = rand() < 0.35 ? prefixes[randInt(rand, prefixes.length)] : '';
    const frag = FRAGMENTS[randInt(rand, FRAGMENTS.length)];
    parts.push(prefix + frag);
    if (i < count - 1) {
      parts.push(separators[randInt(rand, separators.length)]);
    }
  }

  // Occasionally splice a raw run of special characters to stress scanners.
  if (rand() < 0.3) {
    const specials = ['*', '_', '~', '|', '[', ']', '$', '`', '\\', '>', '<'];
    const ch = specials[randInt(rand, specials.length)];
    parts.push(ch.repeat(10 + randInt(rand, 180)));
  }

  return parts.join('');
}

/**
 * Validates that an anchor href is either an internal ref or a safe URL
 * without embedded credentials.
 * @param {string} href
 * @param {number} caseIndex
 */
function assertSafeHref(href, caseIndex) {
  assert.equal(typeof href, 'string', `case ${caseIndex}: href must be a string`);
  if (/^#post\/P\d+$/.test(href) || /^#item\/I\d+$/.test(href)) {
    return;
  }
  let parsed;
  try {
    parsed = new URL(href);
  } catch {
    assert.fail(`case ${caseIndex}: invalid href URL: ${JSON.stringify(href)}`);
  }
  assert.ok(
    parsed.protocol === 'http:' || parsed.protocol === 'https:' || parsed.protocol === 'mailto:',
    `case ${caseIndex}: disallowed URL protocol ${parsed.protocol} in ${JSON.stringify(href)}`,
  );
  if (parsed.protocol === 'mailto:') {
    assert.ok(
      !/\s/.test(href),
      `case ${caseIndex}: mailto href must not contain whitespace: ${JSON.stringify(href)}`,
    );
  }
  assert.equal(
    parsed.username,
    '',
    `case ${caseIndex}: href must not contain username: ${JSON.stringify(href)}`,
  );
  assert.equal(
    parsed.password,
    '',
    `case ${caseIndex}: href must not contain password: ${JSON.stringify(href)}`,
  );
}

/**
 * Recursively asserts tag allowlist, attribute safety, and link safety.
 * @param {!object} node
 * @param {number} caseIndex
 * @return {number} Number of element nodes inspected.
 */
function assertSafeTree(node, caseIndex) {
  let count = 0;
  const children = node.childNodes || [];
  for (const child of children) {
    if (child.nodeType === 1) {
      count += 1;
      const tag = String(child.tagName || '').toLowerCase();
      assert.ok(
        !FORBIDDEN_TAGS.has(tag),
        `case ${caseIndex}: forbidden tag <${tag}> rendered`,
      );
      assert.ok(
        ALLOWED_TAGS.has(tag),
        `case ${caseIndex}: non-allowlisted tag <${tag}> rendered`,
      );

      const allowedAttrs = ALLOWED_ATTRS_BY_TAG.get(tag) || EMPTY_ATTRS;
      for (const [attrName, attrVal] of child.attributes.entries()) {
        const lower = String(attrName).toLowerCase();
        assert.ok(
          allowedAttrs.has(lower),
          `case ${caseIndex}: non-allowlisted attr ${lower} on <${tag}>`,
        );
        if (tag === 'a' && lower === 'href') {
          assertSafeHref(attrVal, caseIndex);
        }
      }
      if (tag === 'a') {
        if (child.attributes.has('href')) {
          assertSafeHref(child.getAttribute('href'), caseIndex);
        }
        if (child.getAttribute('target') === '_blank') {
          assert.equal(
            child.getAttribute('rel'),
            'noopener noreferrer',
            `case ${caseIndex}: target="_blank" link must have rel="noopener noreferrer"`,
          );
        }
      }

      count += assertSafeTree(child, caseIndex);
    }
  }
  return count;
}

let env;
let originalRenderMarkdownDesc;

before(() => {
  originalRenderMarkdownDesc = Object.getOwnPropertyDescriptor(
    globalThis,
    'renderMarkdown',
  );
  env = installDomGlobals();
  vm.runInThisContext(MARKDOWN_SOURCE, {filename: MARKDOWN_JS_PATH});
});

after(() => {
  if (originalRenderMarkdownDesc) {
    Object.defineProperty(globalThis, 'renderMarkdown', originalRenderMarkdownDesc);
  } else {
    delete globalThis.renderMarkdown;
  }
  env.restore();
});

test('renderMarkdown enforces strict tag/attr/href safety and finishes fast across 2,000 adversarial inputs', () => {
  assert.equal(typeof globalThis.renderMarkdown, 'function');

  const rand = mulberry32(FUZZ_SEED);
  const inputs = SEEDED_EDGE_CASES.slice(0, FUZZ_COUNT);
  while (inputs.length < FUZZ_COUNT) {
    inputs.push(buildAdversarialInput(rand));
  }
  assert.equal(inputs.length, FUZZ_COUNT);

  let totalElements = 0;
  let totalLinks = 0;
  let mathFallbackCount = 0;
  const start = performance.now();

  for (let i = 0; i < inputs.length; i++) {
    let frag;
    assert.doesNotThrow(() => {
      frag = globalThis.renderMarkdown(inputs[i]);
    }, `case ${i}: renderMarkdown threw`);

    totalElements += assertSafeTree(frag, i);
    totalLinks += frag.querySelectorAll('a').length;
    mathFallbackCount += frag.querySelectorAll('.math-fallback').length;
  }

  const elapsedMs = performance.now() - start;
  assert.ok(
    elapsedMs < MAX_DURATION_MS,
    `fuzz suite took ${elapsedMs.toFixed(1)}ms (budget: ${MAX_DURATION_MS}ms)`,
  );
  assert.ok(totalElements > 0, 'expected fuzz inputs to produce DOM elements');
  assert.ok(totalLinks > 0, 'expected fuzz inputs to produce safe anchor links');
  assert.ok(mathFallbackCount > 0, 'expected fuzz inputs to produce math-fallback nodes');
});

test('renderMarkdown falls back safely when katex.render throws across 100 adversarial inputs', () => {
  const originalKatexDesc = Object.getOwnPropertyDescriptor(globalThis, 'katex');
  Object.defineProperty(globalThis, 'katex', {
    value: {
      render() {
        throw new Error('simulated katex failure');
      },
    },
    configurable: true,
    writable: true,
  });

  try {
    const rand = mulberry32(FUZZ_SEED ^ 0x12345678);
    const inputs = [
      '$$x^2 + y^2$$',
      'inline $a + b$ test',
      '~~~math\n\\frac{a}{b}\n~~~',
      '$$\n\\sum_{i=1}^n x_i\n$$',
    ];
    while (inputs.length < 100) {
      inputs.push(buildAdversarialInput(rand));
    }

    let mathFallbackCount = 0;
    for (let i = 0; i < inputs.length; i++) {
      let frag;
      assert.doesNotThrow(() => {
        frag = globalThis.renderMarkdown(inputs[i]);
      }, `katex-throw case ${i}: renderMarkdown threw`);
      assertSafeTree(frag, i);
      mathFallbackCount += frag.querySelectorAll('.math-fallback').length;
    }

    assert.ok(
      mathFallbackCount > 0,
      'expected throwing katex stub to produce math-fallback nodes',
    );
  } finally {
    if (originalKatexDesc) {
      Object.defineProperty(globalThis, 'katex', originalKatexDesc);
    } else {
      delete globalThis.katex;
    }
  }
});
