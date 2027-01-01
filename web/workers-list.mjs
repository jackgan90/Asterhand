import {node} from "./sharedweb/ui.mjs";
import {t} from "./sharedweb/i18n.mjs";
import {createListReconciler} from "./sharedassets/list-reconciler.mjs";
import {workspaceFolderName} from "./sharedassets/worker-interaction-model.mjs";
import {stateTone} from "./sharedweb/workers-timeline-format.mjs";
import {setText, setTone} from "./settings-feedback.mjs";

const stateKeys = {
  idle: "web.workers.state_idle",
  running: "web.workers.state_running",
  reconciliation_required: "web.workers.state_reconciliation_required",
  closed: "web.workers.state_closed",
};

export function accessLabel(mode) {
  return t(mode === "workspace_write" ? "web.workers.access_workspace_write" : "web.workers.access_read_only");
}

// The icon is decorative. The full harness identifier remains selectable
// from the detail header even when the sidebar is narrow.
const harnessPaths = {
  codex: "M7 5 2 10l5 5m6-10 5 5-5 5m-2-12L9 17",
  antigravity: "M2 16 9 4q1-2 2 0l7 12M6 13l4-2 4 2",
  "claude-code": "M10 2v16M2 10h16M4 4l12 12M4 16 16 4",
  "deepseek-harness": "M2 7q6 0 10 4l5-6v6q0 6-7 6T2 7Zm4 3h1",
};

function harnessIcon() {
  const ns = "http://www.w3.org/2000/svg";
  const icon = document.createElementNS(ns, "svg");
  icon.setAttribute("viewBox", "0 0 20 20");
  icon.setAttribute("aria-hidden", "true");
  icon.setAttribute("class", "worker-harness-icon");
  const path = document.createElementNS(ns, "path");
  icon.append(path);
  return {icon, path};
}

function createEntry(w, selection, onSelect, desktop) {
  const btn = node("button", null, "worker-list-item");
  btn.type = "button";
  const top = node("div", null, "worker-item-top");
  const title = node("strong", "");
  const state = node("span", "", "badge");
  const pending = desktop ? node("span", "", "worker-pending") : null;
  const glyph = desktop ? harnessIcon() : null;
  if (glyph) top.append(glyph.icon);
  top.append(title);
  if (pending) top.append(pending);
  top.append(state);

  const sub = node("div", null, "worker-item-sub");
  const workspace = node("span", "");
  const meta = node("span", "");
  sub.append(workspace, meta);
  btn.append(top, sub);
  const id = w.worker_id;
  btn.addEventListener("click", () => onSelect(id));
  const row = node("div", null, "worker-list-row");
  row.dataset.workerId = id;
  row.append(selection.checkbox(w), btn);
  return {row, btn, title, state, workspace, meta, pending, glyph};
}

function patchEntry(entry, w) {
  setText(entry.title, w.alias || w.worker_id);
  setText(entry.state, stateKeys[w.state] ? t(stateKeys[w.state]) : w.state);
  setTone(entry.state, stateTone(w.state));
  setText(entry.workspace, workspaceFolderName(w.workspace_root));
  setText(entry.meta, [w.harness_id, accessLabel(w.access_mode)].filter(Boolean).join(" · "));
  if (entry.glyph && entry.glyph.icon.dataset.harness !== w.harness_id) {
    entry.glyph.icon.dataset.harness = w.harness_id;
    const path = Object.hasOwn(harnessPaths, w.harness_id) ? harnessPaths[w.harness_id] : "M3 5l5 5-5 5m7 0h7";
    entry.glyph.path.setAttribute("d", path);
  }
}

export function createWorkerList(container, {selection, onSelect, desktop}) {
  const entries = new Map();
  const empty = node("div", null, "empty");
  let counts = new Map();
  const reconcile = createListReconciler(container, {
    key: w => w.worker_id,
    create(w) {
      const entry = createEntry(w, selection, onSelect, desktop);
      entries.set(w.worker_id, entry);
      return entry.row;
    },
    update: (_row, w) => patchEntry(entries.get(w.worker_id), w),
    dispose: row => entries.delete(row.dataset.workerId),
  });

  function paintPending() {
    for (const [id, {pending}] of entries) {
      if (!pending) continue;
      const count = counts.get(id) || 0;
      pending.hidden = !count;
      setText(pending, String(count));
      pending.title = t("web.workers.pending_count", {count});
      pending.setAttribute("aria-label", pending.title);
    }
  }

  return {
    pending(items) {
      counts = new Map();
      for (const {worker_id: id} of items) counts.set(id, (counts.get(id) || 0) + 1);
      paintPending();
    },
    controls(selected, busy) {
      for (const [id, {btn}] of entries) {
        if (id === selected) btn.dataset.selected = "true";
        else delete btn.dataset.selected;
        btn.disabled = busy;
      }
    },
    render(workers) {
      const focused = /** @type {HTMLInputElement | HTMLButtonElement | null} */ (document.activeElement);
      if (workers.length && empty.parentElement) empty.remove();
      reconcile(workers);
      if (!workers.length) {
        setText(empty, t("web.workers.empty_list"));
        if (!empty.parentElement) container.append(empty);
      }
      selection.sync(workers);
      paintPending();
      if (focused && focused !== document.activeElement && container.contains(focused) && !focused.disabled && !focused.hidden) {
        focused.focus({preventScroll: true});
      }
    },
  };
}
