// Zero-dependency DOM and Web Storage stub for Esperanto Node ESM unit tests.

const BOOLEAN_ATTRS = new Set([
  'checked',
  'disabled',
  'hidden',
  'open',
  'readonly',
  'required',
  'selected',
]);

/**
 * Adds or removes a listener entry with deduplication, AbortSignal, and once support.
 * @param {!Map<string, !Array<{fn: !Function, handler: !Function, signal: ?AbortSignal, abortHandler: ?Function}>>} map
 * @param {string} type
 * @param {!Function} fn
 * @param {(!AddEventListenerOptions|boolean)=} opts
 */
function addListener(map, type, fn, opts) {
  if (typeof fn !== 'function') return;
  const options = typeof opts === 'object' && opts !== null ? opts : {};
  if (options.signal && options.signal.aborted) return;

  if (!map.has(type)) {
    map.set(type, []);
  }
  const list = map.get(type);
  if (list.some((entry) => entry.fn === fn)) return;
  const handler = options.once ? (event) => {
    removeListener(map, type, fn);
    return fn(event);
  } : fn;
  const signal = options.signal || null;
  const abortHandler = signal ? () => {
    removeListener(map, type, fn);
  } : null;
  list.push({fn, handler, signal, abortHandler});

  if (signal) {
    signal.addEventListener('abort', abortHandler, {once: true});
  }
}

/**
 * Removes matching listener entries by original function reference and detaches
 * any associated AbortSignal listener.
 * @param {!Map<string, !Array<{fn: !Function, handler: !Function, signal: ?AbortSignal, abortHandler: ?Function}>>} map
 * @param {string} type
 * @param {!Function} fn
 */
function removeListener(map, type, fn) {
  const list = map.get(type);
  if (!list) return;
  const next = [];
  for (const entry of list) {
    if (entry.fn === fn) {
      if (entry.signal && entry.abortHandler &&
          typeof entry.signal.removeEventListener === 'function') {
        entry.signal.removeEventListener('abort', entry.abortHandler);
      }
    } else {
      next.push(entry);
    }
  }
  if (next.length) {
    map.set(type, next);
  } else {
    map.delete(type);
  }
}

/**
 * Dispatches an event object against a listener map.
 * @param {!Map<string, !Array<{fn: !Function, handler: !Function}>>} map
 * @param {!object} target
 * @param {!object} rawEvent
 * @return {boolean}
 */
function dispatchOn(map, target, rawEvent) {
  const event = rawEvent;
  if (event.target == null) event.target = target;
  event.currentTarget = target;
  if (typeof event.defaultPrevented !== 'boolean') {
    event.defaultPrevented = false;
  }
  if (typeof event.preventDefault !== 'function') {
    event.preventDefault = () => {
      event.defaultPrevented = true;
    };
  }
  const list = (map.get(event.type) || []).slice();
  for (const entry of list) {
    entry.handler(event);
  }
  return !event.defaultPrevented;
}

/**
 * Minimal DOM Text node stub.
 */
export class FakeTextNode {
  /**
   * @param {string=} data
   */
  constructor(data = '') {
    this.nodeType = 3;
    this.data = String(data);
    this.parentNode = null;
  }

  /** @return {string} */
  get textContent() {
    return this.data;
  }

  /** @param {*} value */
  set textContent(value) {
    this.data = value == null ? '' : String(value);
  }

  /** Detaches this text node from its parent. */
  remove() {
    if (this.parentNode) {
      this.parentNode.removeChild(this);
    }
  }

  /**
   * Returns true only when node is this text node itself.
   * @param {*} node
   * @return {boolean}
   */
  contains(node) {
    return node === this;
  }
}

/**
 * Coerces an appendable argument into one or more DOM child nodes.
 * Preserves null/undefined as literal text ("null"/"undefined") to match real DOM.
 * @param {*} value
 * @return {!Array<!FakeElement|!FakeTextNode>}
 */
function materializeNodes(value) {
  if (value instanceof FakeFragment) {
    const moved = value.children.slice();
    value.children = [];
    for (const child of moved) {
      child.parentNode = null;
    }
    return moved;
  }
  if (value instanceof FakeElement || value instanceof FakeTextNode) {
    if (value.parentNode) {
      value.parentNode.removeChild(value);
    }
    return [value];
  }
  return [new FakeTextNode(String(value))];
}

