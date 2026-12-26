import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import {test} from 'node:test';
import {fileURLToPath} from 'node:url';

const testDir = path.dirname(fileURLToPath(import.meta.url));
const staticDir = path.resolve(testDir, '../static');

const APP_CSS_FILES = fs.readdirSync(staticDir).filter((name) => name.endsWith('.css')).sort();
const ALL_CSS_FILES = [...APP_CSS_FILES, 'lib/katex.min.css'];
const JS_FILES = [
  ...fs
    .readdirSync(staticDir)
    .filter((name) => name.endsWith('.js'))
    .sort(),
  'lib/markdown.js',
];

// Minimal allowlist of classes intentionally emitted by JS without direct CSS
// rules in our stylesheets. Do NOT add genuinely unstyled UI classes here.
const JS_ONLY_CLASSES = new Set([
  // Semantic wrapper around inline KaTeX output in lib/markdown.js; visual
  // styling is applied by KaTeX's own `.katex` rules inside it.
  'math-inline',
]);

// Minimal allowlist of CSS classes applied dynamically at runtime (via string
// concatenation, array builders, or vendored KaTeX). `extractJsClasses` only
// scans static string literals, so dynamic or variable-bound classes must be
// listed here or appear as static literals elsewhere.
const RUNTIME_CSS_CLASSES = new Set([
  // Avatar hue classes `tone-0`..`tone-5` built in elements.js.
  'tone-0',
  'tone-1',
  'tone-2',
  'tone-3',
  'tone-4',
  'tone-5',
  // Review item status classes built from statusIcons keys in elements.js.
  'open',
  'claimed',
  'responded',
  'resolved',
  // Table alignment classes pushed to `aligns` array in lib/markdown.js.
  'align-left',
  'align-center',
  'align-right',
  // KaTeX runtime classes emitted by lib/katex.min.js.
  'katex-display',
  'katex-error',
]);

// Dynamic class name prefixes constructed at runtime (verified separately
// where finite sets exist).
const DYNAMIC_CLASS_PREFIXES = new Set([
  // Avatar hue classes `tone-0`..`tone-5` built in elements.js.
  'tone-',
  // Code block language class `language-<lang>` read back in elements.js.
  'language-',
]);

function readStatic(relPath) {
  return fs.readFileSync(path.join(staticDir, relPath), 'utf8');
}

function stripCssComments(css) {
  return css.replace(
    /"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|\/\*[\s\S]*?(?:\*\/|$)/g,
    (match) => (match.startsWith('/*') ? ' ' : match),
  );
}

function extractRootVars(uiCss) {
  const cleaned = stripCssComments(uiCss);
  const rootMatch = cleaned.match(/:root\s*\{([^}]*)\}/);
  assert.ok(rootMatch, 'expected a :root block in ui.css');
  return new Set(
    [...rootMatch[1].matchAll(/(--[a-zA-Z0-9_-]+)\s*:/g)].map((m) => m[1]),
  );
}

const REGEX_PREV_PUNCT = new Set([...'([{:;,=!?&|~^+-*%<>/']);

function stripJsComments(source) {
  let out = '';
  let prevToken = '';
  const regexPrevKeywords = new Set([
    'await', 'case', 'delete', 'do', 'else', 'in', 'instanceof', 'new', 'of',
    'return', 'throw', 'typeof', 'void', 'yield',
  ]);
  const canStartRegex = () =>
    !prevToken ||
    REGEX_PREV_PUNCT.has(prevToken) ||
    regexPrevKeywords.has(prevToken);

  let i = 0;
  const templateExprDepths = [];
  const scanTemplate = () => {
    i++;
    while (i < source.length) {
      const cur = source[i];
      if (cur === '\\' && i + 1 < source.length) {
        out += cur + source[++i];
        i++;
        continue;
      }
      if (cur === '$' && source[i + 1] === '{') {
        out += '${';
        i++;
        templateExprDepths.push(0);
        prevToken = '{';
        return;
      }
      out += cur;
      if (cur === '`') {
        prevToken = '`';
        return;
      }
      i++;
    }
    prevToken = '`';
  };

  for (; i < source.length; i++) {
    const ch = source[i];
    const next = source[i + 1];

    if (ch === '/' && next === '/') {
      i += 2;
      while (i < source.length && source[i] !== '\n') i++;
      if (i < source.length && source[i] === '\n') out += '\n';
      continue;
    }
    if (ch === '/' && next === '*') {
      i += 2;
      while (i < source.length && !(source[i] === '*' && source[i + 1] === '/')) {
        if (source[i] === '\n') out += '\n';
        i++;
      }
      i++;
      out += ' ';
      continue;
    }
    if (ch === '"' || ch === '\'') {
      const quote = ch;
      out += ch;
      i++;
      while (i < source.length) {
        const cur = source[i];
        out += cur;
        if (cur === '\\' && i + 1 < source.length) {
          out += source[++i];
        } else if (cur === quote) {
          break;
        }
        i++;
      }
      prevToken = quote;
      continue;
    }
    if (ch === '`') {
      out += ch;
      scanTemplate();
      continue;
    }
    if (ch === '{' && templateExprDepths.length > 0) {
      templateExprDepths[templateExprDepths.length - 1]++;
    } else if (ch === '}' && templateExprDepths.length > 0) {
      if (templateExprDepths[templateExprDepths.length - 1] > 0) {
        templateExprDepths[templateExprDepths.length - 1]--;
      } else {
        templateExprDepths.pop();
        out += ch;
        scanTemplate();
        continue;
      }
    }
    if (ch === '/' && canStartRegex()) {
      out += ch;
      i++;
      let inClass = false;
      while (i < source.length) {
        const cur = source[i];
        out += cur;
        if (cur === '\\' && i + 1 < source.length) {
          out += source[++i];
        } else if (cur === '[') {
          inClass = true;
        } else if (cur === ']') {
          inClass = false;
        } else if (cur === '/' && !inClass) {
          break;
        } else if (cur === '\n') {
          break;
        }
        i++;
      }
      prevToken = 'REGEX';
      continue;
    }

    if ((ch === '+' && next === '+') || (ch === '-' && next === '-')) {
      out += ch + next;
      i++;
      prevToken = ch + next;
      continue;
    }

    out += ch;
    if (/[A-Za-z0-9_$]/.test(ch)) {
      let word = ch;
      while (i + 1 < source.length && /[A-Za-z0-9_$]/.test(source[i + 1])) {
        word += source[++i];
        out += source[i];
      }
      prevToken = word;
    } else if (!/\s/.test(ch)) {
      prevToken = ch;
    }
  }
  return out;
}

