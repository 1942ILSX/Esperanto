import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import {fileURLToPath} from 'node:url';
import vm from 'node:vm';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const MARKDOWN_JS_PATH = path.resolve(__dirname, '../static/lib/markdown.js');
const MARKDOWN_SOURCE = fs.readFileSync(MARKDOWN_JS_PATH, 'utf8');

class FakeNode {
  constructor(nodeType, tagName = '') {
    this.nodeType = nodeType;
    this.tagName = tagName;
    this.childNodes = [];
    this.parentNode = null;
    this.attributes = new Map();
    this.className = '';
    this.data = '';
  }

  get firstChild() {
    return this.childNodes.length > 0 ? this.childNodes[0] : null;
  }

  get textContent() {
    if (this.nodeType === 3) {
      return this.data;
    }
    return this.childNodes.map((child) => child.textContent).join('');
  }

  set textContent(value) {
    this.childNodes = [];
    if (value) {
      const text = new FakeNode(3);
      text.data = String(value);
      text.parentNode = this;
      this.childNodes.push(text);
    }
  }

  appendChild(child) {
    if (child.parentNode) {
      child.parentNode.removeChild(child);
    }
    if (child.nodeType === 11) {
      const moved = child.childNodes.slice();
      child.childNodes = [];
      for (const item of moved) {
        item.parentNode = this;
        this.childNodes.push(item);
      }
      return child;
    }
    child.parentNode = this;
    this.childNodes.push(child);
    return child;
  }

  removeChild(child) {
    const idx = this.childNodes.indexOf(child);
    if (idx === -1) {
      throw new Error('Node is not a child');
    }
    this.childNodes.splice(idx, 1);
    child.parentNode = null;
    return child;
  }

  setAttribute(name, value) {
    const str = String(value);
    if (name === 'class') {
      this.className = str;
    }
    this.attributes.set(name, str);
  }

  getAttribute(name) {
    if (name === 'class') {
      return this.className || null;
    }
    return this.attributes.has(name) ? this.attributes.get(name) : null;
  }
}

function createFakeDocument() {
  return {
    createElement(tag) {
      return new FakeNode(1, String(tag).toUpperCase());
    },
    createTextNode(text) {
      const node = new FakeNode(3);
      node.data = String(text);
      return node;
    },
    createDocumentFragment() {
      return new FakeNode(11);
    },
  };
}

function loadRenderer({katex} = {}) {
  const document = createFakeDocument();
  const sandbox = {
    document,
    URL,
  };
  if (katex !== undefined) {
    sandbox.katex = katex;
  }
  sandbox.window = sandbox;
  sandbox.globalThis = sandbox;
  const beforeKeys = new Set(Object.keys(sandbox));
  vm.runInNewContext(MARKDOWN_SOURCE, sandbox, {filename: 'markdown.js'});
  const addedKeys = Object.keys(sandbox).filter((k) => !beforeKeys.has(k));
  return {
    renderMarkdown: sandbox.window.renderMarkdown,
    addedKeys,
  };
}

function findAll(root, predicate) {
  const results = [];
  const walk = (node) => {
    for (const child of node.childNodes) {
      if (predicate(child)) {
        results.push(child);
      }
      walk(child);
    }
  };
  walk(root);
  return results;
}

function findByTag(root, tag) {
  const upper = tag.toUpperCase();
  return findAll(root, (node) => node.nodeType === 1 && node.tagName === upper);
}

test('static security check forbids raw HTML and dynamic execution APIs', () => {
  const forbidden = [
    'innerHTML',
    'outerHTML',
    'insertAdjacentHTML',
    'document.write',
    'DOMParser',
    'eval(',
    'new Function',
  ];
  for (const token of forbidden) {
    assert.equal(
      MARKDOWN_SOURCE.includes(token),
      false,
      `markdown.js must not contain ${token}`,
    );
  }
});

test('attaches only renderMarkdown onto global scope', () => {
  const {renderMarkdown, addedKeys} = loadRenderer();
  assert.equal(typeof renderMarkdown, 'function');
  assert.deepEqual(addedKeys, ['renderMarkdown']);
  const empty = renderMarkdown('');
  assert.equal(empty.nodeType, 11);
  assert.equal(empty.childNodes.length, 0);
  assert.equal(renderMarkdown(null).childNodes.length, 0);
});

