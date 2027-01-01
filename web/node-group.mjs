import {localizeError, t} from "./sharedweb/i18n.mjs";
import {$, dialog, node} from "./sharedweb/ui.mjs";

const btn = s => /** @type {HTMLButtonElement} */ ($(s));
const el = s => /** @type {HTMLElement} */ ($(s));
const inp = s => /** @type {HTMLInputElement} */ ($(s));

function groupWizard({shown, modal, post, submit, listen, guarded}) {
  /** @type {any[]} */
  let candidates = [];
  let epoch = 0, loading = false, error;
  function candidate(item) {
    const row = node("div", null, "group-candidate");
    const label = node("div"), detail = node("small"), join = node("button", null, "secondary");
    label.append(node("strong", item.name), detail);
    row.append(label, join);
    join.addEventListener("click", () => {
      if (!join.disabled && candidates.some(entry => entry.row === row)) {
        void guarded(() => submit("/api/group/join", {group_id:item.group_id}));
      }
    });
    return {row, paint(disabled) {
      detail.textContent = t("web.group.summary", {name:item.node_name, count:item.online, id:item.group_id.slice(-6)});
      join.textContent = t("web.group.join");
      join.disabled = disabled || loading;
    }};
  }

  async function discover() {
    if (btn("#group-refresh").disabled || loading) return;
    const run = ++epoch;
    error = null;
    loading = true;
    candidates = [];
    el("#group-candidates").replaceChildren();
    paint();
    try {
      const rows = await post("/api/group/discover", {});
      if (run !== epoch || !shown()) return;
      candidates = rows.map(candidate);
      el("#group-candidates").replaceChildren(...candidates.map(entry => entry.row));
    } catch (e) {
      if (run === epoch) error = e;
    } finally {
      if (run === epoch) {
        loading = false;
        paint();
      }
    }
  }


  let disabled = true;
  function paint(blocked = disabled) {
    disabled = blocked;
    btn("#group-create").disabled = disabled;
    btn("#group-refresh").disabled = disabled || loading;
    el("#group-hint").textContent = error ? localizeError(error) : loading ? t("web.group.searching") :
      candidates.length ? "" : t("web.group.empty");
    for (const entry of candidates) entry.paint(disabled);
  }

  function reset() {
    epoch++;
    loading = false;
    error = null;
    candidates = [];
    el("#group-candidates").replaceChildren();
  }
  listen(modal, "close", reset);
  return {discover, paint, reset, showError(e) { error = e; paint(); }};
}

function pending(item, decide) {
  const row = node("div", null, "group-request");
  const label = node("span"), approve = node("button"), reject = node("button", null, "secondary");
  row.append(label, approve, reject);
  for (const button of [approve, reject]) {
    button.addEventListener("click", () => {
      if (!button.disabled) decide(item.request_id, button === reject);
    });
  }
  return {id:item.request_id, row, paint(disabled) {
    label.textContent = t("web.group.request", {name:item.name, endpoint:item.endpoint, id:item.node_id.slice(-6)});
    approve.textContent = t("web.group.approve");
    reject.textContent = t("web.group.reject");
    approve.disabled = reject.disabled = disabled;
  }};
}

function paintCard(view, online, busy, inline) {
  const grouped = view.state === "grouped", waiting = view.state === "joining";
  if (!inline) {
    btn("#group-open").hidden = grouped;
    btn("#group-open").disabled = Boolean(busy) || !online;
    btn("#group-open").textContent = t(waiting ? "web.group.progress" : "web.group.open");
  }
  el("#group-edit").hidden = !grouped;
  btn("#group-cancel").hidden = !waiting;
  btn("#group-cancel").disabled = Boolean(busy) && busy !== "/api/group/join";
  btn("#group-leave").disabled = btn("#group-rename").disabled = Boolean(busy);
  el("#group-find").hidden = waiting;
  el("#group-wait").hidden = !waiting;
  btn("#group-withdraw").disabled = btn("#group-cancel").disabled;
  const text = grouped ? view.name + " · " + view.group_id.slice(-6) :
    waiting ? t("web.group.waiting", {name:view.name}) :
    t(view.rejected ? "web.group.rejected" : "web.group.none");
  el("#group-status").textContent = el("#group-wait-text").textContent = text;
}

