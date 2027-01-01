// The panel tests simulate a minimal DOM. The timeline tests add a scrollable
// viewport, element removal and native disabled-button click handling.

class FakeElement {
  constructor(tag, id = "", initialHeight = 0) {
    this.initialHeight = initialHeight;
    this.tagName = tag.toUpperCase();
    this.id = id;
    this.className = "";
    this.dataset = {};
    this.children = [];
    this.listeners = new Map();
    this._text = "";
    this.open = false;
    this.disabled = false;
    this.checked = false;
    this.title = "";
    this.scrollTop = 0;
    this.scrollHeight = this.initialHeight;
    this.clientHeight = 200;
    this.attrs = new Map();
  }
  setAttribute(k, v) {
    this.attrs.set(k, String(v));
  }
  getAttribute(k) {
    return this.attrs.get(k) ?? null;
  }
  get textContent() {
    if (this.children.length === 0) return this._text;
    return this._text + this.children.map(c => c.textContent).join("");
  }
  set textContent(v) {
    this._text = String(v ?? "");
    this.children = [];
  }
  append(...nodes) {
    for (const n of nodes) {
      if (typeof n === "string") {
        this._text += n;
      } else if (n) {
        n.parentElement = this;
        this.children.push(n);
      }
    }
    this.scrollHeight = Math.max(this.scrollHeight, this.children.length * 40);
  }
  insertBefore(node, before) {
    node.remove();
    node.parentElement = this;
    this.children.splice(before ? this.children.indexOf(before) : this.children.length, 0, node);
  }
  remove() {
    const parent = this.parentElement;
    if (parent) parent.children = parent.children.filter(child => child !== this);
    this.parentElement = null;
  }
  replaceChildren(...nodes) {
    const resetScroll = el => {
      if (!el || typeof el !== "object") return;
      el.scrollTop = 0;
      for (const c of el.children || []) resetScroll(c);
    };
    for (const old of this.children) resetScroll(old);
    this._text = "";
    this.children = [];
    this.scrollTop = 0;
    this.scrollHeight = this.initialHeight;
    this.append(...nodes);
  }
  addEventListener(type, fn) {
    if (!this.listeners.has(type)) this.listeners.set(type, []);
    this.listeners.get(type).push(fn);
  }
  removeEventListener(type, fn) {
    const arr = this.listeners.get(type);
    if (!arr) return;
    const i = arr.indexOf(fn);
    if (i >= 0) arr.splice(i, 1);
  }
  click() {
    for (const fn of this.listeners.get("click") || []) fn({target: this});
  }
  showModal() {
    this.open = true;
  }
  close() {
    this.open = false;
    for (const fn of this.listeners.get("close") || []) fn({target: this});
  }
  querySelector(selector) {
    const cls = selector.startsWith(".") ? selector.slice(1) : "";
    const walk = (el) => {
      for (const c of el.children) {
        if (cls && c.className.split(/\s+/).includes(cls)) return c;
        const found = walk(c);
        if (found) return found;
      }
      return null;
    };
    return walk(this);
  }
  querySelectorAll(selector) {
    const cls = selector.startsWith(".") ? selector.slice(1) : "";
    const tag = cls ? "" : selector.toUpperCase();
    const out = [];
    const walk = (el) => {
      for (const c of el.children) {
        if (cls && c.className.split(/\s+/).includes(cls)) out.push(c);
        else if (tag && c.tagName === tag) out.push(c);
        walk(c);
      }
    };
    walk(this);
    return out;
  }
}

export class TimelineElement extends FakeElement {
  constructor(tag, id) {
    super(tag, id, 1000);
  }

  click() {
    if (!this.disabled) super.click();
  }
}

export function installFakeDOM(Element = FakeElement) {
  const byId = new Map();
  for (const [id, tag] of [
    ["coding-workers", "dialog"],
    ["workers-open", "button"],
    ["workers-refresh", "button"],
    ["workers-include-closed", "input"],
    ["workers-status", "div"],
    ["workers-interactions", "section"],
    ["workers-list", "aside"],
    ["workers-detail", "section"],
  ]) {
    byId.set(id, new Element(tag, id));
  }
  globalThis.document = {
    documentElement: {lang: "zh-CN"},
    createElement: tag => new Element(tag),
    querySelector: sel => sel.startsWith("#") ? (byId.get(sel.slice(1)) || null) : null,
  };
  return byId;
}

export function installTimelineDOM() {
  return installFakeDOM(TimelineElement);
}

export const defer = () => {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return {promise, resolve, reject};
};