test('raw HTML tags become literal text nodes', () => {
  const {renderMarkdown} = loadRenderer();
  const input = [
    '<script>alert(1)</script>',
    '',
    '<img src=x onerror=alert(1)>',
    '',
    '<svg onload=alert(1)></svg>',
  ].join('\n');
  const frag = renderMarkdown(input);
  assert.equal(findByTag(frag, 'script').length, 0);
  assert.equal(findByTag(frag, 'img').length, 0);
  assert.equal(findByTag(frag, 'svg').length, 0);
  assert.match(frag.textContent, /<script>alert\(1\)<\/script>/);
  assert.match(frag.textContent, /<img src=x onerror=alert\(1\)>/);
  assert.match(frag.textContent, /<svg onload=alert\(1\)><\/svg>/);
});

test('dangerous URL schemes are neutralized to plain text', () => {
  const {renderMarkdown} = loadRenderer();
  const urls = [
    'javascript:alert(1)',
    'JaVaScRiPt:alert(1)',
    'java\tscript:alert(1)',
    'java\nscript:alert(1)',
    'data:text/html,<script>alert(1)</script>',
    'vbscript:msgbox(1)',
    '//evil.com/path',
    'file:///etc/passwd',
    'blob:https://example.org/uuid',
    '../secret',
  ];
  for (const url of urls) {
    const frag = renderMarkdown(`[click](${url})`);
    assert.equal(findByTag(frag, 'a').length, 0, `URL should be rejected: ${url}`);
    assert.equal(findByTag(frag, 'script').length, 0);
    assert.match(frag.textContent, /click/);
  }
});

test('safe links emit target and noopener noreferrer', () => {
  const {renderMarkdown} = loadRenderer();
  const frag = renderMarkdown(
    '[Ex](https://example.org) [Local](http://127.0.0.1:8080) [Mail](mailto:a@example.org)',
  );
  const links = findByTag(frag, 'a');
  assert.equal(links.length, 3);
  assert.equal(links[0].getAttribute('href'), 'https://example.org/');
  assert.equal(links[1].getAttribute('href'), 'http://127.0.0.1:8080/');
  assert.equal(links[2].getAttribute('href'), 'mailto:a@example.org');
  for (const link of links) {
    assert.equal(link.getAttribute('target'), '_blank');
    assert.equal(link.getAttribute('rel'), 'noopener noreferrer');
  }
});

test('http/https links with embedded credentials are rejected', () => {
  const {renderMarkdown} = loadRenderer();
  const urls = [
    'https://trusted.example@evil.test/login',
    'https://user:pass@evil.test/login',
    'http://:pass@evil.test/login',
    'https://trusted.example:443@evil.test/',
  ];
  for (const url of urls) {
    const frag = renderMarkdown(`[sign in](${url})`);
    assert.equal(findByTag(frag, 'a').length, 0, `URL with credentials should be rejected: ${url}`);
    assert.match(frag.textContent, /sign in/);
  }
  const okFrag = renderMarkdown('[profile](https://example.org/@alice?email=a@b.test)');
  const okLinks = findByTag(okFrag, 'a');
  assert.equal(okLinks.length, 1);
  assert.equal(okLinks[0].getAttribute('href'), 'https://example.org/@alice?email=a@b.test');
});

test('images never emit img elements and render muted placeholder text', () => {
  const {renderMarkdown} = loadRenderer();
  const frag = renderMarkdown(
    '![alt](https://evil.test/track.png) ![](https://evil.test/pixel.png)',
  );
  assert.equal(findByTag(frag, 'img').length, 0);
  const spans = findByTag(frag, 'span');
  assert.equal(spans.length, 2);
  assert.equal(spans[0].className, 'muted');
  assert.equal(spans[0].textContent, '[Image: alt]');
  assert.equal(spans[1].className, 'muted');
  assert.equal(spans[1].textContent, '[Image]');
});

