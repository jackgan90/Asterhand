import {newUUID} from "./sharedassets/crypto-fallback.mjs";
import {$, node} from "./sharedweb/ui.mjs";
import {localizeError, t} from "./sharedweb/i18n.mjs";

const isSelectable = w => w?.state === "idle";
const displayName = w => w?.alias || w?.worker_id || "";

function formatOutcomeError(error) {
  if (!error) return t("web.workers.archive_unknown");
  if (error.messageKey || error.message_key || error.error_key) {
    return localizeError(error, "web.workers.archive_unknown");
  }
  switch (error.code) {
    case "worker_busy":
      return t("web.workers.archive_err_busy");
    case "reconciliation_required":
      return t("web.workers.archive_err_reconcile");
    case "not_found":
      return t("web.workers.archive_err_not_found");
    case "operation_expired":
      return t("web.workers.archive_err_expired");
    case "result_unknown":
      return t("web.workers.archive_err_result_unknown");
    case "cancelled":
      return t("web.workers.archive_err_cancelled");
    default:
      return localizeError(error, "web.workers.archive_unknown");
  }
}

// Selection and batch-archive receipts are independent of which worker's
// timeline is currently open in the detail pane.
export function workerSelection({post, confirm, locked, lock, archived, settled, active, onPendingChange = () => {}}) {
  const chosen = new Set();
  const pending = new Map();
  const pendingNames = new Map();
  const manage = /** @type {HTMLButtonElement | null} */ ($("#workers-manage"));
  const toolbar = $("#workers-selection");
  const all = /** @type {HTMLInputElement | null} */ ($("#workers-select-all"));
  const count = $("#workers-selection-count");
  const archive = /** @type {HTMLButtonElement | null} */ ($("#workers-archive-selected"));
  const output = $("#workers-archive-results");
  const list = $("#workers-list");

  let workers = [];
  let outcomes = [];
  let running = false;
  let confirming = false;
  let managing = false;
  let epoch = 0;
  let renderedMessagesSig = "";
  let selectionChanged = false;
  let retryBtn = null;

  function ensureRetryButton() {
    if (retryBtn) return retryBtn;
    retryBtn = node("button", t("web.workers.archive_retry_check"), "secondary workers-retry-check");
    retryBtn.type = "button";
    retryBtn.addEventListener("click", () => void retryPending());
    return retryBtn;
  }

  function paint() {
    const isLocked = Boolean(locked());
    const byId = new Map(workers.map(w => [w.worker_id, w]));
    const selectableWorkers = workers.filter(isSelectable);

    if (manage) {
      manage.dataset.i18n = managing ? "web.workers.manage_done" : "web.workers.manage";
      manage.textContent = t(manage.dataset.i18n);
      manage.setAttribute("aria-expanded", String(managing));
      manage.className = managing ? "" : "secondary";
      manage.disabled = isLocked;
    }
    if (toolbar) toolbar.hidden = !managing;
    if (output) output.hidden = !managing || (!outcomes.length && !pending.size && !selectionChanged);

    if (list && typeof list.querySelectorAll === "function") {
      for (const input of list.querySelectorAll("input")) {
        const id = input?.dataset?.workerSelection;
        if (!id) continue;
        const w = byId.get(id);
        const selectable = isSelectable(w);
        input.hidden = !managing;
        input.checked = selectable && chosen.has(id);
        input.disabled = !managing || isLocked || !selectable;
        if (w) {
          input.setAttribute?.("aria-label", t("web.workers.select_worker", {name: displayName(w)}));
        }
      }
    }

    if (all) {
      all.checked = selectableWorkers.length > 0 && chosen.size === selectableWorkers.length;
      all.indeterminate = chosen.size > 0 && !all.checked;
      all.disabled = !managing || isLocked || !selectableWorkers.length;
    }
    if (archive) archive.disabled = !managing || isLocked || !chosen.size;
    if (count) count.textContent = t("web.workers.selected_count", {count: chosen.size});

    if (output) {
      const messages = outcomes.map(outcome => {
        const message = outcome.state === "not_sent"
          ? t("web.workers.archive_not_sent")
          : outcome.error
            ? formatOutcomeError(outcome.error)
            : t("web.workers.archive_unknown");
        return `${outcome.name}: ${message}`;
      });
      if (selectionChanged) messages.unshift(t("web.workers.archive_changed"));
      const hasRetry = pending.size > 0;
      const signature = JSON.stringify({messages, hasRetry});
      if (signature !== renderedMessagesSig) {
        renderedMessagesSig = signature;
        const nodes = messages.map(message => node("p", message));
        if (hasRetry) nodes.push(ensureRetryButton());
        output.replaceChildren(...nodes);
      }
      if (retryBtn) {
        retryBtn.textContent = t("web.workers.archive_retry_check");
        retryBtn.disabled = !managing || isLocked || running || !pending.size;
      }
    }
  }

  function setManaging(value) {
    if (running || locked()) return;
    managing = Boolean(value);
    if (!managing) {
      epoch++;
      selectionChanged = false;
      chosen.clear();
    }
    // Keep unresolved receipts so a later explicit retry uses the same identity.
    paint();
  }

  function sync(values) {
    workers = Array.isArray(values) ? values : [];
    const selectableIds = new Set(workers.filter(isSelectable).map(w => w.worker_id));
    for (const id of [...chosen]) {
      if (!selectableIds.has(id)) chosen.delete(id);
    }
    for (const w of workers) {
      if (pending.has(w.worker_id)) pendingNames.set(w.worker_id, displayName(w));
    }
    paint();
  }

  function checkbox(worker) {
    const input = node("input");
    input.type = "checkbox";
    input.dataset.workerSelection = worker.worker_id;
    const selectable = isSelectable(worker);
    input.hidden = !managing;
    input.checked = selectable && chosen.has(worker.worker_id);
    input.disabled = !managing || Boolean(locked()) || !selectable;
    input.setAttribute("aria-label", t("web.workers.select_worker", {name: displayName(worker)}));
    input.addEventListener("change", () => {
      const cur = workers.find(item => item.worker_id === worker.worker_id) || worker;
      if (!managing || locked() || !isSelectable(cur)) return;
      if (input.checked) chosen.add(worker.worker_id);
      else chosen.delete(worker.worker_id);
      paint();
    });
    return input;
  }

  function selectAll() {
    if (!managing || locked()) return;
    chosen.clear();
    if (all?.checked) {
      for (const w of workers) {
        if (isSelectable(w)) chosen.add(w.worker_id);
      }
    }
    paint();
  }

  async function dispatchItems(items, names, baseOutcomes = []) {
    const version = epoch;
    const valid = () => version === epoch && active();
    outcomes = [...baseOutcomes];
    running = true;
    lock(true);
    paint();
    try {
      for (let offset = 0; offset < items.length && valid(); offset += 32) {
        const chunk = items.slice(offset, offset + 32);
        onPendingChange();
        for (const item of chunk) {
          pending.set(item.worker_id, item);
          pendingNames.set(item.worker_id, names.get(item.worker_id) || item.worker_id);
        }
        let response;
        try {
          response = await post("/api/workers/close-batch", {items: chunk});
          if (!Array.isArray(response?.results) || response.results.length !== chunk.length) {
            throw new Error("invalid_batch_response");
          }
        } catch {
          if (valid()) {
            for (const item of chunk) {
              outcomes.push({
                worker_id: item.worker_id,
                name: names.get(item.worker_id) || item.worker_id,
                state: "unknown",
              });
            }
            for (const item of items.slice(offset + chunk.length)) {
              outcomes.push({
                worker_id: item.worker_id,
                name: names.get(item.worker_id) || item.worker_id,
                state: pending.has(item.worker_id) ? "unknown" : "not_sent",
              });
            }
          }
          // Unsent new chunks stay selected; already-sent items keep original operation_ids in pending.
          break;
        }
        if (!valid()) return;
        onPendingChange();
        const closed = [];
        for (let index = 0; index < chunk.length; index++) {
          const item = chunk[index];
          const result = response.results[index];
          const success = result?.receipt?.state === "completed" && !result.error;
          const rejected = result?.receipt?.state === "rejected" || (result?.error && !result.receipt);
          if (success || rejected) {
            pending.delete(item.worker_id);
            pendingNames.delete(item.worker_id);
          }
          if (!success) {
            outcomes.push({
              worker_id: item.worker_id,
              name: names.get(item.worker_id) || item.worker_id,
              state: rejected ? "rejected" : "unknown",
              error: result?.error,
            });
          } else {
            chosen.delete(item.worker_id);
            closed.push(item.worker_id);
          }
        }
        if (closed.length) archived(closed);
        paint();
      }
      if (valid()) await settled();
    } finally {
      if (valid()) {
        running = false;
        lock(false);
        paint();
      }
    }
  }

  // Only changes to the confirmed targets invalidate the prompt. A poll may
  // reorder the list or update unrelated workers while the dialog is open.
  function selectedRevisions(items) {
    return JSON.stringify(items.map(w => [w.worker_id, w.revision, w.updated_at, w.session_epoch, w.last_turn_seq, w.alias])
      .sort(([a], [b]) => a.localeCompare(b)));
  }

  async function submit() {
    if (!managing || running || confirming || locked() || !chosen.size) return;
    const targets = workers.filter(w => isSelectable(w) && chosen.has(w.worker_id));
    if (!targets.length) {
      chosen.clear();
      paint();
      return;
    }
    const version = epoch;
    const snapshot = selectedRevisions(targets);
    confirming = true;
    onPendingChange();
    try {
      if (!await confirm(t("web.workers.archive_selected_confirm", {count: targets.length}))) return;
    } finally {
      confirming = false;
      onPendingChange();
    }
    if (version !== epoch || !managing || !active() || running || locked()) return;
    const current = workers.filter(w => isSelectable(w) && chosen.has(w.worker_id));
    selectionChanged = snapshot !== selectedRevisions(current);
    if (selectionChanged) {
      paint();
      return;
    }

    const items = targets.map(w => pending.get(w.worker_id) || {
      worker_id: w.worker_id,
      operation_id: `${Date.now()}_${newUUID().replaceAll("-", "")}`,
    });
    const targetIds = new Set(items.map(item => item.worker_id));
    const preserved = outcomes.filter(o => pending.has(o.worker_id) && !targetIds.has(o.worker_id));
    const preservedIds = new Set(preserved.map(o => o.worker_id));
    for (const id of pending.keys()) {
      if (!targetIds.has(id) && !preservedIds.has(id)) {
        preserved.push({worker_id: id, name: pendingNames.get(id) || id, state: "unknown"});
      }
    }
    const names = new Map(workers.map(w => [w.worker_id, displayName(w)]));
    await dispatchItems(items, names, preserved);
  }

  async function retryPending() {
    if (!managing || running || confirming || locked() || !pending.size) return;
    const items = [...pending.values()];
    const names = new Map();
    for (const item of items) {
      const live = workers.find(w => w.worker_id === item.worker_id);
      names.set(item.worker_id, live ? displayName(live) : (pendingNames.get(item.worker_id) || item.worker_id));
    }
    const preserved = outcomes.filter(o => !pending.has(o.worker_id));
    await dispatchItems(items, names, preserved);
  }

  return {
    sync,
    checkbox,
    paint,
    selectAll,
    submit,
    retryPending,
    isManaging: () => managing,
    isRunning: () => running,
    hasPending: () => confirming || running || pending.size > 0,
    toggle: () => setManaging(!managing),
    leave: () => setManaging(false),
    stop() {
      epoch++;
      running = false;
      selectionChanged = false;
      managing = false;
      chosen.clear();
      pending.clear();
      pendingNames.clear();
      outcomes = [];
      renderedMessagesSig = "";
    },
  };
}
