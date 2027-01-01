/** @typedef {import("../../types/window-state.d.ts").CloseCheck} CloseCheck */
/** @typedef {import("../../types/window-state.d.ts").CloseState} CloseState */

/** @param {CloseState} state */
function category(state) {
  if (state.pending) return "pending";
  if (state.recording || state.sensitive) return "sensitive";
  return state.dirty ? "dirty" : "";
}

/**
 * @param {import("../../types/management-services.d.ts").ConfirmService} dialog
 * @param {{beforePrompt?: () => void, report?: (error: unknown) => void}} [options]
 */
export function createCloseGuard(dialog, {beforePrompt, report} = {}) {
  /** @type {Set<CloseCheck>} */
  const checks = new Set();
  /** @type {Promise<boolean> | undefined} */
  let decision;
  let disposed = false;

  function snapshot() {
    return [...checks].map(check => {
      const state = check();
      return {check, kind: category(state), revision: state.revision, save: state.save, onSaveFailed: state.onSaveFailed};
    }).filter(item => item.kind);
  }

  async function approve() {
    const before = snapshot();
    if (!before.length) return true;
    const save = before.every(item => item.kind === "dirty" && item.save);
    let messageKey = save ? "web.management.close_dirty" : "web.management.close_discard";
    if (before.some(item => item.kind === "sensitive")) messageKey = "web.management.close_sensitive";
    if (before.some(item => item.kind === "pending")) messageKey = "web.management.close_pending";
    beforePrompt?.();
    const choice = await dialog.choose({messageKey, save, confirmKey: "web.management.discard"});
    if (disposed || choice === "cancel") return false;
    // A live editor or a reply can change the draft while the dialog is open.
    // Consent only applies to the exact set of revisions that prompted it.
    const current = snapshot();
    if (current.length !== before.length || current.some((item, i) =>
      item.check !== before[i].check || item.revision !== before[i].revision || item.kind !== before[i].kind)) return false;
    if (choice === "confirm") return true;
    for (const item of current) {
      if (disposed || !checks.has(item.check) || !item.save) return false;
      const latest = item.check();
      if (latest.revision !== item.revision || category(latest) !== "dirty") return false;
      if (!await item.save()) {
        if (!disposed && checks.has(item.check) && item.onSaveFailed) {
          const reason = await item.onSaveFailed();
          if (!disposed) report?.(new Error(reason));
        }
        return false;
      }
    }
    return !disposed && !snapshot().length;
  }

  return {
    /** @param {CloseCheck} check */
    register(check) {
      if (!disposed) checks.add(check);
      return () => checks.delete(check);
    },
    request() {
      if (disposed) return Promise.resolve(false);
      decision ??= approve().finally(() => { decision = undefined; });
      return decision;
    },
    dispose() {
      disposed = true;
      checks.clear();
    },
  };
}
