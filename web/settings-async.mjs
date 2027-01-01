// Shared async request-generation, revision-conflict, serial-queue, and
// guarded load/save primitives for settings controllers.

/**
 * @typedef {import("../types/settings.d.ts").SessionProvider} SessionProvider
 * @typedef {import("../types/settings.d.ts").RequestGuard} RequestGuard
 * @typedef {import("../types/settings.d.ts").SerialQueue} SerialQueue
 * @typedef {import("../types/settings.d.ts").SettingsTracker} SettingsTracker
 * @typedef {import("../types/settings.d.ts").GuardedLoadOptions} GuardedLoadOptions
 * @typedef {import("../types/settings.d.ts").GuardedSaveOptions} GuardedSaveOptions
 */

// Desktop settings stay mounted while the user visits another workspace.
// Browser controllers instead follow the lifetime of the settings dialog.
export function settingsAttached(surface) {
  return surface?.tagName === "SECTION" || Boolean(surface?.open);
}

/**
 * @param {SessionProvider} [session]
 * @returns {RequestGuard}
 */
export function createRequestGuard(session = () => ({active: true})) {
  let generation = 0;
  return {
    next() {
      return ++generation;
    },
    current() {
      return generation;
    },
    invalidate() {
      return ++generation;
    },
    session() {
      return session();
    },
    /**
     * @param {import("../types/settings.d.ts").SessionScope | number | null | undefined} scope
     * @param {number} [gen]
     * @returns {boolean}
     */
    isAlive(scope, gen) {
      if (arguments.length === 1) {
        return Boolean(session()?.active && scope === generation);
      }
      return Boolean(/** @type {import("../types/settings.d.ts").SessionScope | null | undefined} */ (scope)?.active && gen === generation);
    },
  };
}

/**
 * @param {any} error
 * @param {string | string[]} [extraMessageKeys]
 * @returns {boolean}
 */
export function isRevisionConflict(error, extraMessageKeys = []) {
  if (!error || typeof error !== "object") return false;
  const code = error.code || error.details?.code || "";
  if (code === "revision_conflict") return true;
  const keys = Array.isArray(extraMessageKeys)
    ? extraMessageKeys
    : (extraMessageKeys ? [extraMessageKeys] : []);
  const key = error.messageKey || error.details?.message_key || "";
  if (key && keys.length > 0 && keys.includes(key)) {
    return true;
  }
  if (code === "conflict" && !key) return true;
  if (error.status === 409 && !key && (!code || code === "conflict")) {
    return /^conflict:/i.test(error.rawMessage || error.message || "");
  }
  return false;
}

/**
 * @returns {SerialQueue}
 */
export function createSerialQueue() {
  /** @type {Promise<any>} */
  let chain = Promise.resolve();
  /**
   * @template T
   * @param {() => Promise<T> | T} fn
   * @returns {Promise<T>}
   */
  return function enqueue(fn) {
    const next = chain.then(fn, fn);
    chain = next.catch(() => {});
    return next;
  };
}

/**
 * @param {SessionProvider} [session]
 * @returns {SettingsTracker}
 */
export function createSettingsTracker(session = () => ({active: true})) {
  const guard = createRequestGuard(session);
  let pending = false;

  function reset() {
    guard.invalidate();
    pending = false;
  }

  /**
   * @template T
   * @param {import("../types/settings.d.ts").GuardedLoadOptions<T>} opts
   * @returns {Promise<import("../types/settings.d.ts").GuardedLoadResult<T>>}
   */
  async function runGuardedLoad({before, load, onSuccess, onError, onSettled}) {
    const scope = session();
    const gen = guard.next();
    pending = true;
    before?.({scope, gen});
    try {
      const value = await load({scope, gen});
      if (!guard.isAlive(scope, gen)) return {stale: true, gen};
      await onSuccess?.(value, {scope, gen});
      return {stale: false, ok: true, value, gen};
    } catch (error) {
      if (!guard.isAlive(scope, gen)) return {stale: true, gen};
      await onError?.(error, {scope, gen});
      return {stale: false, ok: false, error, gen};
    } finally {
      if (guard.isAlive(scope, gen)) {
        pending = false;
        onSettled?.({scope, gen});
      }
    }
  }

  /**
   * @template T
   * @param {import("../types/settings.d.ts").GuardedSaveOptions<T>} opts
   * @returns {Promise<import("../types/settings.d.ts").GuardedSaveResult<T>>}
   */
  async function runGuardedSave({canRun, before, save, onSuccess, onError, onSettled}) {
    const scope = session();
    const gen = guard.current();
    if (!guard.isAlive(scope, gen) || pending || (canRun && !canRun({scope, gen}))) {
      return {skipped: true, gen};
    }
    pending = true;
    before?.({scope, gen});
    try {
      const value = await save({scope, gen});
      if (!guard.isAlive(scope, gen)) return {stale: true, gen};
      await onSuccess?.(value, {scope, gen});
      return {stale: false, ok: true, value, gen};
    } catch (error) {
      if (!guard.isAlive(scope, gen)) return {stale: true, gen};
      await onError?.(error, {scope, gen});
      return {stale: false, ok: false, error, gen};
    } finally {
      if (guard.isAlive(scope, gen)) {
        pending = false;
        onSettled?.({scope, gen});
      }
    }
  }

  return {
    guard,
    isPending: () => pending,
    setPending(value) {
      pending = Boolean(value);
    },
    reset,
    runGuardedLoad,
    runGuardedSave,
  };
}
