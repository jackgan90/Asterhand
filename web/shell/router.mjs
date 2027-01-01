/** @typedef {import("../../types/navigation.d.ts").NavigationTarget} NavigationTarget */
/** @typedef {import("../../types/navigation.d.ts").Route} Route */

const views = new Set(["nodes", "commands", "workers", "settings"]);

/** @param {NavigationTarget} target @returns {Route | null} */
function resolve(target) {
  const {view, command_id: id} = target;
  if (id) {
    // desktop_open(view="settings", command_id=...) retains its old meaning.
    if (view !== "commands" && view !== "settings" || !/^[A-Za-z0-9_-]{16,64}$/.test(id)) return null;
    return Object.freeze({view: "commands", command_id: id});
  }
  if (!view || !views.has(view) || view === "transfers") return null;
  return Object.freeze({view});
}

/**
 * Native activations and local navigation share one in-memory queue. An
 * activation with no target focuses the existing window without rerouting it.
 * @param {{
 *   activate: (route: Route) => void,
 *   canLeave: (next: Route) => boolean | Promise<boolean>,
 *   commands?: import("../../types/navigation.d.ts").CommandView,
 * }} options
 * @returns {import("../../types/navigation.d.ts").Navigation}
 */
export function createRouter({activate, canLeave, commands}) {
  /** @type {Route | undefined} */
  let route;
  let disposed = false, lastCommand;
  let tail = Promise.resolve();
  const selected = () => commands?.currentCommand ? commands.currentCommand() : lastCommand;

  /** @param {NavigationTarget} target */
  async function navigate(target) {
    if (disposed) return false;
    if (!target.view && !target.command_id) {
      if (route) return true;
      target = {view: "nodes"};
    }
    const next = resolve(target);
    if (!next) return false;
    const switching = route?.view !== next.view;
    if (route && switching && !await canLeave(next)) return false;
    if (disposed) return false;

    const id = next.command_id, current = selected();
    if (id && id !== current) {
      // This check also runs when the command editor is mounted behind a
      // settings view. Cancel before touching either the editor or the route.
      if (commands?.canSwitchCommand && !await commands.canSwitchCommand(id)) return false;
      if (disposed || selected() !== current) return false;
      activate(next);
      lastCommand = id;
    } else {
      // No id on reactivation: never refill a live form or clear its history.
      if (switching) activate({view: next.view});
      if (id) commands?.focusCommand?.();
    }
    route = next.view === "commands" && !id && current
      ? Object.freeze({view: "commands", command_id: current}) : next;
    return true;
  }

  return {
    current() {
      // New, delete and the first successful save can change the selected
      // object without navigating. The editor owns that identity.
      if (route?.view !== "commands" || !commands?.currentCommand) return route;
      const id = selected();
      return id ? Object.freeze({view: "commands", command_id: id}) : Object.freeze({view: "commands"});
    },
    navigate(target = {}) {
      const snapshot = {...target};
      const attempt = tail.then(() => navigate(snapshot));
      tail = attempt.then(() => {}, () => {});
      return attempt;
    },
    dispose() { disposed = true; },
  };
}
