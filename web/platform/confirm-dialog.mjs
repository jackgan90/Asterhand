import {onLocaleChange, t} from "../sharedweb/i18n.mjs";

/** @typedef {import("../../types/management-services.d.ts").ConfirmOptions} ConfirmOptions */
/** @typedef {import("../../types/management-services.d.ts").ConfirmResult} ConfirmResult */

/**
 * Reuse one modal, serializing prompts so keyboard cancellation can never
 * approve a queued action. The browser manages focus and background inertness.
 * @param {Document} [doc]
 * @returns {import("../../types/management-services.d.ts").ConfirmService}
 */
export function createConfirmDialog(doc = document) {
  const dialog = doc.createElement("dialog");
  dialog.className = "management-confirm";
  dialog.setAttribute("role", "alertdialog");
  const message = doc.createElement("p");
  const actions = doc.createElement("div");
  dialog.append(message, actions);
  doc.body.append(dialog);
  /** @type {{options: ConfirmOptions, resolve: (result: ConfirmResult) => void}[]} */
  const queue = [];
  let disposed = false;
  /** @type {ConfirmResult} */
  let result = "cancel";

  /** @param {ConfirmResult} choice */
  function button(choice) {
    const element = doc.createElement("button");
    element.type = "button";
    element.dataset.choice = choice;
    element.addEventListener("click", () => {
      if (!dialog.open) return;
      result = choice;
      dialog.close();
    });
    actions.append(element);
    return element;
  }
  const cancel = button("cancel"), confirm = button("confirm"), save = button("save");
  cancel.autofocus = true;

  function relocalize() {
    const options = queue[0]?.options;
    if (!options) return;
    message.textContent = options.message ?? t(options.messageKey, options.args);
    dialog.setAttribute("aria-label", message.textContent);
    cancel.textContent = t("web.management.cancel");
    confirm.textContent = t(options.confirmKey || "web.management.confirm");
    save.textContent = t("web.management.save");
  }
  const unsubscribe = onLocaleChange(relocalize);

  function present() {
    if (disposed || !queue.length) return;
    result = "cancel";
    save.hidden = !queue[0].options.save;
    relocalize();
    dialog.showModal();
  }
  dialog.addEventListener("close", () => {
    queue.shift()?.resolve(result);
    present();
  });

  /** @param {ConfirmOptions} options @returns {Promise<ConfirmResult>} */
  function choose(options) {
    if (disposed) return Promise.resolve("cancel");
    return new Promise(resolve => {
      queue.push({options, resolve});
      if (queue.length === 1) present();
    });
  }

  return {
    choose,
    async confirm(options, stillCurrent = () => true) {
      const content = typeof options === "string" ? {message: options, messageKey: ""} : options;
      return await choose({...content, save: false}) === "confirm" && stillCurrent();
    },
    dispose() {
      disposed = true;
      unsubscribe();
      for (const entry of queue.splice(0)) entry.resolve("cancel");
      if (dialog.open) dialog.close();
      dialog.remove();
    },
  };
}