test('headings, paragraphs, horizontal rules, and nested blockquotes', () => {
  const {renderMarkdown} = loadRenderer();
  const input = [
    '# H1 mapped',
    '## H2 mapped',
    '### Subhead',
    '#### Detail',
    '##### Fifth',
    '###### H6 mapped',
    '',
    'Line one',
    'Line two',
    '',
    '---',
    '',
    '> Outer',
    '> > Inner quote',
  ].join('\n');
  const frag = renderMarkdown(input);
  assert.equal(findByTag(frag, 'h1').length, 0);
  assert.equal(findByTag(frag, 'h2')[0].textContent, 'H1 mapped');
  assert.equal(findByTag(frag, 'h3')[0].textContent, 'H2 mapped');
  assert.deepEqual(findByTag(frag, 'h6').map((h) => h.textContent), ['Fifth', 'H6 mapped']);
  const p = findByTag(frag, 'p')[0];
  assert.equal(findByTag(p, 'br').length, 1);
  assert.equal(findByTag(frag, 'hr').length, 1);
  const outer = findByTag(frag, 'blockquote')[0];
  const inner = findByTag(outer, 'blockquote')[0];
  assert.equal(inner.textContent, 'Inner quote');
});

test('pasted sections retain relative nesting below the project post title', () => {
  const {renderMarkdown} = loadRenderer();
  const fragment = renderMarkdown('## Intro\n#### Detail\n#### Note\n## Result');
  assert.deepEqual(findByTag(fragment, 'h2').map((h) => h.textContent), ['Intro', 'Result']);
  assert.deepEqual(findByTag(fragment, 'h3').map((h) => h.textContent), ['Detail', 'Note']);
});

test('unordered and ordered lists support nesting and start attribute', () => {
  const {renderMarkdown} = loadRenderer();
  const input = [
    '- First',
    '  - Nested A',
    '  - Nested B',
    '- Second',
    '',
    '3. Three',
    '4. Four',
  ].join('\n');
  const frag = renderMarkdown(input);
  const uls = findByTag(frag, 'ul');
  assert.equal(uls.length, 2);
  assert.equal(findByTag(uls[1], 'li').length, 2);
  assert.equal(uls[1].textContent, 'Nested ANested B');
  const ol = findByTag(frag, 'ol')[0];
  assert.equal(ol.getAttribute('start'), '3');
  assert.equal(findByTag(ol, 'li').length, 2);
});

test('GFM pipe table renders alignment classes, code pipes, and Chinese cells', () => {
  const {renderMarkdown} = loadRenderer();
  const input = [
    '| 名称 | 数量 | 备注 |',
    '| :--- | :---: | ---: |',
    '| 苹果 | 3 | `a|b` |',
    '| 香蕉 | 5 | escaped \\| pipe |',
  ].join('\n');
  const frag = renderMarkdown(input);
  const table = findByTag(frag, 'table')[0];
  assert.ok(table);
  const ths = findByTag(table, 'th');
  assert.equal(ths.length, 3);
  assert.equal(ths[0].className, 'align-left');
  assert.equal(ths[0].getAttribute('scope'), 'col');
  assert.equal(ths[1].className, 'align-center');
  assert.equal(ths[2].className, 'align-right');
  assert.equal(ths[0].textContent, '名称');
  const tds = findByTag(table, 'td');
  assert.equal(tds.length, 6);
  assert.equal(tds[0].textContent, '苹果');
  assert.equal(findByTag(tds[2], 'code')[0].textContent, 'a|b');
  assert.equal(tds[5].textContent, 'escaped | pipe');
});

test('fenced code blocks handle Go, sanitized lang, and math fences', () => {
  const calls = [];
  const katex = {
    render(tex, container, options) {
      calls.push({tex, options});
      container.textContent = `rendered:${tex}`;
    },
  };
  const {renderMarkdown} = loadRenderer({katex});
  const input = [
    '```go',
    'fmt.Println("hi")',
    '<script>x</script>',
    '```',
    '',
    '```bad"lang',
    'plain',
    '```',
    '',
    '```math',
    'E = mc^2',
    '```',
  ].join('\n');
  const frag = renderMarkdown(input);
  const pres = findByTag(frag, 'pre');
  assert.equal(pres.length, 2);
  const goCode = findByTag(pres[0], 'code')[0];
  assert.equal(goCode.className, 'language-go');
  assert.equal(goCode.textContent, 'fmt.Println("hi")\n<script>x</script>');
  assert.equal(findByTag(frag, 'script').length, 0);
  const badCode = findByTag(pres[1], 'code')[0];
  assert.equal(badCode.className, '');
  assert.equal(calls.length, 1);
  assert.equal(calls[0].tex, 'E = mc^2');
  assert.equal(calls[0].options.displayMode, true);
  assert.equal(calls[0].options.trust, false);
  assert.equal(calls[0].options.output, 'htmlAndMathml');
});