/**
 * Splits a selector string by a delimiter outside quotes and brackets.
 * @param {string} selector
 * @param {string} delim
 * @return {!Array<string>}
 */
function splitOutsideBrackets(selector, delim) {
  const parts = [];
  let buf = '';
  let inBrackets = 0;
  let quote = '';
  for (let i = 0; i < selector.length; i++) {
    const ch = selector[i];
    if (quote) {
      buf += ch;
      if (ch === quote && selector[i - 1] !== '\\') quote = '';
      continue;
    }
    if (ch === '"' || ch === "'") {
      quote = ch;
      buf += ch;
      continue;
    }
    if (ch === '[') {
      inBrackets++;
      buf += ch;
      continue;
    }
    if (ch === ']') {
      if (inBrackets > 0) inBrackets--;
      buf += ch;
      continue;
    }
    if (ch === delim && inBrackets === 0) {
      if (buf.trim()) parts.push(buf.trim());
      buf = '';
      continue;
    }
    buf += ch;
  }
  if (buf.trim()) parts.push(buf.trim());
  return parts;
}

/**
 * Parses a single compound selector (e.g. `a.ref-link[href^="#post/"]`).
 * @param {string} raw
 * @return {{tag: string, id: string, classes: !Array<string>, attrs: !Array<{name: string, op: string, value: string}>}}
 */
