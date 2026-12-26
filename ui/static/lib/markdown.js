/**
 * @fileoverview Zero-raw-HTML local Markdown and KaTeX renderer for Esperanto.
 * Builds DOM trees exclusively through DOM node creation APIs so untrusted
 * input can never introduce arbitrary HTML or execute scripts.
 */
'use strict';

(function() {
  const MAX_NESTING_DEPTH = 32;
  const SAFE_LANG_RE = /^[\w.+-]+$/;
  const SCHEME_RE = /^([a-zA-Z][a-zA-Z0-9+.-]*):/;
  const CONTROL_CHARS_RE = /[\x00-\x1f\x7f]/g;
  const ESCAPABLE_RE = /^[\\`*_{}[\]()#+\-.!~|$<>]/;
  const ASCII_ALNUM_RE = /^[A-Za-z0-9]$/;
  const ASCII_WORD_RE = /^[A-Za-z0-9_]$/;
  const REF_TOKEN_RE = /([PI])(\d+)/y;

  const FENCE_OPEN_RE = /^ {0,3}(`{3,}|~{3,})([^\n]*)$/;
  const ATX_HEADING_RE = /^ {0,3}(#{1,6})(?:[ \t]+(.*?))?(?:[ \t]+#+)?[ \t]*$/;
  const HR_RE = /^ {0,3}(?:(\*[ \t]*){3,}|(-[ \t]*){3,}|(_[ \t]*){3,})$/;
  const BLOCKQUOTE_RE = /^ {0,3}> ?(.*)$/;
  const UL_ITEM_RE = /^( *)([-*+])[ \t]+(.*)$/;
  const OL_ITEM_RE = /^( *)(\d{1,9})([.)])[ \t]+(.*)$/;
  const TABLE_DELIM_CELL_RE = /^:?-{1,}:?$/;
  const SINGLE_LINE_MATH_RE = /^ {0,3}\$\$(.+?)\$\$[ \t]*$/;
  const MULTI_MATH_OPEN_RE = /^ {0,3}\$\$(.*)$/;
  const TRAILING_HWS_RE = /^[ \t]*$/;

  /**
   * Returns whether a single character is an ASCII letter or digit.
   * @param {string} ch
   * @return {boolean}
   */
  function isAsciiAlnum(ch) {
    return Boolean(ch) && ASCII_ALNUM_RE.test(ch);
  }

  /**
   * Returns whether a single character is an ASCII word character.
   * @param {string} ch
   * @return {boolean}
   */
  function isAsciiWord(ch) {
    return Boolean(ch) && ASCII_WORD_RE.test(ch);
  }

  /**
   * Returns whether a character is whitespace.
   * @param {string} ch
   * @return {boolean}
   */
  function isSpace(ch) {
    return Boolean(ch) && /\s/.test(ch);
  }

  /**
   * Appends a literal text node if text is non-empty.
   * @param {!Node} parent
   * @param {string} text
   */
  function appendText(parent, text) {
    if (text) {
      parent.appendChild(document.createTextNode(text));
    }
  }

  /**
   * Counts consecutive backslashes immediately preceding index in text.
   * @param {string} text
   * @param {number} index
   * @return {number}
   */
  function countPrecedingBackslashes(text, index) {
    let count = 0;
    for (let i = index - 1; i >= 0 && text[i] === '\\'; i--) {
      count++;
    }
    return count;
  }

  /**
   * Returns the number of leading space characters (tabs count as 4 spaces).
   * @param {string} line
   * @return {number}
   */
  function leadingIndent(line) {
    let cols = 0;
    for (let i = 0; i < line.length; i++) {
      if (line[i] === ' ') {
        cols++;
      } else if (line[i] === '\t') {
        cols += 4 - (cols % 4);
      } else {
        break;
      }
    }
    return cols;
  }

  /**
   * Strips up to `maxCols` columns of leading spaces/tabs from a line.
   * @param {string} line
   * @param {number} maxCols
   * @return {string}
   */
  function stripIndent(line, maxCols) {
    let cols = 0;
    let i = 0;
    while (i < line.length && cols < maxCols) {
      if (line[i] === ' ') {
        cols++;
        i++;
      } else if (line[i] === '\t') {
        const next = cols + (4 - (cols % 4));
        if (next > maxCols) {
          return ' '.repeat(next - maxCols) + line.slice(i + 1);
        }
        cols = next;
        i++;
      } else {
        break;
      }
    }
    return line.slice(i);
  }

  /**
   * Validates and normalizes an external link URL. Allows only https, http,
   * and mailto schemes; rejects control chars, protocol-relative, and relative
   * URLs.
   * @param {string} raw
   * @return {?string}
   */
  function sanitizeHref(raw) {
    if (typeof raw !== 'string') return null;
    const cleaned = raw.replace(CONTROL_CHARS_RE, '').trim();
    if (!cleaned || cleaned.startsWith('//')) return null;

    const match = SCHEME_RE.exec(cleaned);
    if (!match) return null;

    const scheme = match[1].toLowerCase();
    if (scheme !== 'https' && scheme !== 'http' && scheme !== 'mailto') {
      return null;
    }

    if (scheme === 'mailto') {
      const rest = cleaned.slice(match[0].length);
      if (!rest || /\s/.test(rest)) return null;
      return cleaned;
    }

    try {
      const parsed = new URL(cleaned);
      if (parsed.protocol !== scheme + ':' || !parsed.hostname ||
          parsed.username || parsed.password) {
        return null;
      }
      return parsed.href;
    } catch {
      return null;
    }
  }

  /**
   * Extracts a KaTeX global if loaded in the current environment.
   * @return {?{render: function(string, !Element, !Object): void}}
   */
  function getKatex() {
    if (typeof globalThis !== 'undefined' &&
        globalThis.katex &&
        typeof globalThis.katex.render === 'function') {
      return globalThis.katex;
    }
    if (typeof window !== 'undefined' &&
        window.katex &&
        typeof window.katex.render === 'function') {
      return window.katex;
    }
    return null;
  }

  /**
   * Renders a math expression using KaTeX when available, falling back to a
   * plain code element otherwise.
   * @param {string} tex
   * @param {boolean} displayMode
   * @return {!Element}
   */
  function renderMath(tex, displayMode) {
    const katex = getKatex();
    if (katex) {
      const container = document.createElement(displayMode ? 'div' : 'span');
      container.className = displayMode ? 'math-block' : 'math-inline';
      try {
        katex.render(tex, container, {
          displayMode: Boolean(displayMode),
          throwOnError: false,
          strict: 'ignore',
          trust: false,
          maxSize: 10,
          maxExpand: 100,
          output: 'htmlAndMathml',
          errorColor: 'var(--danger)',
        });
        return container;
      } catch {
        // Fall through to safe literal fallback.
      }
    }

    if (displayMode) {
      const pre = document.createElement('pre');
      pre.className = 'math-fallback';
      const code = document.createElement('code');
      appendText(code, tex);
      pre.appendChild(code);
      return pre;
    }

    const code = document.createElement('code');
    code.className = 'math-fallback';
    appendText(code, tex);
    return code;
  }

  /**
   * Splits a GFM pipe table row into trimmed cells, preserving escaped pipes
   * and pipes inside inline code spans.
   * @param {string} line
   * @return {!Array<string>}
   */
  function splitTableRow(line) {
    let trimmed = line.trim();
    if (trimmed.startsWith('|')) {
      trimmed = trimmed.slice(1);
    }
    if (trimmed.endsWith('|') &&
        countPrecedingBackslashes(trimmed, trimmed.length - 1) % 2 === 0) {
      trimmed = trimmed.slice(0, -1);
    }

    const cells = [];
    let current = '';
    let i = 0;
    while (i < trimmed.length) {
      const ch = trimmed[i];
      if (ch === '\\' && i + 1 < trimmed.length && trimmed[i + 1] === '|') {
        current += '|';
        i += 2;
      } else if (ch === '`') {
        let tickLen = 0;
        while (i + tickLen < trimmed.length && trimmed[i + tickLen] === '`') {
          tickLen++;
        }
        const close = findClosingTicks(trimmed, i + tickLen, tickLen);
        if (close !== -1) {
          current += trimmed.slice(i, close + tickLen);
          i = close + tickLen;
        } else {
          current += trimmed.slice(i, i + tickLen);
          i += tickLen;
        }
      } else if (ch === '|') {
        cells.push(current.trim());
        current = '';
        i++;
      } else {
        current += ch;
        i++;
      }
    }
    cells.push(current.trim());
    return cells;
  }

  /**
   * Parses a GFM table delimiter row into CSS alignment class names.
   * Returns null if the line is not a valid delimiter row.
   * @param {string} line
   * @param {number} expectedCols
   * @return {?Array<string>}
   */
  function parseTableAlignment(line, expectedCols) {
    if (!line.includes('|') && expectedCols !== 1) return null;
    if (!line.includes('|') && !/^\s*:?-{3,}:?\s*$/.test(line)) return null;
    const cells = splitTableRow(line);
    if (cells.length !== expectedCols || cells.length === 0) return null;
    const aligns = [];
    for (const cell of cells) {
      if (!TABLE_DELIM_CELL_RE.test(cell)) return null;
      const left = cell.startsWith(':');
      const right = cell.endsWith(':');
      if (left && right) {
        aligns.push('align-center');
      } else if (right) {
        aligns.push('align-right');
      } else if (left) {
        aligns.push('align-left');
      } else {
        aligns.push('');
      }
    }
    return aligns;
  }

  /**
   * Precomputes closing line indices for valid multi-line `$$` display math
   * blocks in a single O(N) pass. Skips fenced code blocks and resets an
   * unclosed `$$` at fences, single-line `$$...$$`, or blank lines (use a
   * fenced `math` block when blank lines are needed inside display math).
   * @param {!Array<string>} lines
   * @return {!Map<number, number>} Map of open line index to close line index.
   */
  function computeDisplayMathClosers(lines) {
    const closers = new Map();
    let fenceCloseRe = null;
    let openIdx = -1;

    for (let i = 0; i < lines.length; i++) {
      const line = lines[i];
      if (fenceCloseRe) {
        if (fenceCloseRe.test(line)) {
          fenceCloseRe = null;
        }
        continue;
      }

      const fenceMatch = FENCE_OPEN_RE.exec(line);
      if (fenceMatch) {
        // Do not let an unclosed $$ swallow a fence or match $$ inside it.
        openIdx = -1;
        const fence = fenceMatch[1];
        fenceCloseRe = new RegExp(
          '^ {0,3}' + fence[0] + '{' + fence.length + ',}[ \\t]*$',
        );
        continue;
      }

      if (openIdx === -1) {
        if (SINGLE_LINE_MATH_RE.test(line)) {
          continue;
        }
        const open = MULTI_MATH_OPEN_RE.exec(line);
        if (open && !open[1].includes('$$')) {
          openIdx = i;
        }
        continue;
      }

      if (!line.trim()) {
        // Blank lines end paragraphs and reset an unclosed $$ delimiter.
        openIdx = -1;
        continue;
      }

      if (SINGLE_LINE_MATH_RE.test(line)) {
        // Drop the earlier unclosed $$ so single-line $$...$$ still renders.
        openIdx = -1;
        continue;
      }

      const closeIdx = line.lastIndexOf('$$');
      if (closeIdx !== -1 &&
          TRAILING_HWS_RE.test(line.slice(closeIdx + 2)) &&
          countPrecedingBackslashes(line, closeIdx) % 2 === 0) {
        closers.set(openIdx, i);
        openIdx = -1;
      }
    }

    return closers;
  }

  /**
   * Checks whether a line opens a single-line or closed multi-line display
   * math block.
   * @param {!Array<string>} lines
   * @param {number} index
   * @param {!Map<number, number>} mathClosers
   * @return {boolean}
   */
  function isDisplayMathOpen(lines, index, mathClosers) {
    return SINGLE_LINE_MATH_RE.test(lines[index]) || mathClosers.has(index);
  }

  /**
   * Checks whether the given line starts a block-level construct that should
   * interrupt a paragraph.
   * @param {!Array<string>} lines
   * @param {number} index
   * @param {!Map<number, number>} mathClosers
   * @return {boolean}
   */
  function isBlockStart(lines, index, mathClosers) {
    const line = lines[index];
    if (!line.trim()) return true;
    if (FENCE_OPEN_RE.test(line)) return true;
    if (isDisplayMathOpen(lines, index, mathClosers)) return true;
    if (ATX_HEADING_RE.test(line)) return true;
    if (HR_RE.test(line)) return true;
    if (BLOCKQUOTE_RE.test(line)) return true;
    if (UL_ITEM_RE.test(line) || OL_ITEM_RE.test(line)) return true;
    if (index + 1 < lines.length && line.includes('|')) {
      const headerCells = splitTableRow(line);
      if (parseTableAlignment(lines[index + 1], headerCells.length)) {
        return true;
      }
    }
    return false;
  }

  /**
   * Parses a fenced code block starting at `index`.
   * @param {!Array<string>} lines
   * @param {number} index
   * @param {!Node} parent
   * @return {number} Next line index to process.
   */
  function parseFencedCode(lines, index, parent) {
    const match = FENCE_OPEN_RE.exec(lines[index]);
    const fence = match[1];
    const fenceChar = fence[0];
    const fenceLen = fence.length;
    const rawInfo = match[2].trim();
    const langToken = rawInfo.split(/\s+/)[0] || '';
    const closeRe = new RegExp(
      '^ {0,3}' + fenceChar + '{' + fenceLen + ',}[ \\t]*$',
    );

    const content = [];
    let i = index + 1;
    while (i < lines.length) {
      if (closeRe.test(lines[i])) {
        i++;
        break;
      }
      content.push(lines[i]);
      i++;
    }

    const body = content.join('\n');
    const lowerLang = langToken.toLowerCase();
    if (lowerLang === 'math' || lowerLang === 'latex') {
      parent.appendChild(renderMath(body, true));
      return i;
    }

    const pre = document.createElement('pre');
    const code = document.createElement('code');
    if (langToken && SAFE_LANG_RE.test(langToken)) {
      code.className = 'language-' + langToken;
    }
    appendText(code, body);
    pre.appendChild(code);
    parent.appendChild(pre);
    return i;
  }

  /**
   * Parses a single-line or multi-line `$$...$$` display math block.
   * @param {!Array<string>} lines
   * @param {number} index
   * @param {!Node} parent
   * @param {number|undefined} closeLineIdx Precomputed closing line index.
   * @return {number}
   */
  function parseDisplayMath(lines, index, parent, closeLineIdx) {
    const single = SINGLE_LINE_MATH_RE.exec(lines[index]);
    if (single) {
      parent.appendChild(renderMath(single[1].trim(), true));
      return index + 1;
    }

    const open = MULTI_MATH_OPEN_RE.exec(lines[index]);
    const content = [];
    if (open[1].trim()) {
      content.push(open[1]);
    }
    for (let i = index + 1; i < closeLineIdx; i++) {
      content.push(lines[i]);
    }
    const closeLine = lines[closeLineIdx];
    const closeIdx = closeLine.lastIndexOf('$$');
    const before = closeLine.slice(0, closeIdx);
    if (before.trim()) {
      content.push(before);
    }
    parent.appendChild(renderMath(content.join('\n').trim(), true));
    return closeLineIdx + 1;
  }

  /**
   * Parses a blockquote and recursively renders nested blocks inside it.
   * @param {!Array<string>} lines
   * @param {number} index
   * @param {!Node} parent
   * @param {number} depth
   * @return {number}
   */
  function parseBlockquote(lines, index, parent, depth) {
    const inner = [];
    let i = index;
    while (i < lines.length) {
      const match = BLOCKQUOTE_RE.exec(lines[i]);
      if (!match) break;
      inner.push(match[1]);
      i++;
    }
    const bq = document.createElement('blockquote');
    parseBlocks(inner, bq, depth + 1);
    parent.appendChild(bq);
    return i;
  }

  /**
   * Matches a list marker on the given line.
   * @param {string} line
   * @return {?{ordered: boolean, indent: number, marker: string,
   *     start: number, contentIndent: number, rest: string}}
   */
  function matchListItem(line) {
    if (HR_RE.test(line)) return null;
    const ul = UL_ITEM_RE.exec(line);
    if (ul) {
      const indent = ul[1].length;
      const prefix = line.slice(0, line.length - ul[3].length);
      return {
        ordered: false,
        indent,
        marker: ul[2],
        start: 1,
        contentIndent: leadingIndent(prefix),
        rest: ul[3],
      };
    }
    const ol = OL_ITEM_RE.exec(line);
    if (ol) {
      const indent = ol[1].length;
      const prefix = line.slice(0, line.length - ol[4].length);
      return {
        ordered: true,
        indent,
        marker: ol[3],
        start: Number.parseInt(ol[2], 10),
        contentIndent: leadingIndent(prefix),
        rest: ol[4],
      };
    }
    return null;
  }

  /**
   * Parses a contiguous ordered or unordered list with optional nesting.
   * @param {!Array<string>} lines
   * @param {number} index
   * @param {!Node} parent
   * @param {number} depth
   * @return {number}
   */
  function parseList(lines, index, parent, depth) {
    const first = matchListItem(lines[index]);
    const listEl = document.createElement(first.ordered ? 'ol' : 'ul');
    if (first.ordered && first.start !== 1) {
      listEl.setAttribute('start', String(first.start));
    }

    const baseIndent = first.indent;
    const items = [];
    let isLoose = false;
    let i = index;

    while (i < lines.length) {
      const itemMatch = matchListItem(lines[i]);
      if (!itemMatch ||
          itemMatch.ordered !== first.ordered ||
          itemMatch.indent !== baseIndent) {
        break;
      }

      const itemLines = [itemMatch.rest];
      const childIndent = Math.max(itemMatch.contentIndent, baseIndent + 2);
      i++;
      let sawBlank = false;

      while (i < lines.length) {
        const line = lines[i];
        if (!line.trim()) {
          // Look ahead to see if another line continues this item or list.
          let look = i + 1;
          while (look < lines.length && !lines[look].trim()) {
            look++;
          }
          if (look >= lines.length) {
            i = look;
            break;
          }
          const nextIndent = leadingIndent(lines[look]);
          const nextItem = matchListItem(lines[look]);
          if (nextIndent >= childIndent) {
            itemLines.push('');
            sawBlank = true;
            i++;
            continue;
          }
          if (nextItem &&
              nextItem.ordered === first.ordered &&
              nextItem.indent === baseIndent) {
            isLoose = true;
            i = look;
            break;
          }
          i = look;
          break;
        }

        const lineIndent = leadingIndent(line);
        const nested = matchListItem(line);
        if (nested &&
            nested.ordered === first.ordered &&
            nested.indent === baseIndent) {
          break;
        }
        if (lineIndent >= childIndent) {
          itemLines.push(stripIndent(line, childIndent));
          if (sawBlank) {
            isLoose = true;
          }
          sawBlank = false;
          i++;
          continue;
        }
        if (nested && nested.indent > baseIndent) {
          itemLines.push(stripIndent(line, baseIndent + 1));
          sawBlank = false;
          i++;
          continue;
        }
        break;
      }

      items.push(itemLines);
    }

    for (const itemLines of items) {
      const li = document.createElement('li');
      const frag = document.createDocumentFragment();
      parseBlocks(itemLines, frag, depth + 1);
      if (!isLoose) {
        unwrapParagraphs(frag, li);
      } else {
        li.appendChild(frag);
      }
      listEl.appendChild(li);
    }

    parent.appendChild(listEl);
    return i;
  }

  /**
   * Moves children from `frag` to `target`, unwrapping `<p>` tags for tight
   * list items while preserving nested lists and other blocks.
   * @param {!DocumentFragment} frag
   * @param {!Element} target
   */
  function unwrapParagraphs(frag, target) {
    while (frag.firstChild) {
      const child = frag.firstChild;
      frag.removeChild(child);
      if (child.tagName && child.tagName.toLowerCase() === 'p') {
        while (child.firstChild) {
          const grand = child.firstChild;
          child.removeChild(grand);
          target.appendChild(grand);
        }
      } else {
        target.appendChild(child);
      }
    }
  }

  /**
   * Parses a GFM pipe table starting at `index`.
   * @param {!Array<string>} lines
   * @param {number} index
   * @param {!Node} parent
   * @return {number}
   */
  function parseTable(lines, index, parent) {
    const headerCells = splitTableRow(lines[index]);
    const aligns = parseTableAlignment(lines[index + 1], headerCells.length);

    const table = document.createElement('table');
    const thead = document.createElement('thead');
    const headerRow = document.createElement('tr');
    for (let c = 0; c < headerCells.length; c++) {
      const th = document.createElement('th');
      th.setAttribute('scope', 'col');
      if (aligns[c]) {
        th.className = aligns[c];
      }
      parseInline(headerCells[c], th, false);
      headerRow.appendChild(th);
    }
    thead.appendChild(headerRow);
    table.appendChild(thead);

    const tbody = document.createElement('tbody');
    let i = index + 2;
    while (i < lines.length && lines[i].trim() && lines[i].includes('|')) {
      const rowCells = splitTableRow(lines[i]);
      const tr = document.createElement('tr');
      for (let c = 0; c < headerCells.length; c++) {
        const td = document.createElement('td');
        if (aligns[c]) {
          td.className = aligns[c];
        }
        if (c < rowCells.length) {
          parseInline(rowCells[c], td, false);
        }
        tr.appendChild(td);
      }
      tbody.appendChild(tr);
      i++;
    }
    table.appendChild(tbody);
    parent.appendChild(table);
    return i;
  }

  /**
   * Parses a paragraph block, turning single line breaks into `<br>`.
   * @param {!Array<string>} lines
   * @param {number} index
   * @param {!Node} parent
   * @param {!Map<number, number>} mathClosers
   * @return {number}
   */
  function parseParagraph(lines, index, parent, mathClosers) {
    const paraLines = [];
    let i = index;
    while (i < lines.length) {
      if (i > index && isBlockStart(lines, i, mathClosers)) break;
      paraLines.push(lines[i].replace(/ {2,}$/, ''));
      i++;
    }
    const p = document.createElement('p');
    for (let k = 0; k < paraLines.length; k++) {
      if (k > 0) {
        p.appendChild(document.createElement('br'));
      }
      parseInline(paraLines[k], p, false);
    }
    parent.appendChild(p);
    return i;
  }

  /**
   * Creates a per-parseInline-call memo object for linear-time inline scanning.
   * @return {!Object}
   */
  function createInlineMemo() {
    return {
      tickRuns: null,
      mathFailStart: Infinity,
      mathFailEnd: -1,
      bracketClosers: null,
      parenClosers: null,
      emphasisClosers: new Map(),
    };
  }

  /**
   * Finds the first index >= `start` in a sorted array of numbers, updating
   * the entry's monotonic cursor (falling back to binary search on rewind).
   * @param {{positions: !Array<number>, cursor: number}} entry
   * @param {number} start
   * @return {number}
   */
  function lowerBoundCursor(entry, start) {
    const arr = entry.positions;
    let idx = entry.cursor;
    if (idx >= arr.length || (idx > 0 && arr[idx - 1] >= start)) {
      let lo = 0;
      let hi = arr.length;
      while (lo < hi) {
        const mid = (lo + hi) >>> 1;
        if (arr[mid] < start) {
          lo = mid + 1;
        } else {
          hi = mid;
        }
      }
      idx = lo;
    } else {
      while (idx < arr.length && arr[idx] < start) {
        idx++;
      }
    }
    entry.cursor = idx;
    return idx;
  }

  /**
   * Lazily indexes maximal backtick runs by length for O(1) amortized lookup.
   * @param {string} text
   * @param {!Object} memo
   * @return {!Map<number, {positions: !Array<number>, cursor: number}>}
   */
  function getTickRuns(text, memo) {
    if (memo.tickRuns) {
      return memo.tickRuns;
    }
    const runs = new Map();
    let i = text.indexOf('`');
    while (i !== -1) {
      let len = 0;
      while (i + len < text.length && text[i + len] === '`') {
        len++;
      }
      let entry = runs.get(len);
      if (!entry) {
        entry = {positions: [], cursor: 0};
        runs.set(len, entry);
      }
      entry.positions.push(i);
      i = text.indexOf('`', i + len);
    }
    memo.tickRuns = runs;
    return runs;
  }

  /**
   * Finds the closing backtick run of exact length `tickLen` starting at
   * `start`. Returns -1 if none is found.
   * @param {string} text
   * @param {number} start
   * @param {number} tickLen
   * @param {!Object=} memo
   * @return {number}
   */
  function findClosingTicks(text, start, tickLen, memo) {
    if (memo) {
      const entry = getTickRuns(text, memo).get(tickLen);
      if (!entry) return -1;
      const idx = lowerBoundCursor(entry, start);
      return idx < entry.positions.length ? entry.positions[idx] : -1;
    }
    let i = start;
    while (i < text.length) {
      if (text[i] === '`') {
        let len = 0;
        while (i + len < text.length && text[i + len] === '`') {
          len++;
        }
        if (len === tickLen) return i;
        i += len;
      } else {
        i++;
      }
    }
    return -1;
  }

  /**
   * Finds the closing `$` for an inline math span starting at content index
   * `start`. Enforces currency-safe boundaries.
   * @param {string} text
   * @param {number} start
   * @param {!Object} memo
   * @return {number}
   */
  function findClosingMath(text, start, memo) {
    if (start >= memo.mathFailStart && start <= memo.mathFailEnd) {
      return -1;
    }
    for (let i = start; i < text.length; i++) {
      const ch = text[i];
      if (ch === '\n') {
        memo.mathFailStart = start;
        memo.mathFailEnd = i;
        return -1;
      }
      if (ch === '$' && countPrecedingBackslashes(text, i) % 2 === 0) {
        if (i === start) continue;
        if (isSpace(text[i - 1]) || text[i - 1] === '$') continue;
        const next = text[i + 1] || '';
        if (next === '$' || (next >= '0' && next <= '9')) continue;
        return i;
      }
    }
    memo.mathFailStart = start;
    memo.mathFailEnd = text.length;
    return -1;
  }

  /**
   * Computes a map from opening `[` index to matching closing `]` index in a
   * single O(N) pass, skipping backslash escapes and inline code spans.
   * @param {string} text
   * @param {!Object} memo
   * @return {!Map<number, number>}
   */
  function getBracketClosers(text, memo) {
    if (memo.bracketClosers) {
      return memo.bracketClosers;
    }
    const closers = new Map();
    const stack = [];
    for (let i = 0; i < text.length; i++) {
      const ch = text[i];
      if (ch === '\\') {
        i++;
      } else if (ch === '`') {
        let len = 0;
        while (i + len < text.length && text[i + len] === '`') {
          len++;
        }
        const close = findClosingTicks(text, i + len, len, memo);
        i = close !== -1 ? close + len - 1 : i + len - 1;
      } else if (ch === '[') {
        stack.push(i);
      } else if (ch === ']' && stack.length > 0) {
        closers.set(stack.pop(), i);
      }
    }
    memo.bracketClosers = closers;
    return closers;
  }

  /**
   * Computes a map from opening `(` index to matching closing `)` index in a
   * single O(N) pass, skipping backslash escapes and resetting at newlines.
   * @param {string} text
   * @param {!Object} memo
   * @return {!Map<number, number>}
   */
  function getParenClosers(text, memo) {
    if (memo.parenClosers) {
      return memo.parenClosers;
    }
    const closers = new Map();
    const stack = [];
    for (let i = 0; i < text.length; i++) {
      const ch = text[i];
      if (ch === '\\') {
        i++;
      } else if (ch === '\n') {
        stack.length = 0;
      } else if (ch === '(') {
        stack.push(i);
      } else if (ch === ')' && stack.length > 0) {
        closers.set(stack.pop(), i);
      }
    }
    memo.parenClosers = closers;
    return closers;
  }

  /**
   * Parses bracketed label text and parenthesized URL starting at `openIdx`
   * (pointing at `[`). Supports nested brackets, balanced parens in URLs,
   * and optional quoted titles.
   * @param {string} text
   * @param {number} openIdx
   * @param {!Object} memo
   * @return {?{label: string, url: string, end: number}}
   */
  function matchBracketLink(text, openIdx, memo) {
    const closeBracket = getBracketClosers(text, memo).get(openIdx);
    if (closeBracket === undefined || text[closeBracket + 1] !== '(') {
      return null;
    }

    const urlStart = closeBracket + 2;
    const closeParen = getParenClosers(text, memo).get(closeBracket + 1);
    if (closeParen === undefined) return null;

    let rawDest = text.slice(urlStart, closeParen).trim();
    if (rawDest.startsWith('<')) {
      const angleEnd = rawDest.indexOf('>');
      if (angleEnd !== -1) {
        rawDest = rawDest.slice(1, angleEnd);
      }
    } else {
      // Strip optional link title after whitespace.
      const titleSplit = /^(\S+)(?:\s+(?:"[^"]*"|'[^']*'))?$/.exec(rawDest);
      if (titleSplit) {
        rawDest = titleSplit[1];
      }
    }

    return {
      label: text.slice(openIdx + 1, closeBracket),
      url: rawDest,
      end: closeParen + 1,
    };
  }

  /**
   * Lazily computes sorted closing-delimiter candidates for `delim` in a
   * single O(N) pass, skipping escapes, inline code spans, and paired double
   * delimiters for single-character emphasis.
   * @param {string} text
   * @param {string} delim
   * @param {boolean} wordBoundary
   * @param {!Object} memo
   * @return {{positions: !Array<number>, closePos: !Array<number>,
   *     cursor: number}}
   */
  function getEmphasisClosers(text, delim, wordBoundary, memo) {
    let entry = memo.emphasisClosers.get(delim);
    if (entry) {
      return entry;
    }
    const ch = delim[0];
    const dLen = delim.length;
    const positions = [];
    const closePositions = [];
    let i = 0;
    while (i <= text.length - dLen) {
      if (text[i] === '\\') {
        i += 2;
        continue;
      }
      if (text[i] === '`') {
        let len = 0;
        while (i + len < text.length && text[i + len] === '`') {
          len++;
        }
        const close = findClosingTicks(text, i + len, len, memo);
        i = close !== -1 ? close + len : i + len;
        continue;
      }
      if (text[i] === ch) {
        let run = 0;
        while (i + run < text.length && text[i + run] === ch) {
          run++;
        }
        if (dLen === 1 && run === 2) {
          i += 2;
          continue;
        }
        if (run >= dLen) {
          const closePos = run >= 3 ? i + run - dLen : i;
          const prev = text[closePos - 1] || '';
          const next = text[closePos + dLen] || '';
          if (!isSpace(prev) && (!wordBoundary || !isAsciiAlnum(next))) {
            positions.push(i);
            closePositions.push(closePos);
          }
        }
        i += run;
        continue;
      }
      i++;
    }
    entry = {positions, closePos: closePositions, cursor: 0};
    memo.emphasisClosers.set(delim, entry);
    return entry;
  }

  /**
   * Finds the closing delimiter `delim` (`**`, `*`, `__`, `_`, or `~~`)
   * starting at `start`, skipping escaped chars, inline code, and (for
   * single-char emphasis) paired double delimiters.
   * @param {string} text
   * @param {number} start
   * @param {string} delim
   * @param {boolean} wordBoundary
   * @param {!Object} memo
   * @return {number}
   */
  function findClosingEmphasis(text, start, delim, wordBoundary, memo) {
    const ch = delim[0];
    const dLen = delim.length;
    let minRunStart = start;

    // Handle the case where `start` falls inside a maximal run of `ch`.
    if (text[start] === ch) {
      let run = 0;
      while (start + run < text.length && text[start + run] === ch) {
        run++;
      }
      if (!(dLen === 1 && run === 2) && run >= dLen) {
        const closePos = run >= 3 ? start + run - dLen : start;
        const prev = text[closePos - 1] || '';
        const next = text[closePos + dLen] || '';
        if (closePos > start &&
            !isSpace(prev) &&
            (!wordBoundary || !isAsciiAlnum(next))) {
          return closePos;
        }
      }
      minRunStart = start + run;
    }

    const entry = getEmphasisClosers(text, delim, wordBoundary, memo);
    if (entry.positions.length === 0) return -1;

    let idx = lowerBoundCursor(entry, minRunStart);
    while (idx < entry.positions.length) {
      if (entry.closePos[idx] > start) {
        return entry.closePos[idx];
      }
      idx++;
    }
    return -1;
  }

  /**
   * Parses inline Markdown syntax and appends resulting DOM nodes to `parent`.
   * @param {string} text
   * @param {!Node} parent
   * @param {boolean} inLink True when already inside an anchor element.
   * @param {number=} depth Current inline recursion depth.
   */
  function parseInline(text, parent, inLink, depth = 0) {
    if (depth > MAX_NESTING_DEPTH) {
      appendText(parent, text);
      return;
    }
    const memo = createInlineMemo();
    let buffer = '';
    const flush = () => {
      if (buffer) {
        parent.appendChild(document.createTextNode(buffer));
        buffer = '';
      }
    };

    let i = 0;
    while (i < text.length) {
      const ch = text[i];

      // Backslash escapes.
      if (ch === '\\' && i + 1 < text.length && ESCAPABLE_RE.test(text[i + 1])) {
        buffer += text[i + 1];
        i += 2;
        continue;
      }

      // Inline code spans.
      if (ch === '`') {
        let tickLen = 0;
        while (i + tickLen < text.length && text[i + tickLen] === '`') {
          tickLen++;
        }
        const close = findClosingTicks(text, i + tickLen, tickLen, memo);
        if (close !== -1) {
          flush();
          let codeText = text.slice(i + tickLen, close).replace(/\n/g, ' ');
          if (codeText.length >= 2 &&
              codeText.startsWith(' ') &&
              codeText.endsWith(' ') &&
              codeText.trim().length > 0) {
            codeText = codeText.slice(1, -1);
          }
          const code = document.createElement('code');
          appendText(code, codeText);
          parent.appendChild(code);
          i = close + tickLen;
          continue;
        }
        buffer += text.slice(i, i + tickLen);
        i += tickLen;
        continue;
      }

      // Currency-safe inline math ($...$).
      if (ch === '$' &&
          (i === 0 || (text[i - 1] !== '\\' && text[i - 1] !== '$')) &&
          !isAsciiAlnum(text[i - 1] || '') &&
          i + 1 < text.length &&
          !isSpace(text[i + 1]) &&
          text[i + 1] !== '$') {
        const close = findClosingMath(text, i + 1, memo);
        if (close !== -1) {
          flush();
          parent.appendChild(renderMath(text.slice(i + 1, close), false));
          i = close + 1;
          continue;
        }
      }

      // Images: never create <img> tags or trigger remote fetches.
      if (ch === '!' && text[i + 1] === '[') {
        const img = matchBracketLink(text, i + 1, memo);
        if (img) {
          flush();
          const alt = img.label.trim();
          const span = document.createElement('span');
          span.className = 'muted';
          appendText(span, alt ? '[Image: ' + alt + ']' : '[Image]');
          parent.appendChild(span);
          i = img.end;
          continue;
        }
      }

      // Links.
      if (ch === '[' && !inLink) {
        const link = matchBracketLink(text, i, memo);
        if (link) {
          const safeHref = sanitizeHref(link.url);
          if (safeHref) {
            flush();
            const a = document.createElement('a');
            a.setAttribute('href', safeHref);
            a.setAttribute('target', '_blank');
            a.setAttribute('rel', 'noopener noreferrer');
            parseInline(link.label, a, true, depth + 1);
            parent.appendChild(a);
          } else {
            buffer += text.slice(i, link.end);
          }
          i = link.end;
          continue;
        }
      }

      // Strikethrough (~~...~~).
      if (ch === '~' && text[i + 1] === '~' && text[i + 2] !== '~' &&
          !isSpace(text[i + 2] || '')) {
        const close = findClosingEmphasis(text, i + 2, '~~', false, memo);
        if (close !== -1) {
          flush();
          const del = document.createElement('del');
          parseInline(text.slice(i + 2, close), del, inLink, depth + 1);
          parent.appendChild(del);
          i = close + 2;
          continue;
        }
      }

      // Bold and italic (*, **, _, __).
      if (ch === '*' || ch === '_') {
        const wordBound = ch === '_';
        const prev = text[i - 1] || '';
        const canOpen = !wordBound || !isAsciiAlnum(prev);
        if (canOpen) {
          if (text[i + 1] === ch &&
              i + 2 < text.length &&
              !isSpace(text[i + 2])) {
            const delim = ch + ch;
            const close = findClosingEmphasis(
              text,
              i + 2,
              delim,
              wordBound,
              memo,
            );
            if (close !== -1) {
              flush();
              const strong = document.createElement('strong');
              parseInline(text.slice(i + 2, close), strong, inLink, depth + 1);
              parent.appendChild(strong);
              i = close + 2;
              continue;
            }
          }
          if (i + 1 < text.length && !isSpace(text[i + 1])) {
            const close = findClosingEmphasis(text, i + 1, ch, wordBound, memo);
            if (close !== -1) {
              flush();
              const em = document.createElement('em');
              parseInline(text.slice(i + 1, close), em, inLink, depth + 1);
              parent.appendChild(em);
              i = close + 1;
              continue;
            }
          }
        }
      }

      // Internal Esperanto references (P0001 / I001).
      if (!inLink && (ch === 'P' || ch === 'I') && !isAsciiWord(text[i - 1] || '')) {
        REF_TOKEN_RE.lastIndex = i;
        const refMatch = REF_TOKEN_RE.exec(text);
        if (refMatch) {
          const prefix = refMatch[1];
          const digits = refMatch[2];
          const minDigits = prefix === 'P' ? 4 : 3;
          const token = refMatch[0];
          const after = text[i + token.length] || '';
          if (digits.length >= minDigits && !isAsciiWord(after)) {
            flush();
            const a = document.createElement('a');
            a.className = 'ref-link';
            a.setAttribute('data-ref', token);
            a.setAttribute(
              'href',
              (prefix === 'P' ? '#post/' : '#item/') + token,
            );
            appendText(a, token);
            parent.appendChild(a);
            i += token.length;
            continue;
          }
        }
      }

      buffer += ch;
      i++;
    }

    flush();
  }

  /**
   * Parses block-level Markdown lines and appends nodes to `parent`.
   * @param {!Array<string>} lines
   * @param {!Node} parent
   * @param {number} depth
   */
  function parseBlocks(lines, parent, depth) {
    if (depth > MAX_NESTING_DEPTH) {
      const p = document.createElement('p');
      appendText(p, lines.join('\n'));
      parent.appendChild(p);
      return;
    }

    const mathClosers = computeDisplayMathClosers(lines);
    const outline = [];
    let i = 0;
    while (i < lines.length) {
      const line = lines[i];
      if (!line.trim()) {
        i++;
        continue;
      }

      if (FENCE_OPEN_RE.test(line)) {
        i = parseFencedCode(lines, i, parent);
        continue;
      }

      if (isDisplayMathOpen(lines, i, mathClosers)) {
        i = parseDisplayMath(lines, i, parent, mathClosers.get(i));
        continue;
      }

      const heading = ATX_HEADING_RE.exec(line);
      if (heading) {
        // The post title already supplies h1. A pasted document may start
        // at ## or skip levels. Preserve nesting without creating gaps.
        const rank = heading[1].length;
        while (outline.length && outline[outline.length - 1] >= rank) outline.pop();
        outline.push(rank);
        const level = Math.min(outline.length + 1, 6);
        const h = document.createElement('h' + level);
        parseInline(heading[2] || '', h, false);
        parent.appendChild(h);
        i++;
        continue;
      }

      if (HR_RE.test(line)) {
        parent.appendChild(document.createElement('hr'));
        i++;
        continue;
      }

      if (BLOCKQUOTE_RE.test(line)) {
        i = parseBlockquote(lines, i, parent, depth);
        continue;
      }

      if (matchListItem(line)) {
        i = parseList(lines, i, parent, depth);
        continue;
      }

      if (i + 1 < lines.length && line.includes('|')) {
        const headerCells = splitTableRow(line);
        if (parseTableAlignment(lines[i + 1], headerCells.length)) {
          i = parseTable(lines, i, parent);
          continue;
        }
      }

      i = parseParagraph(lines, i, parent, mathClosers);
    }
  }

  /**
   * Renders Markdown text into a sanitized DocumentFragment using only DOM
   * creation APIs.
   * @param {string} text
   * @return {!DocumentFragment}
   */
  function renderMarkdown(text) {
    const fragment = document.createDocumentFragment();
    const normalized = String(text ?? '')
      .replace(/\r\n/g, '\n')
      .replace(/\r/g, '\n');
    if (!normalized.trim()) {
      return fragment;
    }
    parseBlocks(normalized.split('\n'), fragment, 0);
    return fragment;
  }

  if (typeof window !== 'undefined') {
    window.renderMarkdown = renderMarkdown;
  }
  if (typeof globalThis !== 'undefined') {
    globalThis.renderMarkdown = renderMarkdown;
  }
})();