test('inline and display math pass hardened KaTeX options', () => {
  const calls = [];
  const katex = {
    render(tex, container, options) {
      calls.push({tex, options});
      container.textContent = `[math:${tex}]`;
    },
  };
  const {renderMarkdown} = loadRenderer({katex});
  const input = [
    'Time $O(n \\log n)$ and 复杂度$x^2$为常数。',
    '',
    '$$a^2 + b^2 = c^2$$',
    '',
    '$$',
    '\\sum_{i=1}^n i',
    '$$',
  ].join('\n');
  const frag = renderMarkdown(input);
  assert.equal(calls.length, 4);
  assert.equal(calls[0].tex, 'O(n \\log n)');
  assert.equal(calls[0].options.displayMode, false);
  assert.equal(calls[1].tex, 'x^2');
  assert.equal(calls[1].options.displayMode, false);
  assert.equal(calls[2].tex, 'a^2 + b^2 = c^2');
  assert.equal(calls[2].options.displayMode, true);
  assert.equal(calls[3].tex, '\\sum_{i=1}^n i');
  assert.equal(calls[3].options.displayMode, true);

  for (const call of calls) {
    assert.deepEqual(
      {
        throwOnError: call.options.throwOnError,
        strict: call.options.strict,
        trust: call.options.trust,
        maxSize: call.options.maxSize,
        maxExpand: call.options.maxExpand,
        output: call.options.output,
        errorColor: call.options.errorColor,
      },
      {
        throwOnError: false,
        strict: 'ignore',
        trust: false,
        maxSize: 10,
        maxExpand: 100,
        output: 'htmlAndMathml',
        errorColor: 'var(--danger)',
      },
    );
  }
});

test('missing or throwing katex falls back to safe code elements', () => {
  const missing = loadRenderer();
  const frag1 = missing.renderMarkdown('inline $x^2$\n\n$$\ny^2\n$$');
  const inlineFb = findByTag(frag1, 'code').find(
    (node) => node.className === 'math-fallback',
  );
  const blockPre = findByTag(frag1, 'pre').find(
    (node) => node.className === 'math-fallback',
  );
  assert.ok(inlineFb);
  assert.equal(inlineFb.textContent, 'x^2');
  assert.ok(blockPre);
  assert.equal(blockPre.textContent, 'y^2');

  const throwing = loadRenderer({
    katex: {
      render() {
        throw new Error('boom');
      },
    },
  });
  const frag2 = throwing.renderMarkdown('$z$');
  const fb = findByTag(frag2, 'code')[0];
  assert.equal(fb.className, 'math-fallback');
  assert.equal(fb.textContent, 'z');
});

test('currency amounts, escaped dollar signs, and word-adjacent dollars are not math', () => {
  const calls = [];
  const katex = {
    render(tex) {
      calls.push(tex);
    },
  };
  const {renderMarkdown} = loadRenderer({katex});
  const samples = [
    '$100 and $200',
    'Price is $100$200 today',
    '价格是$50到$100',
    'Escaped \\$x$ literal',
    'Word a$b$c literal',
    'Double $$x^2$$ and more text',
  ];
  for (const sample of samples) {
    renderMarkdown(sample);
  }
  assert.deepEqual(calls, []);
});

test('inline formatting respects escapes, code spans, and underscore boundaries', () => {
  const {renderMarkdown} = loadRenderer();
  const frag = renderMarkdown(
    'foo_bar_baz **bold** *em* ***both*** ~~gone~~ \\*lit\\* `` code `inner` ``',
  );
  assert.match(frag.textContent, /foo_bar_baz/);
  assert.equal(findByTag(frag, 'strong')[0].textContent, 'bold');
  assert.equal(findByTag(frag, 'em')[0].textContent, 'em');
  const both = findByTag(frag, 'strong')[1];
  assert.equal(findByTag(both, 'em')[0].textContent, 'both');
  assert.equal(findByTag(frag, 'del')[0].textContent, 'gone');
  assert.match(frag.textContent, /\*lit\*/);
  assert.equal(findByTag(frag, 'code')[0].textContent, 'code `inner`');
});

