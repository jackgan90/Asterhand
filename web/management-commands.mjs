import {$} from './sharedweb/ui.mjs';
import {localCommands} from './local-commands.mjs';

// The form stays mounted when the route or visibility changes. The floating
// metadata panel lives outside the graph so toggling it never resizes a node.
function commandLayout(listen) {
  const panel = /** @type {HTMLElement} */ ($('#local-commands'));
  const drawer = /** @type {HTMLElement} */ ($('#commands-metadata'));
  const toggle = /** @type {HTMLButtonElement} */ ($('#commands-properties'));
  function properties(open) {
    drawer.hidden = !open;
    toggle.setAttribute('aria-expanded', String(open));
  }
  listen(toggle, 'click', () => properties(drawer.hidden));
  listen(document, 'pointerdown', event => {
    if (!drawer.hidden && panel.contains(event.target) && !drawer.contains(event.target) && !toggle.contains(event.target)) {
      properties(false);
    }
  });
  listen(panel, 'keydown', event => {
    if (event.key !== 'Escape' || event.isComposing || event.keyCode === 229 || drawer.hidden) return;
    event.preventDefault(); event.stopPropagation();
    properties(false);
    toggle.focus();
  });
  // Native form validation fires before submit and the event does not bubble.
  const revealInvalid = () => properties(true);
  drawer.addEventListener('invalid', revealInvalid, true);
  return {
    properties,
    viewLock(busy) { toggle.disabled = busy; },
    focusMode(value) {
      panel.dataset.focusMode = String(value);
      if (value) properties(false);
    },
    dispose() { drawer.removeEventListener('invalid', revealInvalid, true); },
  };
}

/** @returns {import("../types/navigation.d.ts").CommandView} */
export function commandView(shell) {
  let controller, layout, unregister;
  return {
    mount(services) {
      const context = shell.context(services);
      layout = commandLayout(context.listen);
      controller = localCommands({...context, admin: services.admin, editors: services.editors, desktop: {
        ...layout, primaryMod: services.isPrimaryMod,
        navigate: command_id => services.navigate({view: 'commands', command_id}),
        badge: dirty => shell.badge('commands', {dirty}),
        count: count => shell.badge('commands', {count}),
      }});
      unregister = services.onCloseCheck(() => controller.closeState());
    },
    activate(route) { void controller.open(route.command_id); },
    setVisible(visible) { controller.setVisible(visible); },
    changed(domain) { if (domain === 'commands') controller.changed(); },
    currentCommand: () => controller?.currentCommand(),
    canSwitchCommand: id => controller?.canSwitchCommand(id) ?? true,
    focusCommand: () => controller?.focusCommand(),
    relocalize() { controller.relocalize(); },
    dispose() {
      unregister();
      layout.dispose();
      controller.dispose();
    },
  };
}
