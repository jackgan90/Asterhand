// An embedded host can expose navigator.clipboard while denying clipboard-write.
// Run the browser's copy command within the click, without moving the selection
// or focusing a temporary input. Never leave a handler on the user's next Ctrl+C.
/** @param {Document} doc @param {string} text */
function copyOnClick(doc, text) {
  if (typeof doc.execCommand !== "function") return false;
  let written = false;
  /** @param {ClipboardEvent} event */
  function write(event) {
    event.preventDefault();
    if (!event.clipboardData) return;
    try {
      event.clipboardData.setData("text/plain", text);
      written = event.clipboardData.types.includes("text/plain");
    } catch {
      // Some hosts supply a read-only transfer. Try the async API below.
    }
  }
  const options = {capture: true, once: true};
  doc.addEventListener("copy", write, options);
  try {
    return doc.execCommand("copy") && written;
  } catch {
    return false;
  } finally {
    doc.removeEventListener("copy", write, options);
  }
}

/** @param {Document} doc @param {Navigator} nav @param {string} text */
export function copyPanelText(doc, nav, text) {
  if (copyOnClick(doc, text)) return;
  const clipboard = nav.clipboard;
  if (!clipboard?.writeText) throw new Error("Clipboard unavailable");
  return clipboard.writeText(text);
}
