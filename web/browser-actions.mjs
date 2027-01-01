import {createConfirmDialog} from "./platform/confirm-dialog.mjs";
import {copyText} from "./platform/clipboard.mjs";

export function browserActions() {
  const dialog = createConfirmDialog();
  return {confirm: dialog.confirm, copy: copyText, dispose: dialog.dispose};
}