test('internal references linkify in prose and Chinese while respecting boundaries', () => {
  const {renderMarkdown} = loadRenderer();
  const frag = renderMarkdown(
    '见P0001与I001。参考P12345和I9999！跳过fooP0001、P0001bar、AP0001、P001、`P0001`、$I001$、[P0002](https://example.org)。',
  );
  const links = findByTag(frag, 'a');
  const refLinks = links.filter((a) => a.className === 'ref-link');
  assert.equal(refLinks.length, 4);
  assert.deepEqual(
    refLinks.map((a) => [a.getAttribute('data-ref'), a.getAttribute('href'), a.textContent]),
    [
      ['P0001', '#post/P0001', 'P0001'],
      ['I001', '#item/I001', 'I001'],
      ['P12345', '#post/P12345', 'P12345'],
      ['I9999', '#item/I9999', 'I9999'],
    ],
  );
  assert.equal(findByTag(frag, 'code')[0].textContent, 'P0001');
});

test('unclosed display math delimiters stay literal and do not swallow following blocks', () => {
  const calls = [];
  const katex = {
    render(tex, container, options) {
      calls.push({tex, options});
      container.textContent = `[math:${tex}]`;
    },
  };
  const {renderMarkdown} = loadRenderer({katex});

  const frag1 = renderMarkdown('$$100 budget note\nSee P0001');
  assert.equal(calls.length, 0);
  assert.match(frag1.textContent, /\$\$100 budget note/);
  const refLinks = findByTag(frag1, 'a').filter((a) => a.className === 'ref-link');
  assert.equal(refLinks.length, 1);
  assert.equal(refLinks[0].getAttribute('href'), '#post/P0001');
  assert.equal(refLinks[0].textContent, 'P0001');

  const frag2 = renderMarkdown('Intro\n$$\nunclosed math\n\n# Heading');
  assert.equal(calls.length, 0);
  assert.match(frag2.textContent, /\$\$/);
  assert.match(frag2.textContent, /unclosed math/);
  const headings = findByTag(frag2, 'h2');
  assert.equal(headings.length, 1);
  assert.equal(headings[0].textContent, 'Heading');

  const frag3 = renderMarkdown(
    '$$a^2$$\n\n$$\na+b\n$$\n\n$$a +\nb$$',
  );
  assert.equal(calls.length, 3);
  assert.deepEqual(
    calls.map((c) => [c.tex, c.options.displayMode]),
    [
      ['a^2', true],
      ['a+b', true],
      ['a +\nb', true],
    ],
  );
  assert.equal(findByTag(frag3, 'div').filter((d) => d.className === 'math-block').length, 3);
});

test('unclosed display math does not cross fences or single-line math', () => {
  const calls = [];
  const katex = {
    render(tex, container, options) {
      calls.push({tex, options});
      container.textContent = `[math:${tex}]`;
    },
  };
  const {renderMarkdown} = loadRenderer({katex});

  const fenceInput = '$$100 budget note\nSome text\n\n```\n$$\n```';
  const fenceFrag = renderMarkdown(fenceInput);
  assert.equal(calls.length, 0);
  const pres = findByTag(fenceFrag, 'pre');
  assert.equal(pres.length, 1);
  const code = findByTag(pres[0], 'code')[0];
  assert.ok(code);
  assert.equal(code.textContent, '$$');
  const fenceP = findByTag(fenceFrag, 'p')[0];
  assert.ok(fenceP);
  assert.match(fenceP.textContent, /\$\$100 budget note/);

  const singleInput = '$$100 budget note\n$$x^2$$';
  const singleFrag = renderMarkdown(singleInput);
  assert.equal(calls.length, 1);
  assert.equal(calls[0].tex, 'x^2');
  assert.equal(calls[0].options.displayMode, true);
  const singleP = findByTag(singleFrag, 'p')[0];
  assert.ok(singleP);
  assert.equal(singleP.textContent, '$$100 budget note');

  // Vertical tab after closing $$ must not satisfy [ \t]*.
  const vtabFrag = renderMarkdown('$$\na+b\n$$\v');
  assert.equal(calls.length, 1);
  assert.match(vtabFrag.textContent, /a\+b/);
});

