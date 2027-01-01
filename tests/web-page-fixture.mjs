import {domFixture, clockFixture, tick} from "./web-fixture.mjs";

let sequence = 0;
export async function page(t, handler = () => undefined, setup = () => {}) {
  let app;
  const dom = domFixture(), clock = clockFixture(), requests = [], streams = [];
  setup(dom);
  const info = {node_id:"local", name:"Test node", ready:true, version:"test"};
  const storage = new Map();
  const restore = [];
  const globals = {
    document:dom.document, window:new EventTarget(), location:{hash:"",pathname:"/"}, history:{replaceState() {}},
    sessionStorage:{getItem:k => storage.get(k), setItem:(k,v) => storage.set(k,v), removeItem:k => storage.delete(k)},
    FormData:class { constructor(form) { this.form = form; } get(key) { const f = this.form.elements[key]; return f?.checked ? "on" : f?.value || ""; } },
    confirm:() => false, prompt:() => null,
    navigator:{languages:["zh-CN"], clipboard:{writeText:async () => {}}},
    ...Object.fromEntries(["setTimeout","clearTimeout","setInterval","clearInterval"].map(key => [key, clock[key].bind(clock)])),
    EventSource:class extends EventTarget { constructor() { super(); streams.push(this); } close() { this.closed = true; } },
    fetch:async (path, options = {}) => {
      const body = options.body && JSON.parse(options.body);
      requests.push({path, options, body});
      const result = await handler(path, body, options);
      const data = result ?? ({"/api/session":{csrf:"test-csrf"}, "/api/info":info, "/api/peers":[]}[path] || {});
      return {ok:true, json:async () => data};
    },
  };
  for (const [key, value] of Object.entries(globals)) {
    restore.push([key, Object.getOwnPropertyDescriptor(globalThis,key)]);
    Object.defineProperty(globalThis,key,{value, configurable:true,writable:true});
  }
  t.after(() => {
    globals.window.dispatchEvent(new Event("pagehide"));
    app?.dispose();
    for (const [key, descriptor] of restore) descriptor ? Object.defineProperty(globalThis,key,descriptor) : delete globalThis[key];
  });
  ({app} = await import(`../web/app.js?test=${++sequence}`));
  await tick();
  function choose(choice) {
    const dialog = dom.document.body.children.find(el => el.className === "management-confirm" && el.open);
    if (!dialog) throw new Error("expected an open confirmation dialog");
    dialog.querySelectorAll("button").find(el => el.dataset.choice === choice).fire("click");
  }
  return {...dom, clock, requests, streams, storage, info, app, window:globals.window, choose};
}
