import {validDraft, normalizeNewlines, insertedText, inputKeyAction} from "./input-model.mjs";
import {webview2Bridge} from "./webview2-bridge.mjs";
import {chatPanel} from "./chat-ui.mjs";
import {ComposerLayout} from "./composer-layout.mjs";
import {commandPanel} from "./command-ui.mjs";
import {quotedCommand} from "./command-model.mjs";
import {connectLiveInput} from './live-input.mjs';
import {applyI18n, localizeMessage, onLocaleChange, setLocale, t} from "./i18n.mjs";
/**
 * @param {import('../../../types/ipc.d.ts').WebView2Bridge} bridge
 * @returns {import('../../../types/chat.d.ts').ChatEditorAdapter}
 */
export function inputEditor(bridge) {
  const cleanup = [];
  const listen = (target, event, callback, capture = false) => {
    target.addEventListener(event, callback, {capture});
    cleanup.push(() => target.removeEventListener(event, callback, {capture}));
  };
  const input = /** @type {HTMLTextAreaElement} */ (document.querySelector("#input"));
  const status = /** @type {HTMLElement} */ (document.querySelector("#status"));
  input.disabled = true;
  let generation = "", revision = 0, composing = false, previous = "", pendingSnapshot = "";
  let staged = null, statusState = null, disposed = false;
  let submit = () => {};
  let compositionEndedAt = -Infinity;
  const send = (kind, extra = {}) => bridge.send({version:1,kind,generation,...extra});
  const layout = new ComposerLayout(input, (height, id, expanded) => {
    if (generation) send('resize', {height, id, expanded});
  });
  let commands, navigate, typed;
  function setStatusKey(key) {
    statusState = key ? {kind:"key", key} : null;
    status.textContent = key ? t(key) : "";
    // The footer appears only with a warning, which changes the window height.
    if (generation) layout.schedule();
  }
  function setStatusHostError(message) {
    statusState = {
      kind:"host",
      key:message.message_key || "",
      args:message.message_args,
      raw:message.message || "",
    };
    status.textContent = localizeMessage(statusState.key, statusState.args, statusState.raw);
    if (generation) layout.schedule();
  }
  function relocalizeStatus() {
    if (!statusState) return;
    if (statusState.kind === "key") status.textContent = t(statusState.key);
    else status.textContent = localizeMessage(statusState.key, statusState.args, statusState.raw);
  }
  function commit(edited = false) {
    if (!generation) return;
    const text = normalizeNewlines(input.value);
    if (!validDraft(text)) {
      input.value = staged ? "" : previous;
      layout.schedule();
      setStatusKey("quickinput.input_over_limit_kept");
      if (pendingSnapshot) { send("snapshot",{id:pendingSnapshot,text:previous,revision}); pendingSnapshot = ""; }
      return;
    }
    // Hiding a submitted draft is presentation only until the host confirms receipt.
    // A real edit, including retyping identical text, starts a distinct revision.
    const priorText = staged ? '' : previous;
    const changedAfterSend = Boolean(staged && (edited || text));
    if (changedAfterSend) staged = null;
    if (!staged && (changedAfterSend || text !== previous)) {
      previous = text; revision++; send("draft_updated",{text,revision});
    }
    setStatusKey("");
    layout.schedule(edited);
    if (pendingSnapshot) { send("snapshot",{id:pendingSnapshot,text:previous,revision}); pendingSnapshot = ""; }
    if (edited) typed?.(input.value, priorText);
    commands?.changed();
  }
  listen(input, "compositionstart", () => {composing = true;});
  listen(input, "compositionend", () => {composing = false; compositionEndedAt = performance.now(); commit(true);});
  listen(input, "input", () => { if (!composing) commit(true); else layout.schedule(true); });
  listen(input, "beforeinput", event => {
    if (composing || event.isComposing || !event.inputType.startsWith("insert") || event.data === null) return;
    if (!validDraft(insertedText(input.value,input.selectionStart,input.selectionEnd,event.data))) {
      event.preventDefault(); setStatusKey("quickinput.input_over_limit");
    }
  });
  listen(input, "paste", event => {
    const text = event.clipboardData.getData("text/plain");
    if (!validDraft(insertedText(input.value,input.selectionStart,input.selectionEnd,text))) {
      event.preventDefault(); setStatusKey("quickinput.paste_over_limit");
    }
  });
  listen(input, "keydown", event => {
    const action = inputKeyAction(event, composing, compositionEndedAt, performance.now());
    if (action !== 'consume' && !composing && !event.isComposing && event.keyCode !== 229 && navigate?.(event)) {event.preventDefault(); return;}
    if (!composing && !event.isComposing && event.keyCode !== 229 && commands.key(event)) { event.preventDefault(); return; }
    if (!action) return;
    event.preventDefault();
    if (action === 'consume') return;
    commit();
    if (action === 'send') { if (!commands.submit()) submit(); }
    else send("hide");
  });
  // Hiding the host can send keyup to another window. Only suppress repeats
  // of an Escape that the current overlay handled.
  let escapeHeldByOverlay = false;
  const hideOnEscape = event => {
    if (inputKeyAction(event, composing, compositionEndedAt, performance.now()) !== 'hide') return;
    if (/** @type {HTMLDialogElement | null} */ (document.getElementById('image-viewer'))?.open ||
        /** @type {HTMLDialogElement | null} */ (document.getElementById('capture-picker'))?.open ||
        document.getElementById('capture-menu')?.hidden === false) {
      escapeHeldByOverlay = true;
      return;
    }
    event.preventDefault();
    event.stopImmediatePropagation();
    if (escapeHeldByOverlay && event.repeat) return;
    escapeHeldByOverlay = false;
    send("hide");
  };
  listen(window, 'keydown', hideOnEscape, true);
  listen(window, 'keyup', event => {
    if (event.key === 'Escape') escapeHeldByOverlay = false;
  }, true);
  listen(window, 'blur', () => { escapeHeldByOverlay = false; });
  listen(document, "dragover", event => event.preventDefault());
  listen(document, "drop", event => event.preventDefault());
  function setVisible(value) {
    escapeHeldByOverlay = false;
    // Restore command content before measuring; stop layout before hiding it.
    if (!value) layout.setVisible(false);
    commands.setVisible(value);
    if (value) layout.setVisible(true);
  }
  const unsubscribeLocale = onLocaleChange(() => {
    applyI18n(document);
    relocalizeStatus();
    commands?.relocalize();
    if (generation) layout.schedule();
  });
  const unsubscribe = bridge.subscribe(message => {
    switch (message.kind) {
      case "init":
        generation = message.generation; revision = message.revision; staged = null;
        input.value = previous = message.text; document.documentElement.dataset.theme = message.theme;
        // Rounded corners come from the native window; the page draws none.
        document.documentElement.dataset.corners = message.native_corners ? "native" : "square";
        if (message.locale) setLocale(message.locale);
        applyI18n(document);
        input.disabled = false;
        layout.flush();
        send("initialized");
        break;
      case "theme": document.documentElement.dataset.theme = message.theme; layout.schedule(); break;
      case "locale": if (message.locale) setLocale(message.locale); break;
      case "layout_applied":
        if (message.generation === generation) layout.applied(message.id, message.height, message.compact);
        break;
      case "visibility": setVisible(message.visible); break;
      case "focus": setVisible(true); input.focus(); break;
      case "snapshot": pendingSnapshot = message.id; if (!composing) commit(); break;
      case "error": setStatusHostError(message); break;
    }
  });
  commands = commandPanel(bridge, {input, post:send, homeError:error => setStatusKey(error.messageKey || "err.management.unavailable"), changed:() => layout.schedule(), sendText:() => {
    const text = quotedCommand(input.value);
    if (composing || !validDraft(text)) { setStatusKey("quickinput.ime_or_quote_limit"); return; }
    input.value = text; commit(true); commands.changed(); submit();
  }});
  function dispose() {
    if (disposed) return;
    disposed = true;
    unsubscribeLocale(); unsubscribe(); commands.dispose(); layout.dispose();
    for (const remove of cleanup) remove();
    cleanup.length = 0;
  }
  listen(window, "pagehide", dispose);
  send("ready");
  return {
    dispose,
    post: send,
    liveState() {return generation && !composing && !staged ? {text:input.value,revision} : null;},
    replaceLive(text) {
      if(!generation||composing||staged||!validDraft(text))throw Object.assign(new Error('busy'),{code:'busy'});
      // A live editor supplies message text, not an assistant selection.
      typed?.(null);
      input.value=text;commit();
    },
    onNavigate(key, changed) {navigate = key; typed = changed;},
    restoreDraft(text) {
      if (!generation || composing || !validDraft(text)) throw Object.assign(new Error('busy'), {code:'busy'});
      staged = null;
      input.value = previous = text;
      // A slot switch is a new edit even if both conversations contain the
      // same text. A late receipt must never clear the destination draft.
      revision++;
      send('draft_updated', {text,revision});
      commands.changed();
      layout.schedule();
    },
    onSubmit(callback) { submit = callback; },
    snapshot({imageEdit = false} = {}) {
      if (!generation || composing) return null;
      // A new image-only draft is an edit, even without a text input event.
      // Give it a fresh revision so the previous receipt cannot clear it.
      commit(imageEdit && Boolean(staged));
      return {text: staged ? "" : previous, revision};
    },
    stageSubmission(operation, snapshot) {
      if (composing || staged || revision !== snapshot.revision || previous !== snapshot.text) return false;
      staged = {operation, revision};
      input.value = "";
      layout.schedule();
      commands.changed();
      return true;
    },
    restoreSubmission(operation) {
      if (composing || staged?.operation !== operation || staged.revision !== revision) return false;
      staged = null;
      input.value = previous;
      layout.schedule();
      commands.changed();
      return true;
    },
    clearIfRevision(expected) {
      if (composing || revision !== expected) return false;
      staged = null;
      input.value = "";
      commit();
      return true;
    },
    setExpanded(value) { layout.setExpanded(value); },
    prepareReveal(id) {
      commands.prepare?.();
      layout.flush();
      send('input_ready', {id});
    },
    commandSubmit() { return commands.submit(); },
  };
}
const bridge = webview2Bridge();
export const editor = inputEditor(bridge);
export const chat = chatPanel(bridge, editor);
connectLiveInput(bridge,editor,chat);