test('unclosed $$ resets at blank line before later display math', () => {
  const calls = [];
  const katex = {
    render(tex, container, options) {
      calls.push({tex, options});
      container.textContent = `[math:${tex}]`;
    },
  };
  const {renderMarkdown} = loadRenderer({katex});
  const input = [
    'Alpha beta gamma selected phrase for review check.',
    '',
    '$$100 budget note without closing delimiter',
    '',
    'See P0002 for details.',
    '',
    '$$',
    '\\sum_{k=1}^n k = \\frac{n(n+1)}{2}',
    '$$',
  ].join('\n');

  const frag = renderMarkdown(input);
  const paragraphs = findByTag(frag, 'p');
  const noteParagraph = paragraphs.find((p) =>
    p.textContent.includes('$$100 budget note without closing delimiter'),
  );
  assert.ok(noteParagraph);
  const mathBlocks = findByTag(frag, 'div').filter(
    (d) => d.className === 'math-block',
  );
  assert.equal(mathBlocks.length, 1);
  assert.equal(
    mathBlocks[0].textContent.includes('$$100 budget note'),
    false,
  );
  const refLinks = findByTag(frag, 'a').filter(
    (a) => a.className === 'ref-link',
  );
  assert.equal(refLinks.length, 1);
  assert.equal(refLinks[0].getAttribute('href'), '#post/P0002');
  assert.equal(refLinks[0].textContent, 'P0002');
  assert.equal(calls.length, 1);
  assert.equal(calls[0].tex, '\\sum_{k=1}^n k = \\frac{n(n+1)}{2}');
  assert.equal(calls[0].options.displayMode, true);
});

test('many unclosed display math lines render in linear time', () => {
  const calls = [];
  const katex = {
    render(tex) {
      calls.push(tex);
    },
  };
  const {renderMarkdown} = loadRenderer({katex});
  const input = '$$x\n'.repeat(10000);
  const start = performance.now();
  const frag = renderMarkdown(input);
  const elapsedMs = performance.now() - start;
  assert.equal(calls.length, 0);
  assert.ok(findByTag(frag, 'p').length > 0);
  assert.ok(
    elapsedMs < 250,
    `10,000 unclosed $$x lines took ${elapsedMs.toFixed(1)}ms (budget: 250ms)`,
  );
});

