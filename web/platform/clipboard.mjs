import {t} from "../sharedweb/i18n.mjs";

// No clipboard read or permission request. Call directly from a user gesture.
export async function copyText(text, clipboard = globalThis.navigator?.clipboard) {
  try {
    if (clipboard?.writeText) return await clipboard.writeText(text);
  } catch { /* Report the same localized action for denied and missing support. */ }
  throw new Error(t("web.management.clipboard_failed"));
}
