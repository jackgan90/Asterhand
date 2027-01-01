import {t} from "./sharedweb/i18n.mjs";
import {workersPanel} from "./workers-panel.mjs";

/**
 * The node decides how many summaries or complete approvals fit in each page.
 * Commit a page sequence atomically so a partial list cannot clear a selection.
 * @template T
 * @param {(cursor:string) => Promise<import("../types/management-ipc.d.ts").CursorPage<T>>} read
 * @param {() => boolean} active
 */
async function readPages(read, active) {
  const items = [];
  let cursor = "";
  while (active()) {
    const page = await read(cursor);
    if (!Array.isArray(page.items)) throw new Error(t("err.management.protocol"));
    items.push(...page.items);
    if (!page.has_more) return items;
    if (!page.next_cursor || page.next_cursor === cursor) throw new Error(t("err.management.protocol"));
    cursor = page.next_cursor;
  }
  return [];
}

/** @param {import("../types/management-services.d.ts").AdminTransport} admin */
export function readWorkerInteractions(admin, active = () => true) {
  return readPages(cursor => admin.request("workers.interactions_list", {cursor}), active);
}

/** @returns {import("../types/navigation.d.ts").ManagementView} */
export function workerView(shell) {
  /** @type {import("../types/workers.d.ts").WorkersPanelHandle | undefined} */
  let panel;
  let unregister;
  return {
    mount(services) {
      const context = shell.context(services);
      const {admin} = services;
      panel = workersPanel({
        api: context.api,
        post: context.post,
        session: context.session,
        listen: context.listen,
        notice: context.notice,
        confirm: context.actions.confirm,
        copy: context.actions.copy,
        desktop: {
          list: (include_closed, active) =>
            readPages(cursor => admin.request("workers.list", {include_closed, cursor}), active),
          interactions: active => readWorkerInteractions(admin, active),
          setCount: count => shell.badge("workers", {count, warning: count > 0}),
        },
      });
      unregister = services.onCloseCheck(panel.closeState);
    },
    activate: () => { void panel?.refreshIfOpen(); },
    // The lifecycle reveals an active view only while the window is visible.
    setVisible: value => panel?.setVisible(value),
    deactivate: () => panel?.deactivate(),
    changed(domain) {
      if (domain === "workers") void panel?.refreshIfOpen();
    },
    relocalize: () => panel?.relocalize(),
    dispose() {
      unregister?.();
      panel?.stop();
      panel = undefined;
    },
  };
}