test('deeply nested inline delimiters cap recursion depth and preserve text', () => {
  const maxElementDepth = (node) => {
    let max = 0;
    for (const child of node.childNodes) {
      if (child.nodeType === 1) {
        max = Math.max(max, 1 + maxElementDepth(child));
      }
    }
    return max;
  };

  const {renderMarkdown} = loadRenderer();
  const MAX_NESTING_DEPTH = 32;
  const samples = [
    {input: '**'.repeat(500) + 'core' + '**'.repeat(500), hitsCap: true},
    {input: '*'.repeat(500) + 'core' + '*'.repeat(500), hitsCap: true},
    {input: '~~a '.repeat(500) + 'core' + '~~'.repeat(500), hitsCap: true},
    {input: '__'.repeat(500) + 'core' + '__'.repeat(500), hitsCap: true},
    {input: '_'.repeat(500) + 'core' + '_'.repeat(500), hitsCap: true},
    {
      input: '~~' + '**'.repeat(500) + 'core' + '**'.repeat(500) + '~~',
      hitsCap: true,
    },
    {
      input: '[' + '~~a '.repeat(5) + '_' + '**'.repeat(100) + 'core' +
          '**'.repeat(100) + '_' + '~~'.repeat(5) + '](https://example.org)',
      hitsCap: true,
    },
  ];

  for (const {input, hitsCap} of samples) {
    let frag;
    assert.doesNotThrow(() => {
      frag = renderMarkdown(input);
    });
    const p = findByTag(frag, 'p')[0];
    assert.ok(p);
    const depth = maxElementDepth(p);
    assert.ok(
      depth <= MAX_NESTING_DEPTH + 1,
      `inline depth ${depth} exceeded cap ${MAX_NESTING_DEPTH + 1}`,
    );
    if (hitsCap) {
      assert.equal(
        depth,
        MAX_NESTING_DEPTH + 1,
        `expected inline recursion cap ${MAX_NESTING_DEPTH + 1}, got ${depth}`,
      );
    }
    assert.match(frag.textContent, /core/);
  }

  // Verify the pure <del> chain hits MAX_NESTING_DEPTH + 1 (33) <del> tags.
  const delFrag = renderMarkdown('~~a '.repeat(500) + 'core' + '~~'.repeat(500));
  let cur = findByTag(delFrag, 'p')[0];
  let delDepth = 0;
  while (cur) {
    const nextDel = cur.childNodes.find(
      (child) => child.nodeType === 1 && child.tagName === 'DEL',
    );
    if (!nextDel) break;
    delDepth++;
    cur = nextDel;
  }
  assert.equal(delDepth, MAX_NESTING_DEPTH + 1);

  // Verify combined <a> + <del> + <strong> + <em> stays capped cleanly.
  const combo = '[' + '~~a '.repeat(5) + '_' + '**'.repeat(100) + 'core' +
      '**'.repeat(100) + '_' + '~~'.repeat(5) + '](https://example.org)';
  const comboFrag = renderMarkdown(combo);
  const comboP = findByTag(comboFrag, 'p')[0];
  assert.equal(findByTag(comboP, 'a').length, 1);
  assert.ok(findByTag(comboP, 'del').length > 0);
  assert.ok(findByTag(comboP, 'strong').length > 0);
  assert.ok(findByTag(comboP, 'em').length > 0);
  assert.equal(maxElementDepth(comboP), MAX_NESTING_DEPTH + 1);
});

test('inline scanners handle adversarial unmatched delimiters in linear time', () => {
  const {renderMarkdown} = loadRenderer();
  const cases = [
    ['$a '.repeat(15000), '$a '],
    ['*a** '.repeat(10000), '*a** '],
    ['_a__ '.repeat(4000), '_a__ '],
    ['['.repeat(50000), '[[[['],
    ['!['.repeat(25000), '![!['],
    ['~~a '.repeat(10000), '~~a '],
    ['[]('.repeat(25000), '[]('],
  ];
  for (const [input, snippet] of cases) {
    const start = performance.now();
    const frag = renderMarkdown(input);
    const elapsedMs = performance.now() - start;
    const p = findByTag(frag, 'p')[0];
    assert.ok(p, `expected <p> for input starting with ${snippet}`);
    assert.equal(findByTag(frag, 'script').length, 0);
    assert.ok(p.textContent.includes(snippet));
    assert.ok(
      elapsedMs < 500,
      `input starting with ${JSON.stringify(snippet)} (len=${input.length}) took ${elapsedMs.toFixed(1)}ms (budget: 500ms)`,
    );
  }
});

