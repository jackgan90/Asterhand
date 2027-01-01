import {t} from "../sharedweb/i18n.mjs";

const columns = {
  nodes: {min: 220, max: 340, initial: 260, css: "--nodes-width"},
  commands: {min: 194, max: 360, initial: 246, css: "--commands-width"},
  workers: {min: 270, max: 300, initial: 284, css: "--workers-sidebar-width"},
};

function bindColumn(handle, spec, listen, set, save) {
  let drag, width = spec.initial;
  const update = next => {
    width = Math.max(spec.min, Math.min(spec.max, Math.round(next)));
    handle.setAttribute("aria-valuenow", String(width));
    set(width);
  };
  handle.setAttribute("aria-valuemin", String(spec.min));
  handle.setAttribute("aria-valuemax", String(spec.max));
  listen(handle, "pointerdown", e => {
    if (e.button !== 0 || drag) return;
    handle.setPointerCapture(e.pointerId);
    drag = {id: e.pointerId, start: e.clientX, width};
  });
  listen(handle, "pointermove", e => {
    if (drag && e.pointerId === drag.id) update(drag.width + e.clientX - drag.start);
  });
  listen(handle, "lostpointercapture", e => {
    if (drag && e.pointerId === drag.id) {
      drag = null;
      save();
    }
  });
  listen(handle, "dblclick", () => { update(spec.initial); save(); });
  listen(handle, "keydown", e => {
    const next = {ArrowLeft: width - 8, ArrowRight: width + 8, Home: spec.min, End: spec.max, Enter: spec.initial};
    if (!Object.hasOwn(next, e.key)) return;
    e.preventDefault();
    update(next[e.key]);
    save();
  });
  return value => update(value || spec.initial);
}

export function createLayout(doc, listen, saveLayout) {
  const root = doc.documentElement, toggle = doc.getElementById("rail-toggle");
  const preference = {expanded: false, nodes: 260, commands: 246, workers: 284};
  const save = () => saveLayout({...preference});
  const restore = Object.entries(columns).map(([id, spec]) => {
    const handle = doc.getElementById(id + "-divider");
    const reset = bindColumn(handle, spec, listen, value => {
      preference[id] = value;
      root.style.setProperty(spec.css, value + "px");
    }, save);
    return () => reset(preference[id]);
  });

  function render() {
    const {expanded} = preference;
    root.dataset.rail = expanded ? "expanded" : "compact";
    toggle.setAttribute("aria-expanded", String(expanded));
    toggle.title = t(expanded ? "web.management.collapse" : "web.management.expand");
    toggle.setAttribute("aria-label", toggle.title);
  }
  listen(toggle, "click", () => {
    preference.expanded = !preference.expanded;
    save();
    render();
  });

  return {
    init(layout) {
      if (layout) Object.assign(preference, layout);
      for (const reset of restore) reset();
      render();
    },
    relocalize: render,
  };
}
