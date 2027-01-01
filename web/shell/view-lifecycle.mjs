/** @typedef {import("../../types/navigation.d.ts").Route} Route */
/** @typedef {import("../../types/navigation.d.ts").ManagementView} ManagementView */
/** @typedef {import("../../types/management-ipc.d.ts").ManagementDomain} Domain */

/**
 * A view mounts once and remains attached across tab switches. Visibility
 * controls polling separately from activation, preserving drafts on minimize.
 * @param {import("../../types/navigation.d.ts").Views} views
 * @param {import("../../types/management-services.d.ts").ManagementServices} services
 */
export function createViewLifecycle(views, services) {
  /** @type {Map<ManagementView, Set<Domain>>} */
  const mounted = new Map();
  /** @type {ManagementView | undefined} */
  let active;
  let visible = true, disposed = false;

  function reveal() {
    if (!active || !visible) return;
    active.setVisible?.(true);
    const pending = mounted.get(active);
    if (pending) {
      for (const domain of pending) active.changed?.(domain);
      pending.clear();
    }
  }

  function deactivate() {
    if (visible) active?.setVisible?.(false);
    active?.deactivate?.();
    active = undefined;
  }

  /** @param {Route} route */
  function activate(route) {
    if (disposed) return;
    const view = views[route.view];
    if (!view) return;
    if (!mounted.has(view)) {
      view.mount?.(services);
      mounted.set(view, new Set());
    }
    const switching = active !== view;
    if (switching) deactivate();
    active = view;
    active.activate?.(route);
    if (switching) {
      if (visible) reveal();
      else active.setVisible?.(false);
    }
  }

  return {
    activate,
    /** @param {Route} next */
    canLeave(next) { return !disposed && (active?.canLeave?.(next) ?? true); },
    setVisible(next) {
      if (disposed || visible === next) return;
      visible = next;
      if (visible) reveal();
      else active?.setVisible?.(false);
    },
    /** @param {Domain} domain */
    changed(domain) {
      for (const [view, pending] of mounted) {
        if (view === active && visible) view.changed?.(domain);
        else pending.add(domain);
      }
    },
    relocalize() {
      for (const view of mounted.keys()) view.relocalize?.();
    },
    dispose() {
      if (disposed) return;
      disposed = true;
      deactivate();
      for (const view of mounted.keys()) view.dispose?.();
      mounted.clear();
    },
  };
}