test('precomputed inline scanners preserve tricky delimiter edge cases', () => {
  const {renderMarkdown} = loadRenderer();

  // Emphasis runs inside triple/quad/quint delimiters and code spans.
  const emFrag = renderMarkdown(
    'a***b***c ****d**** a*****b*****c *x `y*` z* foo_bar_baz _ok_ __big__',
  );
  assert.ok(findByTag(emFrag, 'em').some((n) => n.textContent.includes('y*')));
  assert.ok(findByTag(emFrag, 'em').some((n) => n.textContent === 'ok'));
  assert.ok(findByTag(emFrag, 'strong').some((n) => n.textContent === 'big'));
  assert.match(emFrag.textContent, /foo_bar_baz/);

  // Nested brackets, escaped brackets, code spans inside labels, and balanced parens in URLs.
  const linkFrag = renderMarkdown(
    '[a `]` b](https://example.org/wiki/Foo_(bar)) ![alt [1]](https://evil.test/a.png) [bad\\](https://evil.test) [ok](https://example.org/x)',
  );
  const links = findByTag(linkFrag, 'a');
  assert.equal(links.length, 2);
  assert.equal(links[0].getAttribute('href'), 'https://example.org/wiki/Foo_(bar)');
  assert.equal(links[0].textContent, 'a ] b');
  assert.equal(links[1].getAttribute('href'), 'https://example.org/x');
  assert.equal(findByTag(linkFrag, 'img').length, 0);
  const mutedSpans = findByTag(linkFrag, 'span').filter((s) => s.className === 'muted');
  assert.equal(mutedSpans.length, 1);
  assert.equal(mutedSpans[0].textContent, '[Image: alt [1]]');

  // Unmatched math openers stay literal across a paragraph (memoized failure).
  const katexCalls = [];
  const withKatex = loadRenderer({
    katex: {
      render(tex, container, options) {
        katexCalls.push({tex, options});
        container.setAttribute('data-output', options.output);
        container.textContent = `[${tex}]`;
      },
    },
  });
  const unmatchedFrag = withKatex.renderMarkdown('$a $b $100');
  assert.equal(katexCalls.length, 0);
  assert.match(unmatchedFrag.textContent, /\$a \$b \$100/);

  const mathFrag = withKatex.renderMarkdown('Price $100 and $200.\n\nMath $a$ and $b$.');
  assert.equal(katexCalls.length, 2);
  assert.deepEqual(katexCalls.map((c) => c.tex), ['a', 'b']);
  assert.ok(katexCalls.every((c) => c.options.output === 'htmlAndMathml'));
  assert.match(mathFrag.textContent, /Price \$100 and \$200/);
});

test('bundled KaTeX renders accessible MathML alongside HTML with zero unsafe tags', () => {
  const katexPath = path.resolve(__dirname, '../static/lib/katex.min.js');
  const katexSource = fs.readFileSync(katexPath, 'utf8');
  const makeKatexNode = (tag) => {
    const node = new FakeNode(1, String(tag).toUpperCase());
    node.style = {};
    return node;
  };
  const domStub = {
    createElement: makeKatexNode,
    createElementNS(_ns, tag) {
      return makeKatexNode(tag);
    },
    createTextNode(text) {
      const node = new FakeNode(3);
      node.data = String(text);
      return node;
    },
    createDocumentFragment() {
      return new FakeNode(11);
    },
    compatMode: 'CSS1Compat',
  };
  const sandbox = {
    document: domStub,
    URL,
    console,
  };
  sandbox.window = sandbox;
  sandbox.globalThis = sandbox;
  vm.runInNewContext(katexSource, sandbox, {filename: 'katex.min.js'});
  vm.runInNewContext(MARKDOWN_SOURCE, sandbox, {filename: 'markdown.js'});

  const frag = sandbox.window.renderMarkdown('Inline $E = mc^2$ and\n\n$$\\frac{1}{2}$$');
  const mathEls = findByTag(frag, 'math');
  assert.equal(mathEls.length, 2, 'expected MathML <math> elements for screen readers');
  const mathmlWrappers = findByTag(frag, 'span').filter(
    (s) => s.className === 'katex-mathml',
  );
  assert.equal(mathmlWrappers.length, 2);
  const htmlWrappers = findByTag(frag, 'span').filter(
    (s) => s.className === 'katex-html',
  );
  assert.equal(htmlWrappers.length, 2);
  assert.equal(findByTag(frag, 'script').length, 0);
  assert.equal(findByTag(frag, 'img').length, 0);
  assert.equal(findByTag(frag, 'iframe').length, 0);
  assert.equal(findByTag(frag, 'object').length, 0);
  assert.equal(findByTag(frag, 'svg').length, 0);

  const errFrag = sandbox.window.renderMarkdown('$$\\unknownmacro$$\n\n$$\\frac{1}$$');
  const coloredSpans = findByTag(errFrag, 'span').filter(
    (s) => s.style && s.style.color === 'var(--danger)',
  );
  assert.ok(coloredSpans.length >= 2, 'expected unknown macro and parse error to use var(--danger)');
  const hardCodedRed = findByTag(errFrag, 'span').filter(
    (s) => s.style && String(s.style.color).includes('cc0000'),
  );
  assert.equal(hardCodedRed.length, 0);
});