function extractCssClasses(css) {
  const cleaned = css.replace(
    /\/\*[\s\S]*?(?:\*\/|$)|url\(\s*(?:"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|(?:\\.|[^)\\])*)\s*\)|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'/gi,
    '',
  );
  const classes = new Set();
  let buf = '';
  for (let i = 0; i < cleaned.length; i++) {
    const ch = cleaned[i];
    if (ch === '{') {
      const selector = buf.trim();
      if (!selector.startsWith('@')) {
        for (const match of selector.matchAll(/\.([a-zA-Z_-][a-zA-Z0-9_-]*)/g)) {
          classes.add(match[1]);
        }
      }
      buf = '';
    } else if (ch === '}' || ch === ';') {
      buf = '';
    } else {
      buf += ch;
    }
  }
  return classes;
}

function splitClassTokens(raw) {
  return raw
    .split(/\s+/)
    .map((token) => token.trim())
    .filter((token) => token && /^[a-zA-Z_-][a-zA-Z0-9_-]*$/.test(token));
}

function addEmitted(map, raw, source) {
  for (const token of splitClassTokens(raw)) {
    if (DYNAMIC_CLASS_PREFIXES.has(token)) continue;
    if (!map.has(token)) map.set(token, new Set());
    map.get(token).add(source);
  }
}

function splitCallArgs(source, openParenIndex) {
  const args = [];
  let cur = '';
  let depth = 1;
  let quote = null;
  let escape = false;
  for (let i = openParenIndex + 1; i < source.length && depth > 0; i++) {
    const ch = source[i];
    if (quote) {
      cur += ch;
      if (escape) {
        escape = false;
      } else if (ch === '\\') {
        escape = true;
      } else if (ch === quote) {
        quote = null;
      }
      continue;
    }
    if (ch === '/' && source[i + 1] === '/') {
      while (i < source.length && source[i] !== '\n') i++;
      continue;
    }
    if (ch === '/' && source[i + 1] === '*') {
      i += 2;
      while (i < source.length && !(source[i] === '*' && source[i + 1] === '/')) {
        i++;
      }
      i++;
      continue;
    }
    if (ch === '"' || ch === '\'' || ch === '`') {
      quote = ch;
      cur += ch;
    } else if (ch === '(' || ch === '[' || ch === '{') {
      depth++;
      cur += ch;
    } else if (ch === ')' || ch === ']' || ch === '}') {
      depth--;
      if (depth === 0) {
        if (cur.trim() || args.length > 0) args.push(cur.trim());
      } else {
        cur += ch;
      }
    } else if (ch === ',' && depth === 1) {
      args.push(cur.trim());
      cur = '';
    } else {
      cur += ch;
    }
  }
  return args;
}

function extractHtmlClasses(html, file) {
  const emitted = new Map();
  const cleaned = html.replace(/<!--[\s\S]*?-->/g, '');
  for (const match of cleaned.matchAll(/\bclass\s*=\s*(["'])([^"']*)\1/gi)) {
    addEmitted(emitted, match[2], `${file}:class`);
  }
  return emitted;
}

function extractJsClasses(sourceText, file) {
  const source = stripJsComments(sourceText);
  const emitted = new Map();

  // el('tag', 'class1 class2' ...) and el(cond ? 'a' : 'b', 'class1' ...)
  for (const match of source.matchAll(
    /\bel\(\s*(?:['"][^'"]*['"]|[^,\n]+?)\s*,\s*(['"])([^'"]*)\1/g,
  )) {
    addEmitted(emitted, match[2], `${file}:el`);
  }

  // el(tag, cond ? 'classA' : 'classB', ...)
  for (const match of source.matchAll(
    /\bel\(\s*(?:['"][^'"]*['"]|[^,\n]+?)\s*,\s*[^,?\n;]+\?\s*(['"])([^'"]*)\1\s*:\s*(['"])([^'"]*)\3/g,
  )) {
    addEmitted(emitted, match[2], `${file}:el-ternary`);
    addEmitted(emitted, match[4], `${file}:el-ternary`);
  }

  // el(tag, 'prefix ' + (cond ? 'a' : 'b') ...)
  for (const match of source.matchAll(
    /\bel\(\s*(?:['"][^'"]*['"]|[^,\n]+?)\s*,\s*(['"])([^'"]*)\1\s*\+\s*\(([^)]+)\)/g,
  )) {
    addEmitted(emitted, match[2], `${file}:el-concat`);
    for (const q of match[3].matchAll(/\?\s*(['"])([^'"]*)\1\s*:\s*(['"])([^'"]*)\3/g)) {
      addEmitted(emitted, q[2], `${file}:el-concat`);
      addEmitted(emitted, q[4], `${file}:el-concat`);
    }
  }

  // button(label, click, glyph, classes) — scan 4th argument literal classes.
  for (const match of source.matchAll(/\bbutton\s*\(/g)) {
    const before = source.slice(Math.max(0, match.index - 12), match.index);
    if (/\bfunction\s+$/.test(before) || before.endsWith('.')) continue;
    const openParen = match.index + match[0].length - 1;
    const args = splitCallArgs(source, openParen);
    if (args.length < 4) continue;
    const classArg = args[3];
    const lit = classArg.match(/^(['"])([^'"]*)\1$/);
    if (lit) {
      addEmitted(emitted, lit[2], `${file}:button`);
      continue;
    }
    const tern = classArg.match(
      /^[^?]+\?\s*(['"])([^'"]*)\1\s*:\s*(['"])([^'"]*)\3$/,
    );
    if (tern) {
      addEmitted(emitted, tern[2], `${file}:button-ternary`);
      addEmitted(emitted, tern[4], `${file}:button-ternary`);
    }
  }

  // classList.add('a', 'b')
  for (const match of source.matchAll(/classList\.add\(([^)]*)\)/g)) {
    for (const q of match[1].matchAll(/(['"])([^'"]+)\1/g)) {
      addEmitted(emitted, q[2], `${file}:classList`);
    }
  }

  // classList.toggle('a', cond) — only extract the first argument.
  for (const match of source.matchAll(
    /classList\.toggle\(\s*(['"])([^'"]+)\1(?:\s*,|\s*\))/g,
  )) {
    addEmitted(emitted, match[2], `${file}:classList`);
  }

  // node.className = 'a b'
  for (const match of source.matchAll(/\.className\s*=\s*(['"])([^'"]*)\1/g)) {
    addEmitted(emitted, match[2], `${file}:className`);
  }

  // node.className = cond ? 'a' : 'b'
  for (const match of source.matchAll(
    /\.className\s*=\s*[^?\n;]+\?\s*(['"])([^'"]*)\1\s*:\s*(['"])([^'"]*)\3/g,
  )) {
    addEmitted(emitted, match[2], `${file}:className-ternary`);
    addEmitted(emitted, match[4], `${file}:className-ternary`);
  }

  // setAttribute('class', 'a b')
  for (const match of source.matchAll(
    /setAttribute\(\s*(['"])class\1\s*,\s*(['"])([^'"]*)\2/g,
  )) {
    addEmitted(emitted, match[3], `${file}:setAttribute`);
  }

  return emitted;
}

test('all CSS custom properties referenced in app stylesheets are defined in :root', () => {
  const rootVars = extractRootVars(readStatic('ui.css'));
  assert.ok(rootVars.size > 0, 'expected custom properties in :root');

  const undefinedRefs = [];
  for (const file of APP_CSS_FILES) {
    const cleaned = stripCssComments(readStatic(file));
    const used = new Set(
      [...cleaned.matchAll(/var\(\s*(--[a-zA-Z0-9_-]+)/g)].map((m) => m[1]),
    );
    for (const name of used) {
      if (!rootVars.has(name)) {
        undefinedRefs.push(`${file}: ${name}`);
      }
    }
  }

  assert.deepEqual(undefinedRefs, []);
});

test('all :root CSS custom properties are referenced in app stylesheets', () => {
  const rootVars = extractRootVars(readStatic('ui.css'));
  assert.ok(rootVars.size > 0, 'expected custom properties in :root');

  const usedVars = new Set();
  for (const file of APP_CSS_FILES) {
    const cleaned = stripCssComments(readStatic(file));
    for (const match of cleaned.matchAll(/var\(\s*(--[a-zA-Z0-9_-]+)/g)) {
      usedVars.add(match[1]);
    }
  }

  const unusedVars = [...rootVars].filter((name) => !usedVars.has(name)).sort();
  assert.deepEqual(
    unusedVars,
    [],
    `unused :root CSS custom properties found: ${unusedVars.join(', ')}`,
  );
});

const RAWTEXT_RCDATA_TAGS = new Set(['script', 'style', 'textarea', 'title']);

function skipHtmlComment(src, start) {
  if (src.startsWith('<!-->', start)) return start + 5;
  if (src.startsWith('<!--->', start)) return start + 6;
  const commentEndRe = /--!?>/g;
  commentEndRe.lastIndex = start + 4;
  const endMatch = commentEndRe.exec(src);
  return endMatch ? endMatch.index + endMatch[0].length : src.length;
}

function stripHtmlComments(html) {
  const src = String(html);
  let out = '';
  let i = 0;
  while (i < src.length) {
    const start = src.indexOf('<!--', i);
    if (start === -1) {
      out += src.slice(i);
      break;
    }
    out += src.slice(i, start);
    i = skipHtmlComment(src, start);
  }
  return out;
}

function findInlineEventHandlers(html) {
  const src = String(html);
  const inlineHandlers = [];
  let i = 0;

  while (i < src.length) {
    if (src.startsWith('<!--', i)) {
      i = skipHtmlComment(src, i);
      continue;
    }
    if (src[i] !== '<' || i + 1 >= src.length || !/[A-Za-z]/.test(src[i + 1])) {
      i++;
      continue;
    }
    // Skip '<' and opening tag name.
    i++;
    const tagStart = i;
    while (i < src.length && !/[\s/>]/.test(src[i])) {
      i++;
    }
    const tagName = src.slice(tagStart, i).toLowerCase();
    // Parse attributes until '>' or EOF.
    while (i < src.length) {
      while (i < src.length && /[\s/]/.test(src[i])) {
        i++;
      }
      if (i >= src.length) break;
      if (src[i] === '>') {
        i++;
        if (RAWTEXT_RCDATA_TAGS.has(tagName)) {
          const closeRe = new RegExp(`</${tagName}(?=[\\s/>])`, 'gi');
          closeRe.lastIndex = i;
          const closeMatch = closeRe.exec(src);
          if (closeMatch) {
            const gt = src.indexOf('>', closeMatch.index + closeMatch[0].length);
            i = gt === -1 ? src.length : gt + 1;
          } else {
            i = src.length;
          }
        }
        break;
      }

      // Consume the first character unconditionally (even '=') for forward progress.
      const nameStart = i;
      i++;
      while (i < src.length && !/[\s=/>]/.test(src[i])) {
        i++;
      }
      const attrName = src.slice(nameStart, i);

      while (i < src.length && /\s/.test(src[i])) {
        i++;
      }
      if (i >= src.length || src[i] !== '=') {
        // Boolean attribute (no value).
        continue;
      }

      // Consume '=' and record inline event handler attributes.
      i++;
      if (/^on[a-z]+$/i.test(attrName)) {
        inlineHandlers.push(attrName);
      }

      while (i < src.length && /\s/.test(src[i])) {
        i++;
      }
      if (i >= src.length) break;

      if (src[i] === '"' || src[i] === '\'') {
        const quote = src[i++];
        while (i < src.length && src[i] !== quote) {
          i++;
        }
        if (i < src.length) i++;
      } else {
        // Unquoted value: quotes inside are literal characters; whitespace or '>' ends it.
        while (i < src.length && !/[\s>]/.test(src[i])) {
          i++;
        }
      }
    }
  }
  return inlineHandlers;
}

test('index.html has no inline scripts or event handlers and assets have no external URLs', () => {
  const html = readStatic('index.html');

  const htmlNoComments = stripHtmlComments(html);

  const inlineScripts = [];
  for (const match of htmlNoComments.matchAll(/<script\b([^>]*)>([\s\S]*?)<\/script>/gi)) {
    if (match[2].trim().length > 0) {
      inlineScripts.push(match[0].slice(0, 80));
    }
  }
  assert.deepEqual(inlineScripts, [], 'index.html must not contain inline script bodies');

  const inlineHandlers = findInlineEventHandlers(html);
  assert.deepEqual(inlineHandlers, [], 'index.html must not contain inline event handlers');

  const externalUrls = [];
  for (const file of ['index.html', ...APP_CSS_FILES]) {
    const text = readStatic(file);
    for (const match of text.matchAll(/(?:https?:)?\/\/[^\s'"<>)]+/gi)) {
      externalUrls.push(`${file}: ${match[0]}`);
    }
  }
  assert.deepEqual(externalUrls, [], 'static HTML/CSS must not reference external URLs');
});

test('emitted JS classes are styled in CSS or listed in JS_ONLY_CLASSES', () => {
  const definedClasses = new Set();
  for (const file of ALL_CSS_FILES) {
    for (const cls of extractCssClasses(readStatic(file))) {
      definedClasses.add(cls);
    }
  }

  // Verify finite dynamic class sets emitted via string concatenation.
  const requiredDynamic = [
    'tone-0',
    'tone-1',
    'tone-2',
    'tone-3',
    'tone-4',
    'tone-5',
    'open',
    'claimed',
    'responded',
    'resolved',
  ];
  const missingDynamic = requiredDynamic.filter((cls) => !definedClasses.has(cls));
  assert.deepEqual(missingDynamic, [], 'dynamic avatar/status classes must be styled in CSS');

  const allEmitted = new Map();
  for (const [cls, sources] of extractHtmlClasses(readStatic('index.html'), 'index.html')) {
    if (!allEmitted.has(cls)) allEmitted.set(cls, new Set());
    for (const src of sources) allEmitted.get(cls).add(src);
  }
  for (const file of JS_FILES) {
    for (const [cls, sources] of extractJsClasses(readStatic(file), file)) {
      if (!allEmitted.has(cls)) allEmitted.set(cls, new Set());
      for (const src of sources) allEmitted.get(cls).add(src);
    }
  }

  const unstyled = [];
  for (const [cls, sources] of [...allEmitted.entries()].sort()) {
    if (!definedClasses.has(cls) && !JS_ONLY_CLASSES.has(cls)) {
      unstyled.push(`${cls} (${[...sources].sort().join(', ')})`);
    }
  }

  assert.deepEqual(
    unstyled,
    [],
    `unstyled JS/HTML classes found: ${unstyled.join('; ')}`,
  );
});

test('all classes in app stylesheets are referenced in HTML, JS, or RUNTIME_CSS_CLASSES', () => {
  const referenced = new Set();
  for (const [cls] of extractHtmlClasses(readStatic('index.html'), 'index.html')) {
    referenced.add(cls);
  }
  for (const file of JS_FILES) {
    for (const [cls] of extractJsClasses(readStatic(file), file)) {
      referenced.add(cls);
    }
  }

  const definedByClass = new Map();
  for (const file of APP_CSS_FILES) {
    const css = readStatic(file);
    for (const cls of extractCssClasses(css)) {
      if (!definedByClass.has(cls)) definedByClass.set(cls, []);
      definedByClass.get(cls).push(file);
    }
  }

  const unused = [];
  for (const [cls, files] of [...definedByClass.entries()].sort()) {
    if (!referenced.has(cls) && !RUNTIME_CSS_CLASSES.has(cls)) {
      unused.push(`${cls} (${files.join(', ')})`);
    }
  }
  assert.deepEqual(
    unused,
    [],
    `unused CSS classes found in app stylesheets: ${unused.join('; ')}`,
  );

  // Guard against stale allowlist entries and verify runtime sources still emit them.
  const staleAllowlist = [...RUNTIME_CSS_CLASSES]
    .filter((cls) => !definedByClass.has(cls))
    .sort();
  assert.deepEqual(
    staleAllowlist,
    [],
    `stale RUNTIME_CSS_CLASSES entries not defined in app CSS: ${staleAllowlist.join(', ')}`,
  );

  const katexJs = readStatic('lib/katex.min.js');
  for (const cls of ['katex-display', 'katex-error']) {
    assert.ok(katexJs.includes(cls), `expected ${cls} in lib/katex.min.js`);
  }
  const markdownJs = stripJsComments(readStatic('lib/markdown.js'));
  for (const cls of ['align-left', 'align-center', 'align-right']) {
    assert.ok(
      markdownJs.includes(`'${cls}'`),
      `expected '${cls}' in lib/markdown.js`,
    );
  }
  const elementsJs = stripJsComments(readStatic('elements.js'));
  assert.ok(
    elementsJs.includes('avatar tone-'),
    'expected \'avatar tone-\' in elements.js',
  );
  const statusIconsMatch = elementsJs.match(
    /const\s+statusIcons\s*=\s*\{([^}]*)\}/,
  );
  assert.ok(statusIconsMatch, 'expected statusIcons map in elements.js');
  for (const cls of ['open', 'claimed', 'responded', 'resolved']) {
    assert.match(
      statusIconsMatch[1],
      new RegExp(`\\b${cls.toUpperCase()}\\s*:`),
      `expected status key ${cls.toUpperCase()} in statusIcons in elements.js`,
    );
  }
  const statusFnMatch = elementsJs.match(
    /function\s+status\s*\([^)]*\)\s*\{([^}]*)\}/,
  );
  assert.ok(statusFnMatch, 'expected status() function in elements.js');
  assert.match(
    statusFnMatch[1],
    /(['"])tag \1\s*\+\s*[^,);\n]*\.toLowerCase\(\)/,
    'expected status() in elements.js to lowercase status keys into class names',
  );

  // Ensure dead-rule pruning left no empty selector blocks or empty @media blocks.
  for (const file of APP_CSS_FILES) {
    const cleaned = stripCssComments(readStatic(file));
    assert.doesNotMatch(
      cleaned,
      /\{\s*\}/,
      `empty CSS rule or @media block found in ${file}`,
    );
  }
});

test('ui.css dark theme custom properties match between prefers-color-scheme and data-theme', () => {
  const css = stripCssComments(readStatic('ui.css'));

  const extractVars = (block) => {
    const vars = new Map();
    for (const match of block.matchAll(/(--[a-zA-Z0-9_-]+)\s*:\s*([^;]+?)(?:\s*;|\s*$)/g)) {
      vars.set(match[1], match[2].trim());
    }
    return vars;
  };

  const normalizeDecls = (block) =>
    block
      .split(';')
      .map((part) => part.trim().replace(/\s+/g, ' '))
      .filter(Boolean)
      .sort();

  const lightMatch = css.match(/(?:^|\n):root\s*\{([^}]+)\}/);
  assert.ok(lightMatch, 'missing :root block in ui.css');
  const lightVars = extractVars(lightMatch[1]);
  assert.ok(lightVars.has('--danger-ink'), 'missing --danger-ink in light :root');

  const explicitMatch = css.match(/:root\[data-theme='dark'\]\s*\{([^}]+)\}/);
  assert.ok(explicitMatch, 'missing :root[data-theme=\'dark\'] block in ui.css');
  assert.match(explicitMatch[1], /(?:^|[\s;])color-scheme\s*:\s*dark(?:\s*;|\s*$)/);

  const mediaMatch = css.match(
    /@media\s*\(prefers-color-scheme:\s*dark\)\s*\{\s*:root:not\(\[data-theme='light'\]\)\s*\{([^}]+)\}\s*\}/,
  );
  assert.ok(
    mediaMatch,
    'missing @media (prefers-color-scheme: dark) :root:not([data-theme=\'light\']) block in ui.css',
  );
  assert.match(mediaMatch[1], /(?:^|[\s;])color-scheme\s*:\s*dark(?:\s*;|\s*$)/);

  const explicitVars = extractVars(explicitMatch[1]);
  const mediaVars = extractVars(mediaMatch[1]);
  assert.ok(explicitVars.size > 0, 'expected custom properties in explicit dark block');
  assert.ok(explicitVars.has('--danger-ink'), 'missing --danger-ink in explicit dark block');
  assert.ok(mediaVars.has('--danger-ink'), 'missing --danger-ink in media dark block');
  assert.deepEqual(Array.from(explicitVars.entries()), Array.from(mediaVars.entries()));

  const explicitKbdMatch = css.match(/:root\[data-theme='dark'\]\s+button\.primary\s+kbd\s*\{([^}]+)\}/);
  assert.ok(explicitKbdMatch, 'missing :root[data-theme=\'dark\'] button.primary kbd block in ui.css');

  const mediaKbdMatch = css.match(
    /@media\s*\(prefers-color-scheme:\s*dark\)\s*\{\s*:root:not\(\[data-theme='light'\]\)\s+button\.primary\s+kbd\s*\{([^}]+)\}\s*\}/,
  );
  assert.ok(
    mediaKbdMatch,
    'missing @media (prefers-color-scheme: dark) :root:not([data-theme=\'light\']) button.primary kbd block in ui.css',
  );
  assert.deepEqual(
    normalizeDecls(explicitKbdMatch[1]),
    normalizeDecls(mediaKbdMatch[1]),
  );

  assert.match(css, /:root\[data-theme='light'\]\s*\{\s*color-scheme\s*:\s*light(?:\s*;\s*|\s*)\}/);

  const subtleHoverMatch = css.match(
    /(?:^|\n)button\.subtle:hover:not\(:disabled\)\s*\{[^}]+\}/,
  );
  assert.ok(
    subtleHoverMatch,
    'missing button.subtle:hover:not(:disabled) block in ui.css',
  );
  const plainHoverMatch = css.match(
    /(?:^|\n)button\.plain:hover:not\(:disabled\)\s*\{[^}]+\}/,
  );
  assert.ok(
    plainHoverMatch,
    'missing button.plain:hover:not(:disabled) block in ui.css',
  );

  const dangerMatch = css.match(
    /(?:^|\n)button\.danger,\s*button\.subtle\.danger\s*\{([^}]+)\}/,
  );
  assert.ok(
    dangerMatch,
    'missing merged button.danger, button.subtle.danger block in ui.css',
  );
  assert.match(
    dangerMatch[1],
    /(?:^|[\s;])color\s*:\s*var\(--danger\)(?:\s*;|\s*$)/,
  );
  assert.match(
    dangerMatch[1],
    /(?:^|[\s;])background\s*:\s*var\(--danger-bg\)(?:\s*;|\s*$)/,
  );
  assert.match(
    dangerMatch[1],
    /(?:^|[\s;])border-color\s*:\s*var\(--challenge-border\)(?:\s*;|\s*$)/,
  );

  const dangerHoverMatch = css.match(
    /(?:^|\n)button\.danger:hover:not\(:disabled\),\s*button\.subtle\.danger:hover:not\(:disabled\)\s*\{([^}]+)\}/,
  );
  assert.ok(
    dangerHoverMatch,
    'missing merged button.danger:hover:not(:disabled), button.subtle.danger:hover:not(:disabled) block in ui.css',
  );
  assert.match(
    dangerHoverMatch[1],
    /(?:^|[\s;])color\s*:\s*var\(--danger-ink\)(?:\s*;|\s*$)/,
  );
  assert.match(
    dangerHoverMatch[1],
    /(?:^|[\s;])background\s*:\s*var\(--danger-hover\)(?:\s*;|\s*$)/,
  );
  assert.match(
    dangerHoverMatch[1],
    /(?:^|[\s;])border-color\s*:\s*var\(--danger-hover\)(?:\s*;|\s*$)/,
  );

  assert.ok(
    dangerMatch.index > subtleHoverMatch.index,
    'button.danger, button.subtle.danger must appear after button.subtle:hover:not(:disabled)',
  );
  assert.ok(
    dangerMatch.index > plainHoverMatch.index,
    'button.danger, button.subtle.danger must appear after button.plain:hover:not(:disabled)',
  );
  assert.ok(
    dangerHoverMatch.index > subtleHoverMatch.index,
    'merged danger hover rule must appear after button.subtle:hover:not(:disabled)',
  );
  assert.ok(
    dangerHoverMatch.index > plainHoverMatch.index,
    'merged danger hover rule must appear after button.plain:hover:not(:disabled)',
  );
  assert.ok(
    dangerHoverMatch.index > dangerMatch.index,
    'merged danger hover rule must appear after resting danger rule',
  );
});

test('css audit helpers handle quoted url(), comment-like strings, unquoted quotes, and ++/--', () => {
  const classes = extractCssClasses(
    '.before { background: url( "a)b.fake" ); } .after { color: red; }',
  );
  assert.ok(classes.has('before'));
  assert.ok(classes.has('after'));
  assert.equal(classes.has('fake'), false);

  const commentStringClasses = extractCssClasses(
    '.icon::before { content: "/*"; background: url(a\\)b.fake); } .after { color: red; }',
  );
  assert.ok(commentStringClasses.has('icon'));
  assert.ok(commentStringClasses.has('after'));
  assert.equal(commentStringClasses.has('fake'), false);

  assert.deepEqual(
    findInlineEventHandlers(
      '<input placeholder="example onerror=1"><input title=\'onclick=1\'>',
    ),
    [],
  );
  assert.deepEqual(
    findInlineEventHandlers('<img/onerror=1><a href="#"onclick=1></a>'),
    ['onerror', 'onclick'],
  );
  assert.deepEqual(
    findInlineEventHandlers('<input value=foo\'bar onclick=\'1\'>'),
    ['onclick'],
  );
  assert.deepEqual(
    findInlineEventHandlers('<style>/* <div onclick=1> */</style>'),
    [],
  );
  assert.deepEqual(
    findInlineEventHandlers('<!-- unclosed <img onerror=1>'),
    [],
  );
  assert.deepEqual(
    findInlineEventHandlers('<style>a{}</style><b onclick=1></b>'),
    ['onclick'],
  );
  assert.deepEqual(
    findInlineEventHandlers('<textarea><div onclick=1></textarea>'),
    [],
  );
  assert.deepEqual(
    findInlineEventHandlers('<!-- comment --!><img onerror=1>'),
    ['onerror'],
  );
  assert.deepEqual(
    findInlineEventHandlers('<!--><img onerror=1>'),
    ['onerror'],
  );
  assert.deepEqual(
    findInlineEventHandlers('<!---><img onerror=1>'),
    ['onerror'],
  );
  assert.equal(
    stripHtmlComments('<!-- foo --!><script>evil()</script><!-- bar -->'),
    '<script>evil()</script>',
  );
  assert.deepEqual(
    findInlineEventHandlers('<textarea onclick=1><div onerror=1></textarea>'),
    ['onclick'],
  );
  assert.deepEqual(
    findInlineEventHandlers('<style>/* <!-- */</style><b onclick=1></b>'),
    ['onclick'],
  );

  assert.equal(
    stripJsComments('const s = `a ${`// not comment`} b // still tpl`; // real'),
    'const s = `a ${`// not comment`} b // still tpl`; ',
  );
  assert.equal(
    stripJsComments('const s = `${ {k: `// inner`} } /* still tpl */`; // real'),
    'const s = `${ {k: `// inner`} } /* still tpl */`; ',
  );
  assert.equal(
    stripJsComments('x++ / 2 // trailing comment'),
    'x++ / 2 ',
  );
  assert.equal(
    stripJsComments('x-- / 2 /* block */'),
    'x-- / 2  ',
  );
  assert.equal(
    stripJsComments('const x = a / /\\/\\//.source.length; // comment'),
    'const x = a / /\\/\\//.source.length; ',
  );
  assert.equal(
    stripJsComments('const x = 10 / /"/.source.length; // comment\nconst y = 1;'),
    'const x = 10 / /"/.source.length; \nconst y = 1;',
  );
  assert.equal(
    stripCssComments('a { content: "/*"; } /* real */ b { width: 1px/*c*/solid; }'),
    'a { content: "/*"; }   b { width: 1px solid; }',
  );
  const unclosedCommentClasses = extractCssClasses(
    '.a { color: red; } /* .ghost { color: blue; }',
  );
  assert.equal(unclosedCommentClasses.has('a'), true);
  assert.equal(unclosedCommentClasses.has('ghost'), false);

  const pseudoAndMediaClasses = extractCssClasses(
    "@media (max-width: 900px) { :root:not([data-theme='light']) .dark-only:not(.skip-me) { color: red; } }",
  );
  assert.equal(pseudoAndMediaClasses.has('dark-only'), true);
  assert.equal(pseudoAndMediaClasses.has('skip-me'), true);
  assert.equal(pseudoAndMediaClasses.has('light'), false);
});

// Relative luminance in linear sRGB. Exercise the actual palette rather
// than pinning a specific color so both schemes can evolve independently.
function luminance(hex) {
  if (hex?.length === 4) hex = '#' + [...hex.slice(1)].map((c) => c + c).join('');
  assert.match(hex, /^#[a-f\d]{6}$/i);
  const [r, g, b] = hex.slice(1).match(/../g).map((component) => {
    const c = parseInt(component, 16) / 255;
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

test('both palettes keep text and focus visible on the workspace surfaces', () => {
  const css = stripCssComments(readStatic('ui.css'));
  for (const block of [/:root\s*\{([^}]*)\}/, /:root\[data-theme='dark'\]\s*\{([^}]*)\}/]) {
    const body = css.match(block)[1];
    const colors = new Map([...body.matchAll(/--([\w-]+):\s*(#[\w]+);/g)].map(
      ([, key, color]) => [key, color]));
    const check = (ink, surface, min) => {
      const a = luminance(colors.get(ink));
      const b = luminance(colors.get(surface));
      const ratio = (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);
      assert.ok(ratio >= min, ink + ' on ' + surface + ' contrast below ' + min + ' (' + ratio + ')');
    };
    for (const surface of ['paper', 'sheet', 'wash']) {
      check('ink', surface, 4.5);
      check('muted', surface, 4.5);
      check('focus', surface, 3);
    }
    for (const tag of ['open', 'claimed', 'responded', 'resolved', 'verified', 'unverified']) {
      check(tag + '-ink', tag + '-bg', 4.5);
    }
  }
});

test('motion overrides and focus targets remain accessible', () => {
  const uiCss = stripCssComments(readStatic('ui.css'));
  const readingCss = stripCssComments(readStatic('reading.css'));
  const indexHtml = readStatic('index.html');

  const reducedMotionMatch = uiCss.match(
    /@media\s*\(prefers-reduced-motion:\s*reduce\)\s*\{([\s\S]*?)\n\}/,
  );
  assert.ok(reducedMotionMatch, 'expected prefers-reduced-motion block in ui.css');
  assert.match(reducedMotionMatch[1], /animation:\s*none\s*!important/);
  assert.match(reducedMotionMatch[1], /scroll-behavior:\s*auto\s*!important/);
  assert.match(reducedMotionMatch[1], /transition:\s*none\s*!important/);

  assert.match(
    readingCss,
    /:root\[data-theme='dark'\]\s+\.katex-error\s*\{[^}]*color:\s*var\(--danger\)\s*!important/,
  );
  assert.match(
    readingCss,
    /@media\s*\(prefers-color-scheme:\s*dark\)\s*\{[\s\S]*?:root:not\(\[data-theme='light'\]\)\s+\.katex-error\s*\{[^}]*color:\s*var\(--danger\)\s*!important/,
  );

  assert.match(
    indexHtml,
    /<h2[^>]*class="[^"]*\bbar-title\b[^"]*\bellipsis\b[^"]*"[^>]*id="detail-title"/,
  );
});

test('body[data-sync-error] .notice stacks cleanly above .sync banner', () => {
  const uiCss = stripCssComments(readStatic('ui.css'));
  const workspaceCss = stripCssComments(readStatic('workspace.css'));

  const syncMatch = workspaceCss.match(/(?:^|\n)\.sync\s*\{([^}]+)\}/);
  assert.ok(syncMatch, 'expected .sync rule in workspace.css');
  const syncBottomMatch = syncMatch[1].match(/(?:^|[\s;])bottom\s*:\s*(\d+)px/);
  assert.ok(syncBottomMatch, 'expected px bottom on .sync');

  const stackedMatch = uiCss.match(/(?:^|\n)body\[data-sync-error\]\s+\.notice\s*\{([^}]+)\}/);
  assert.ok(stackedMatch, 'expected body[data-sync-error] .notice rule in ui.css');
  const stackedBottomMatch = stackedMatch[1].match(/(?:^|[\s;])bottom\s*:\s*(\d+)px/);
  assert.ok(stackedBottomMatch, 'expected px bottom on body[data-sync-error] .notice');

  const syncBottom = Number(syncBottomMatch[1]);
  const stackedBottom = Number(stackedBottomMatch[1]);
  assert.ok(
    stackedBottom >= syncBottom + 48,
    `expected stacked .notice bottom (${stackedBottom}px) to clear .sync (${syncBottom}px + banner height)`,
  );

  const mobileMediaMatch = uiCss.match(
    /@media\s*\(max-width:\s*900px\)\s*\{([\s\S]*?)\n\}/,
  );
  assert.ok(mobileMediaMatch, 'expected @media (max-width: 900px) block in ui.css');
  const mobileStackedMatch = mobileMediaMatch[1].match(
    /body\[data-sync-error\]\s+\.notice\s*\{([^}]+)\}/,
  );
  assert.ok(
    mobileStackedMatch,
    'expected body[data-sync-error] .notice rule inside @media (max-width: 900px)',
  );
  const mobileBottomMatch = mobileStackedMatch[1].match(
    /(?:^|[\s;])bottom\s*:\s*(\d+)px/,
  );
  assert.ok(
    mobileBottomMatch,
    'expected px bottom on mobile body[data-sync-error] .notice',
  );
  const mobileBottom = Number(mobileBottomMatch[1]);
  assert.ok(
    mobileBottom > stackedBottom,
    `expected mobile stacked .notice bottom (${mobileBottom}px) above desktop (${stackedBottom}px)`,
  );
  assert.ok(
    mobileBottom >= syncBottom + 78,
    `expected mobile stacked .notice bottom (${mobileBottom}px) to clear 3-line .sync (${syncBottom}px + 78px)`,
  );
});