export function nodeGroup({post, session, listen, guarded, actions, refresh, inline = false}) {
  const modal = /** @type {HTMLDialogElement} */ ($(inline ? "#group-inline" : "#group-dialog"));
  const name = inp("#group-name");
  /** @type {any} */
  let view = {};
  let online = false;
  /** @type {string | boolean} */
  let busy = false;
  /** @type {any[]} */
  let requests = [];
  let dirty = false, operation = 0;
  const shown = () => inline ? !modal.hidden : modal.open;
  const wizard = groupWizard({shown, modal, post, submit, listen, guarded});
  const decide = (request_id, reject) => guarded(() => submit("/api/group/join/decision", {request_id, reject}));

  function bind(selector, run) {
    listen($(selector), "click", () => guarded(run));
  }

  async function submit(path, payload = {}) {
    const scope = session();
    const cancelling = path === "/api/group/join/cancel" && busy === "/api/group/join";
    if (!scope?.active || (busy && !cancelling)) return;
    const run = ++operation;
    busy = path;
    wizard.showError(null);
    paint();
    try {
      await post(path, payload);
      if (!scope.active || run !== operation) return;
      if (path === "/api/group/rename") dirty = false;
      if (path === "/api/group/create") inp("#group-new-name").value = "";
    } catch (e) {
      if (!scope.active || run !== operation) return;
      if (shown()) wizard.showError(e);
      else throw e;
    } finally {
      if (scope.active && run === operation) {
        busy = false;
        await refresh();
        paint();
      }
    }
  }

  function paint() {
    paintCard(view, online, busy, inline);
    if (inline) modal.hidden = view.state === "grouped";
    wizard.paint(Boolean(busy) || !online || view.state !== "ungrouped");
    for (const entry of requests) entry.paint(Boolean(busy) || !online);
  }

  function update(next, listening) {
    if (!next?.state) return;
    if (next.group_id !== view.group_id) dirty = false;
    const rejected = next.rejected && (!view.rejected || busy === "/api/group/join");
    const discover = inline && next.state === "ungrouped" && listening && (!online || view.state !== next.state);
    view = next;
    online = listening;
    if (inline && (view.state !== "ungrouped" || !online)) wizard.reset();
    if (busy === "/api/group/join" && (view.state === "grouped" || rejected)) {
      busy = false;
      operation++;
    }
    if (!inline && modal.open && (view.state === "grouped" || rejected)) modal.close();
    if (view.state === "grouped") {
      if (!dirty && document.activeElement !== name) name.value = view.name;
    }
    const items = view.pending_requests || [];
    if (items.length !== requests.length || items.some((item, i) => requests[i]?.id !== item.request_id)) {
      requests = items.map(item => pending(item, decide));
      el("#group-requests").replaceChildren(...requests.map(entry => entry.row));
    }
    el("#group-requests").hidden = !requests.length;
    paint();
    if (discover) void guarded(wizard.discover);
  }

  if (!inline) bind("#group-open", () => {
    dialog("#group-dialog");
    if (view.state === "ungrouped") return wizard.discover();
  });
  listen(name, "input", () => { dirty = true; });
  bind("#group-refresh", wizard.discover);
  bind("#group-create", () => submit("/api/group/create", {name:inp("#group-new-name").value.trim()}));
  bind("#group-rename", () => submit("/api/group/rename", {name:name.value.trim(), group_id:view.group_id}));
  bind("#group-leave", async () => {
    const {group_id, name} = view, scope = session();
    if (await actions.confirm(t("web.group.leave_confirm", {name})) &&
        scope?.active && group_id === view.group_id && name === view.name && view.state === "grouped") {
      return submit("/api/group/leave", {group_id});
    }
  });
  for (const id of ["#group-cancel", "#group-withdraw"]) {
    bind(id, () => submit("/api/group/join/cancel"));
  }
  return {
    update, id:() => view.group_id, requests:() => requests.length,
    resume:paint, relocalize:paint,
    stop() {
      wizard.reset();
      if (modal.open) modal.close();
      busy = dirty = online = false;
      requests = [];
      view = {};
      el("#group-requests").hidden = true;
      el("#group-requests").replaceChildren();
    },
  };
}