function parseCompoundSelector(raw) {
  const result = {tag: '', id: '', classes: [], attrs: []};
  let i = 0;
  const s = raw.trim();
  while (i < s.length) {
    const ch = s[i];
    if (ch === '#') {
      i++;
      let name = '';
      while (i < s.length && /[A-Za-z0-9_-]/.test(s[i])) name += s[i++];
      result.id = name;
    } else if (ch === '.') {
      i++;
      let name = '';
      while (i < s.length && /[A-Za-z0-9_-]/.test(s[i])) name += s[i++];
      if (name) result.classes.push(name);
    } else if (ch === '[') {
      i++;
      let body = '';
      let quote = '';
      while (i < s.length && (quote || s[i] !== ']')) {
        const c = s[i++];
        if (quote) {
          if (c === quote && s[i - 2] !== '\\') quote = '';
        } else if (c === '"' || c === "'") {
          quote = c;
        }
        body += c;
      }
      if (s[i] === ']') i++;
      const m = body.trim().match(/^([A-Za-z0-9_:-]+)(?:\s*(\^=|\$=|\*=|=)\s*(?:"([^"]*)"|'([^']*)'|([^\]]*)))?$/);
      if (m) {
        result.attrs.push({
          name: m[1].toLowerCase(),
          op: m[2] || '',
          value: m[3] ?? m[4] ?? (m[5] ? m[5].trim() : ''),
        });
      }
    } else if (/[A-Za-z*]/.test(ch)) {
      let tag = '';
      while (i < s.length && /[A-Za-z0-9*-]/.test(s[i])) tag += s[i++];
      result.tag = tag.toLowerCase();
    } else {
      i++;
    }
  }
  return result;
}

/**
 * Checks whether a single element matches a parsed compound selector.
 * @param {!FakeElement} el
 * @param {string} raw
 * @return {boolean}
 */
function matchesCompound(el, raw) {
  if (!(el instanceof FakeElement)) return false;
  const parsed = parseCompoundSelector(raw);
  if (parsed.tag && parsed.tag !== '*' && el.tagName.toLowerCase() !== parsed.tag) {
    return false;
  }
  if (parsed.id && el.id !== parsed.id) {
    return false;
  }
  for (const cls of parsed.classes) {
    if (!el.classList.contains(cls)) return false;
  }
  for (const attr of parsed.attrs) {
    const present = hasElementAttr(el, attr.name);
    if (!attr.op) {
      if (!present) return false;
      continue;
    }
    const val = el.getAttribute(attr.name) ?? '';
    if (attr.op === '=' && val !== attr.value) return false;
    if (attr.op === '^=' && !val.startsWith(attr.value)) return false;
    if (attr.op === '$=' && !val.endsWith(attr.value)) return false;
    if (attr.op === '*=' && !val.includes(attr.value)) return false;
  }
  return true;
}

/**
 * Checks attribute presence including boolean DOM properties.
 * @param {!FakeElement} el
 * @param {string} name
 * @return {boolean}
 */
function hasElementAttr(el, name) {
  if (name === 'checked') return Boolean(el.checked) || el.attributes.has('checked');
  if (name === 'hidden') return Boolean(el.hidden) || el.attributes.has('hidden');
  if (name === 'open') return Boolean(el.open) || el.attributes.has('open');
  if (name === 'disabled') return Boolean(el.disabled) || el.attributes.has('disabled');
  if (name === 'required') return Boolean(el.required) || el.attributes.has('required');
  if (name === 'readonly') return Boolean(el.readOnly) || el.attributes.has('readonly');
  if (name === 'selected') return Boolean(el.selected) || el.attributes.has('selected');
  if (name === 'id') return Boolean(el.id) || el.attributes.has('id');
  if (name === 'class') return Boolean(el.className) || el.attributes.has('class');
  if (name === 'type') return Boolean(el.type) || el.attributes.has('type');
  return el.attributes.has(name);
}

/**
 * Parses a complex selector into right-to-left combinator steps.
 * Supports descendant (` `) and child (`>`) combinators.
 * @param {string} selector
 * @return {!Array<{compound: string, combinator: string}>}
 */
function parseComplexSelector(selector) {
  const tokens = [];
  let buf = '';
  let inBrackets = 0;
  let quote = '';
  for (let i = 0; i < selector.length; i++) {
    const ch = selector[i];
    if (quote) {
      buf += ch;
      if (ch === quote && selector[i - 1] !== '\\') quote = '';
      continue;
    }
    if (ch === '"' || ch === "'") {
      quote = ch;
      buf += ch;
      continue;
    }
    if (ch === '[') {
      inBrackets++;
      buf += ch;
      continue;
    }
    if (ch === ']') {
      if (inBrackets > 0) inBrackets--;
      buf += ch;
      continue;
    }
    if (inBrackets === 0 && ch === '>') {
      if (buf.trim()) tokens.push(buf.trim());
      tokens.push('>');
      buf = '';
      continue;
    }
    if (inBrackets === 0 && /\s/.test(ch)) {
      if (buf.trim()) {
        tokens.push(buf.trim());
        buf = '';
      }
      continue;
    }
    buf += ch;
  }
  if (buf.trim()) tokens.push(buf.trim());

  const steps = [];
  let pendingComb = '';
  for (const tok of tokens) {
    if (tok === '>') {
      pendingComb = '>';
    } else {
      steps.push({compound: tok, combinator: steps.length ? (pendingComb || ' ') : ''});
      pendingComb = '';
    }
  }
  return steps;
}

/**
 * Checks whether an element matches a complex selector within root descendants.
 * @param {!FakeElement} el
 * @param {string} complexSelector
 * @return {boolean}
 */
function matchesComplex(el, complexSelector) {
  const steps = parseComplexSelector(complexSelector);
  if (!steps.length) return false;
  if (!matchesCompound(el, steps[steps.length - 1].compound)) return false;

  let cur = el;
  for (let i = steps.length - 2; i >= 0; i--) {
    const comb = steps[i + 1].combinator;
    const needed = steps[i].compound;
    if (comb === '>') {
      const parent = cur.parentElement;
      if (!parent || !matchesCompound(parent, needed)) return false;
      cur = parent;
    } else {
      let ancestor = cur.parentElement;
      let matched = false;
      while (ancestor) {
        if (matchesCompound(ancestor, needed)) {
          cur = ancestor;
          matched = true;
          break;
        }
        ancestor = ancestor.parentElement;
      }
      if (!matched) return false;
    }
  }
  return true;
}

/**
 * Collects descendant elements in pre-order traversal.
 * @param {!FakeElement|!FakeFragment} root
 * @param {!Array<!FakeElement>} out
 */
function collectElements(root, out) {
  for (const child of root.children) {
    if (child instanceof FakeElement) {
      out.push(child);
      collectElements(child, out);
    }
  }
}

/**
 * Minimal DOM DocumentFragment stub.
 */
export class FakeFragment {
  constructor() {
    this.nodeType = 11;
    this.children = [];
    this.parentNode = null;
  }

  /** @return {!Array<!FakeElement|!FakeTextNode>} */
  get childNodes() {
    return this.children;
  }

  /** @return {!FakeElement|!FakeTextNode|null} */
  get firstChild() {
    return this.children.length ? this.children[0] : null;
  }

  /** @return {string} */
  get textContent() {
    return this.children.map((child) => (
      typeof child === 'string' ? child : child.textContent
    )).join('');
  }

  /** @param {...*} nodes */
  append(...nodes) {
    for (const raw of nodes) {
      for (const node of materializeNodes(raw)) {
        node.parentNode = this;
        this.children.push(node);
      }
    }
  }

  /**
   * Appends a single node, flattening fragments.
   * @param {!FakeElement|!FakeTextNode|!FakeFragment} child
   * @return {!FakeElement|!FakeTextNode|!FakeFragment}
   */
  appendChild(child) {
    if (child instanceof FakeFragment) {
      const moved = child.children.slice();
      child.children = [];
      for (const item of moved) {
        item.parentNode = this;
        this.children.push(item);
      }
      return child;
    }
    if (child.parentNode) {
      child.parentNode.removeChild(child);
    }
    child.parentNode = this;
    this.children.push(child);
    return child;
  }

  /**
   * Removes a direct child node.
   * @param {!FakeElement|!FakeTextNode} child
   * @return {!FakeElement|!FakeTextNode}
   */
  removeChild(child) {
    const idx = this.children.indexOf(child);
    if (idx === -1) {
      throw new Error('Node is not a child');
    }
    this.children.splice(idx, 1);
    child.parentNode = null;
    return child;
  }

  /** @param {...*} nodes */
  replaceChildren(...nodes) {
    for (const child of this.children) {
      if (child && typeof child === 'object') {
        child.parentNode = null;
      }
    }
    this.children = [];
    this.append(...nodes);
  }

  /**
   * @param {string} selector
   * @return {!Array<!FakeElement>}
   */
  querySelectorAll(selector) {
    const list = splitOutsideBrackets(selector, ',');
    const all = [];
    collectElements(this, all);
    return all.filter((el) => list.some((part) => matchesComplex(el, part)));
  }

  /**
   * @param {string} selector
   * @return {!FakeElement|null}
   */
  querySelector(selector) {
    return this.querySelectorAll(selector)[0] || null;
  }
}

/**
 * Minimal HTMLElement/Element stub covering APIs used by Esperanto modules.
 */
export class FakeElement {
  /**
   * @param {string} tagName
   * @param {string|null=} namespaceURI
   */
  constructor(tagName, namespaceURI = null) {
    this.nodeType = 1;
    this.namespaceURI = namespaceURI;
    this.tagName = namespaceURI ? String(tagName) : String(tagName).toUpperCase();
    this._id = '';
    this._className = '';
    this._type = '';
    this.value = '';
    this.placeholder = '';
    this.name = '';
    this.required = false;
    this.readOnly = false;
    this.disabled = false;
    this._checked = false;
    this.hidden = false;
    this.open = false;
    this.selected = false;
    this.rows = 0;
    this.tabIndex = 0;
    this.htmlFor = '';
    this.dateTime = '';
    this.autocomplete = '';
    this.spellcheck = false;
    this.parentNode = null;
    this.children = [];
    this.dataset = {};
    this.attributes = new Map();
    this.listeners = new Map();
    this.isContentEditable = false;
    this.focusedCount = 0;
    this.blurredCount = 0;
    this.scrollIntoViewCount = 0;
    this._connected = false;
    this._ownerDocument = null;

    const el = this;
    this.classList = {
      add(...classes) {
        const tokens = el._classTokens();
        for (const cls of classes) {
          if (cls && !tokens.includes(cls)) tokens.push(cls);
        }
        el.className = tokens.join(' ');
      },
      remove(...classes) {
        const removeSet = new Set(classes);
        const tokens = el._classTokens().filter((t) => !removeSet.has(t));
        el.className = tokens.join(' ');
      },
      contains(cls) {
        return el._classTokens().includes(cls);
      },
      toggle(cls, force) {
        const has = el._classTokens().includes(cls);
        const next = force === undefined ? !has : Boolean(force);
        if (next) {
          this.add(cls);
        } else {
          this.remove(cls);
        }
        return next;
      },
    };
  }

  /** @return {!Array<string>} */
  _classTokens() {
    return this._className.split(/\s+/).filter(Boolean);
  }

  /** @return {string} */
  get id() {
    return this._id;
  }

  /** @return {boolean} */
  get checked() {
    return this._checked;
  }

  /**
   * Returns the root container to search for radios in this element's group.
   * @param {?FakeElement} form
   * @return {?(!FakeElement|!FakeFragment)}
   */
  _radioGroupRoot(form) {
    if (form) return form;
    if (this.isConnected && this._ownerDocument) {
      return this._ownerDocument.body;
    }
    let cur = this;
    while (cur.parentNode) {
      cur = cur.parentNode;
    }
    return cur;
  }

  /** @param {*} value */
  set checked(value) {
    const next = Boolean(value);
    this._checked = next;
    if (next && this.tagName === 'INPUT' &&
        String(this.type).toLowerCase() === 'radio' && this.name) {
      const form = this.closest('form');
      const root = this._radioGroupRoot(form);
      if (root && typeof root.querySelectorAll === 'function') {
        for (const other of root.querySelectorAll('input')) {
          if (other !== this &&
              String(other.type).toLowerCase() === 'radio' &&
              other.name === this.name &&
              other.closest('form') === form) {
            other._checked = false;
          }
        }
      }
    }
  }

  /** @param {string} value */
  set id(value) {
    this._id = String(value ?? '');
    if (this._id) {
      this.attributes.set('id', this._id);
    } else {
      this.attributes.delete('id');
    }
  }

  /** @return {string} */
  get type() {
    return this._type;
  }

  /** @param {string} value */
  set type(value) {
    this._type = String(value ?? '').toLowerCase();
    if (this._type) {
      this.attributes.set('type', this._type);
    } else {
      this.attributes.delete('type');
    }
  }

  /** @return {string} */
  get className() {
    return this._className;
  }

  /** @param {string} value */
  set className(value) {
    this._className = String(value ?? '');
    if (this._className) {
      this.attributes.set('class', this._className);
    } else {
      this.attributes.delete('class');
    }
  }

  /** @return {!Array<!FakeElement|!FakeTextNode>} */
  get childNodes() {
    return this.children;
  }

  /** @return {!FakeElement|null} */
  get parentElement() {
    return this.parentNode instanceof FakeElement ? this.parentNode : null;
  }

  /** @return {!FakeElement|!FakeTextNode|null} */
  get firstChild() {
    return this.children.length ? this.children[0] : null;
  }

  /** @return {boolean} */
  get isConnected() {
    let cur = this;
    while (cur) {
      if (cur._connected) return true;
      cur = cur.parentNode;
    }
    return false;
  }

  /**
   * Marks this element as connected or disconnected from the document tree.
   * @param {boolean=} connected
   */
  markConnected(connected = true) {
    this._connected = Boolean(connected);
  }

  /** @return {string} */
  get textContent() {
    return this.children.map((child) => (
      typeof child === 'string' ? child : child.textContent
    )).join('');
  }

  /** @param {*} value */
  set textContent(value) {
    for (const child of this.children) {
      if (child && typeof child === 'object') {
        child.parentNode = null;
      }
    }
    this.children = [];
    if (value != null && value !== '') {
      const text = new FakeTextNode(String(value));
      text.parentNode = this;
      this.children.push(text);
    }
  }

  /**
   * @param {string} name
   * @param {*} value
   */
  setAttribute(name, value) {
    const key = String(name).toLowerCase();
    const str = String(value);
    if (key === 'class') {
      this.className = str;
      return;
    }
    if (key === 'id') {
      this.id = str;
      return;
    }
    if (key === 'checked') this.checked = true;
    if (key === 'type') {
      this.type = str;
      return;
    }
    if (key === 'hidden') this.hidden = true;
    if (key === 'open') this.open = true;
    if (key === 'disabled') this.disabled = true;
    if (key === 'required') this.required = true;
    if (key === 'readonly') this.readOnly = true;
    if (key === 'selected') this.selected = true;
    this.attributes.set(key, str);
  }

  /**
   * @param {string} name
   * @return {string|null}
   */
  getAttribute(name) {
    const key = String(name).toLowerCase();
    if (key === 'class') {
      return this._className || (this.attributes.has('class') ? this.attributes.get('class') : null);
    }
    if (key === 'id') {
      return this._id || (this.attributes.has('id') ? this.attributes.get('id') : null);
    }
    if (key === 'type') {
      return this._type || (this.attributes.has('type') ? this.attributes.get('type') : null);
    }
    return this.attributes.has(key) ? this.attributes.get(key) : null;
  }

  /**
   * @param {string} name
   * @return {boolean}
   */
  hasAttribute(name) {
    return hasElementAttr(this, String(name).toLowerCase());
  }

  /** @param {string} name */
  removeAttribute(name) {
    const key = String(name).toLowerCase();
    if (key === 'class') {
      this.className = '';
      return;
    }
    if (key === 'id') {
      this.id = '';
      return;
    }
    if (key === 'type') {
      this.type = '';
      return;
    }
    if (BOOLEAN_ATTRS.has(key)) {
      if (key === 'readonly') {
        this.readOnly = false;
      } else {
        this[key] = false;
      }
    }
    this.attributes.delete(key);
  }

  /**
   * Appends nodes matching real DOM behavior (does NOT silently drop null/undefined).
   * @param {...*} nodes
   */
  append(...nodes) {
    for (const raw of nodes) {
      for (const node of materializeNodes(raw)) {
        node.parentNode = this;
        this.children.push(node);
      }
    }
  }

  /**
   * Appends a single child node, flattening DocumentFragments.
   * @param {!FakeElement|!FakeTextNode|!FakeFragment} child
   * @return {!FakeElement|!FakeTextNode|!FakeFragment}
   */
  appendChild(child) {
    if (child instanceof FakeFragment) {
      const moved = child.children.slice();
      child.children = [];
      for (const item of moved) {
        item.parentNode = this;
        this.children.push(item);
      }
      return child;
    }
    if (child.parentNode) {
      child.parentNode.removeChild(child);
    }
    child.parentNode = this;
    this.children.push(child);
    return child;
  }

  /**
   * Removes a direct child node.
   * @param {!FakeElement|!FakeTextNode} child
   * @return {!FakeElement|!FakeTextNode}
   */
  removeChild(child) {
    const idx = this.children.indexOf(child);
    if (idx === -1) {
      throw new Error('Node is not a child');
    }
    this.children.splice(idx, 1);
    child.parentNode = null;
    return child;
  }

  /** @param {...*} nodes */
  replaceChildren(...nodes) {
    for (const child of this.children) {
      if (child && typeof child === 'object') {
        child.parentNode = null;
      }
    }
    this.children = [];
    this.append(...nodes);
  }

  /** @param {...*} nodes */
  replaceWith(...nodes) {
    if (!this.parentNode) return;
    const parent = this.parentNode;
    const idx = parent.children.indexOf(this);
    if (idx === -1) return;
    const inserted = [];
    for (const raw of nodes) {
      for (const node of materializeNodes(raw)) {
        node.parentNode = parent;
        inserted.push(node);
      }
    }
    this.parentNode = null;
    parent.children.splice(idx, 1, ...inserted);
  }

  /** Detaches this element from its parent node. */
  remove() {
    if (this.parentNode) {
      this.parentNode.removeChild(this);
    }
  }

  /**
   * Returns true if node is this element or a descendant.
   * @param {*} node
   * @return {boolean}
   */
  contains(node) {
    let cur = node;
    while (cur) {
      if (cur === this) return true;
      cur = cur.parentNode;
    }
    return false;
  }

  /**
   * Walks up the element chain to find the nearest match for selector.
   * @param {string} selector
   * @return {!FakeElement|null}
   */
  closest(selector) {
    const list = splitOutsideBrackets(selector, ',');
    let cur = this;
    while (cur instanceof FakeElement) {
      if (list.some((part) => matchesCompound(cur, part))) {
        return cur;
      }
      cur = cur.parentElement;
    }
    return null;
  }

  /**
   * @param {string} type
   * @param {!Function} fn
   * @param {(!AddEventListenerOptions|boolean)=} opts
   */
  addEventListener(type, fn, opts) {
    addListener(this.listeners, type, fn, opts);
  }

  /**
   * @param {string} type
   * @param {!Function} fn
   */
  removeEventListener(type, fn) {
    removeListener(this.listeners, type, fn);
  }

  /**
   * Dispatches an event on this element only (does not bubble).
   * @param {!object} event
   * @return {boolean}
   */
  dispatchEvent(event) {
    return dispatchOn(this.listeners, this, event);
  }

  /** Triggers a click event on this element. */
  click() {
    if (this.disabled) return;
    const isUncheckedRadio = this.tagName === 'INPUT' &&
      String(this.type).toLowerCase() === 'radio' && !this.checked;
    let prevCheckedRadios = [];
    if (isUncheckedRadio) {
      if (this.name) {
        const form = this.closest('form');
        const root = this._radioGroupRoot(form);
        if (root && typeof root.querySelectorAll === 'function') {
          prevCheckedRadios = root.querySelectorAll('input').filter(
            (other) => other !== this &&
              String(other.type).toLowerCase() === 'radio' &&
              other.name === this.name &&
              other.closest('form') === form &&
              other._checked,
          );
        }
      }
      this.checked = true;
    }
    const notCancelled = this.dispatchEvent({
      type: 'click',
      target: this,
      bubbles: true,
      cancelable: true,
    });
    if (isUncheckedRadio) {
      if (!notCancelled) {
        this._checked = false;
        for (const prev of prevCheckedRadios) {
          prev._checked = true;
        }
        return;
      }
      this.dispatchEvent({type: 'input', target: this, bubbles: true});
      this.dispatchEvent({type: 'change', target: this, bubbles: true});
    }
  }

  /** Moves document focus to this element and records focusedCount. */
  focus() {
    this.focusedCount += 1;
    const doc = this._ownerDocument || globalThis.document;
    if (doc) {
      doc.activeElement = this;
    }
  }

  /** Clears document focus if this element is active and records blurredCount. */
  blur() {
    this.blurredCount += 1;
    const doc = this._ownerDocument || globalThis.document;
    if (doc && doc.activeElement === this) {
      doc.activeElement = null;
    }
  }

  /** No-op scrollIntoView helper that records invocation count. */
  scrollIntoView() {
    this.scrollIntoViewCount += 1;
  }

  /** No-op select helper for copy fallback textareas. */
  select() {}

  /** Opens this dialog element modally. */
  showModal() {
    this.open = true;
  }

  /**
   * Closes this dialog element and fires a close event if it was open.
   * Note: native HTMLDialogElement.close() queues the `close` event
   * asynchronously; this stub dispatches it synchronously for deterministic
   * unit tests. Tests covering async stale-close races dispatch `close`
   * explicitly after reopening.
   */
  close() {
    if (!this.open) return;
    this.open = false;
    this.dispatchEvent({type: 'close', target: this});
  }

  /**
   * @param {string} selector
   * @return {!Array<!FakeElement>}
   */
  querySelectorAll(selector) {
    const list = splitOutsideBrackets(selector, ',');
    const all = [];
    collectElements(this, all);
    return all.filter((el) => list.some((part) => matchesComplex(el, part)));
  }

  /**
   * @param {string} selector
   * @return {!FakeElement|null}
   */
  querySelector(selector) {
    return this.querySelectorAll(selector)[0] || null;
  }
}

/**
 * In-memory Storage stub implementing getItem/setItem/removeItem/clear/key/length.
 */
export class MemoryStorage {
  constructor() {
    this._map = new Map();
  }

  /** @return {number} */
  get length() {
    return this._map.size;
  }

  /**
   * @param {string} key
   * @return {string|null}
   */
  getItem(key) {
    const k = String(key);
    return this._map.has(k) ? this._map.get(k) : null;
  }

  /**
   * @param {string} key
   * @param {*} value
   */
  setItem(key, value) {
    this._map.set(String(key), String(value));
  }

  /** @param {string} key */
  removeItem(key) {
    this._map.delete(String(key));
  }

  /** Clears all stored entries. */
  clear() {
    this._map.clear();
  }

  /**
   * @param {number} index
   * @return {string|null}
   */
  key(index) {
    const keys = Array.from(this._map.keys());
    return index >= 0 && index < keys.length ? keys[index] : null;
  }
}

const GLOBAL_KEYS = [
  'document',
  'window',
  'location',
  'Element',
  'HTMLElement',
  'localStorage',
  'sessionStorage',
];

/**
 * Installs fake DOM and Web Storage globals onto globalThis.
 * Call `restore()` in test teardown to restore original descriptors.
 * @return {{
 *   document: !object,
 *   window: !object,
 *   location: {origin: string, host: string, pathname: string, hash: string},
 *   localStorage: !MemoryStorage,
 *   sessionStorage: !MemoryStorage,
 *   modal: !FakeElement,
 *   notice: !FakeElement,
 *   elementsById: !Map<string, !FakeElement>,
 *   restore: !Function,
 * }}
 */
export function installDomGlobals() {
  const savedDescriptors = new Map();
  for (const key of GLOBAL_KEYS) {
    savedDescriptors.set(key, Object.getOwnPropertyDescriptor(globalThis, key));
  }

  const elementsById = new Map();
  const localStorage = new MemoryStorage();
  const sessionStorage = new MemoryStorage();
  const location = {
    origin: 'http://127.0.0.1:8080',
    host: '127.0.0.1:8080',
    pathname: '/',
    hash: '',
  };

  const docListeners = new Map();
  const winListeners = new Map();

  const documentElement = new FakeElement('html');
  documentElement.markConnected(true);
  const body = new FakeElement('body');
  documentElement.append(body);

  const modal = new FakeElement('dialog');
  modal.id = 'modal';
  modal.markConnected(true);
  const notice = new FakeElement('div');
  notice.id = 'notice';
  notice.markConnected(true);

  body.append(modal, notice);
  elementsById.set('modal', modal);
  elementsById.set('notice', notice);

  const document = {
    documentElement,
    body,
    activeElement: null,
    createElement(tag) {
      const node = new FakeElement(tag);
      node._ownerDocument = document;
      return node;
    },
    createElementNS(ns, tag) {
      const node = new FakeElement(tag, ns);
      node._ownerDocument = document;
      return node;
    },
    createTextNode(text) {
      return new FakeTextNode(text);
    },
    createDocumentFragment() {
      return new FakeFragment();
    },
    getElementById(id) {
      return elementsById.get(id) || null;
    },
    querySelector(selector) {
      return body.querySelector(selector);
    },
    querySelectorAll(selector) {
      return body.querySelectorAll(selector);
    },
    addEventListener(type, fn, opts) {
      addListener(docListeners, type, fn, opts);
    },
    removeEventListener(type, fn) {
      removeListener(docListeners, type, fn);
    },
    dispatchEvent(event) {
      return dispatchOn(docListeners, document, event);
    },
  };

  modal._ownerDocument = document;
  notice._ownerDocument = document;
  body._ownerDocument = document;
  documentElement._ownerDocument = document;

  const window = {
    document,
    location,
    localStorage,
    sessionStorage,
    getSelection() {
      return null;
    },
    addEventListener(type, fn, opts) {
      addListener(winListeners, type, fn, opts);
    },
    removeEventListener(type, fn) {
      removeListener(winListeners, type, fn);
    },
    dispatchEvent(event) {
      return dispatchOn(winListeners, window, event);
    },
  };

  const values = {
    document,
    window,
    location,
    Element: FakeElement,
    HTMLElement: FakeElement,
    localStorage,
    sessionStorage,
  };
  for (const [key, value] of Object.entries(values)) {
    Object.defineProperty(globalThis, key, {
      value,
      configurable: true,
      writable: true,
    });
  }

  function restore() {
    for (const [key, desc] of savedDescriptors.entries()) {
      if (desc) {
        Object.defineProperty(globalThis, key, desc);
      } else {
        delete globalThis[key];
      }
    }
  }

  return {
    document,
    window,
    location,
    localStorage,
    sessionStorage,
    modal,
    notice,
    elementsById,
    restore,
  };
}

// Match the host envelope around per-view test fixtures. Capture the session
// before awaiting an operation because the user may switch projects mid-flight.
export function mockHost(handle) {
  return async (url, options = {}) => {
    if (url !== '/api/v1/execute') return handle(url, options);
    const key = 'esperanto:session:' + location.origin;
    const {project} = JSON.parse(sessionStorage.getItem(key));
    const {request_id: requestID} = JSON.parse(options.body);
    const response = await handle(url, options);
    if (!response.ok) return response;
    return {
      ...response,
      json: async () => ({
        schema_version: 1, project, request_id: requestID, ...await response.json(),
      }),
    };
  };
}
