import {node} from "../sharedweb/ui.mjs";
import {t, localizeError} from "../sharedweb/i18n.mjs";
import {TERMINAL_STATES} from "../sharedweb/workers-timeline-format.mjs";
import {classifyInteractionRisk, collectAnswers, distinctApprovalSummary, formatApprovalDetails, interactionQuestions, validateAnswers} from "../sharedassets/worker-interaction-model.mjs";
import {
  computeVisibleRequestIDs,
  createActionReconciler,
  createPanelOperationID,
  harnessDisplayName,
  panelCanRespond,
  panelComposerState,
} from "./desktop-panel-state.mjs";

/**
 * @typedef {import("../../types/workers.d.ts").PanelDetailView} PanelDetailView
 * @typedef {import("../../types/workers.d.ts").PanelHostInfo} PanelHostInfo
 * @typedef {import("../../types/workers.d.ts").PanelInteractionView} PanelInteractionView
 * @typedef {import("../../types/workers.d.ts").PanelTransport} PanelTransport
 * @typedef {import("../../types/workers.d.ts").PanelWorkerView} PanelWorkerView
 * @typedef {import("../../types/workers.d.ts").WorkerQuestion} WorkerQuestion
 * @typedef {import("../../types/workers.d.ts").WorkerTurnListItem} WorkerTurnListItem
 */

/**
 * @param {HTMLElement} field
 * @param {() => void} submit
 */
function submitOnEnter(field, submit) {
  let composing = false;
  field.addEventListener("compositionstart", () => { composing = true; });
  field.addEventListener("compositionend", () => { composing = false; });
  field.addEventListener("keydown", event => {
    if (event.key !== "Enter" || event.shiftKey || event.isComposing || composing) return;
    event.preventDefault();
    if (!event.repeat) submit();
  });
}

/**
 * @param {WorkerQuestion} question
 * @param {{text: string, selected: Record<string, Set<string>>, answers: Record<string, string>}} draft
 * @param {() => void} submit
 * @param {() => void} onEdit
 */
function fieldForQuestion(question, draft, submit, onEdit) {
  const id = question.id || "q1";
  const section = node("fieldset");
  const legend = node("legend", question.question || "");
  if (question.required) {
    const req = node("small", " · " + t("web.desktop_panel.required"));
    req.dataset.requiredBadge = "1";
    legend.append(req);
  }
  section.append(legend);
  const selected = draft.selected[id] = new Set();
  const free = /** @type {HTMLTextAreaElement} */ (node("textarea"));
  /** @type {HTMLButtonElement[]} */
  const buttons = [];
  function paint() {
    for (const button of buttons) button.setAttribute("aria-pressed", String(selected.has(button.dataset.label || "")));
  }
  for (const option of question.options || []) {
    const label = option.label || "";
    const button = /** @type {HTMLButtonElement} */ (node("button", [label, option.description].filter(Boolean).join(" — ")));
    button.type = "button";
    button.dataset.label = label;
    button.onclick = () => {
      const had = selected.has(label);
      if (!question.multi_select) {
        selected.clear();
        draft.text = draft.answers[id] = free.value = "";
      }
      if (had) selected.delete(label);
      else selected.add(label);
      paint();
      onEdit();
    };
    buttons.push(button);
    section.append(button);
  }
  paint();
  if (!buttons.length || question.is_other) {
    free.rows = 2;
    free.dataset.i18nPlaceholder = "common.worker_action.answer_placeholder";
    free.placeholder = t(free.dataset.i18nPlaceholder);
    free.oninput = () => {
      draft.text = draft.answers[id] = free.value;
      if (!question.multi_select && free.value.trim()) {
        selected.clear();
        paint();
      }
      onEdit();
    };
    submitOnEnter(free, submit);
    section.append(free);
  }
  return section;
}

/**
 * Approval card bound to one (turn, request) pair. Waiting for the native host
 * form never locks the worker or enters the panel_action receipt flow.
 * @param {HTMLElement} box
 * @param {HTMLElement} title
 * @param {PanelInteractionView} item
 * @param {{transport: PanelTransport, refresh: () => void, disposed: () => boolean, getHost: () => PanelHostInfo}} hooks
 * @param {(item: PanelInteractionView, feedbackKey: string) => void} onResolved
 */
function approvalControl(box, title, item, {transport, refresh, disposed, getHost}, onResolved) {
  const details = node("pre");
  const button = /** @type {HTMLButtonElement} */ (node("button", null, "primary"));
  const hint = node("p");
  button.type = "button";
  hint.setAttribute("role", "status");
  box.append(details, hint);
  let available = false, waiting = false, resolved = false, failed = false, feedback = "", truncated = false;

  function render() {
    const hostName = getHost().name || "";
    if (available && hostName && !resolved) {
      if (!button.parentNode) box.insertBefore(button, hint);
      button.disabled = waiting;
      const label = t(waiting ? "web.desktop_panel.reviewing" : "web.desktop_panel.review", {host: hostName});
      if (button.textContent !== label) button.textContent = label;
    } else button.remove();
    hint.hidden = available && !feedback;
    const manualKey = truncated ? "web.desktop_panel.approval_truncated" : "web.desktop_panel.manual";
    const text = hint.hidden ? "" : t(available || resolved ? feedback : manualKey);
    if (hint.textContent !== text) hint.textContent = text;
  }

  button.onclick = async () => {
    if (!button.isConnected || !available || waiting || resolved || disposed()) return;
    waiting = true;
    failed = false;
    feedback = "";
    render();
    try {
      const {status, unavailable} = await transport.review({turn_id: item.turn_id || "", request_id: item.request_id});
      resolved = status === "allow_once" || status === "deny";
      failed = Boolean(unavailable) || (!resolved && status !== "pending");
      feedback = status === "allow_once" ? "web.desktop_panel.review_allowed"
        : status === "deny" ? "web.desktop_panel.review_denied"
        : status === "pending" ? "web.desktop_panel.review_pending" : "web.desktop_panel.review_failed";
    } catch {
      failed = true;
      feedback = "web.desktop_panel.review_failed";
    }
    if (disposed()) return;
    waiting = false;
    if (resolved) onResolved(item, feedback);
    render();
    refresh();
  };

  /**
   * @param {PanelInteractionView} current
   * @param {PanelDetailView} detail
   */
  function update(current, detail) {
    const risk = classifyInteractionRisk(current);
    const tiers = {
      workspace: "common.worker_action.risk_workspace",
      outside: "common.worker_action.risk_outside",
      unknown: "common.worker_action.risk_unknown_scope",
      critical: "common.worker_action.risk_critical",
    };
    const label = [t("common.worker_action.badge_approval"), current.tool_name, t(tiers[risk.tier]), risk.riskLevel].filter(Boolean).join(" · ");
    if (title.textContent !== label) title.textContent = label;
    const summary = distinctApprovalSummary(current);
    const scopeLines = formatApprovalDetails(current, t);
    const reason = current.reason && current.reason !== summary && current.reason !== current.command ? current.reason : "";
    const text = [summary, current.command, ...scopeLines, reason].filter(Boolean).join("\n");
    if (details.textContent !== text) details.textContent = text;
    details.hidden = !text;
    truncated = Boolean(current.details_truncated);
    const host = getHost();
    available = Boolean(host.name) && panelCanRespond(current, detail?.turn?.turn_id, Boolean(host.review_available));
    render();
  }
  return {update, get showing() { return available && !failed && !resolved; }};
}

/**
 * @param {PanelInteractionView} item
 * @param {(payload: Record<string, any>) => any} act
 * @param {() => string} getHarnessName
 */
function answerFields(item, act, getHarnessName) {
  const fields = node("div");
  const questions = interactionQuestions(item);
  const draft = {text: "", selected: Object.create(null), answers: Object.create(null)};
  const submit = /** @type {HTMLButtonElement} */ (node("button", t("common.worker_action.send_answer"), "primary"));
  submit.type = "button";
  submit.dataset.i18n = "common.worker_action.send_answer";
  const validation = node("span", null, "issue");
  let validationKey = "";

  function syncTitle() {
    const harness = getHarnessName();
    submit.title = harness ? t("web.desktop_panel.reply", {harness}) : t("common.worker_action.send_answer");
    for (const badge of fields.querySelectorAll("[data-required-badge]")) {
      badge.textContent = " · " + t("web.desktop_panel.required");
    }
    validation.textContent = validationKey ? t(validationKey) : "";
  }

  function validate(collected) {
    const {valid, reason} = validateAnswers(item, collected);
    validationKey = valid ? "" : (reason === "empty"
      ? "web.desktop_panel.question_empty" : "web.desktop_panel.question_error");
    validation.textContent = validationKey ? t(validationKey) : "";
    return valid;
  }

  function onEdit() {
    if (validationKey) validate(collectAnswers({item, draft}));
  }

  submit.onclick = () => {
    const collected = collectAnswers({item, draft});
    if (!validate(collected)) return;
    act({
      action: "reply",
      turn_id: item.turn_id,
      request_id: item.request_id,
      text: collected.text,
      answers: collected.answers,
    });
  };
  for (const question of questions) fields.append(fieldForQuestion(question, draft, () => submit.click(), onEdit));
  fields.append(submit, validation);
  syncTitle();
  return {fields, syncTitle};
}

/**
 * @param {PanelInteractionView} item
 * @param {(payload: Record<string, any>) => any} act
 * @param {{transport: PanelTransport, refresh: () => void, visible: () => boolean, disposed: () => boolean, getHost: () => PanelHostInfo}} hooks
 * @param {(item: PanelInteractionView, feedbackKey: string) => void} onResolved
 */
function createInteraction(item, act, hooks, onResolved) {
  const box = node("div", null, "interaction"), title = node("strong");
  const status = node("p", null, "muted"), note = node("p");
  box.append(title, status, note);
  const approval = item.kind === "approval" ? approvalControl(box, title, item, hooks, onResolved) : null;
  const manual = node("p", t("web.desktop_panel.manual"));
  manual.dataset.i18n = "web.desktop_panel.manual";
  /** @type {{fields: HTMLElement, syncTitle: () => void} | undefined} */
  let questionUI;
  if (!approval) {
    title.dataset.i18n = "common.worker_action.badge_input";
    title.textContent = t(title.dataset.i18n);
    box.append(manual);
  }
  function update(current, locked, detail) {
    status.hidden = !current.escalate_at || Boolean(current.visible_to_human);
    if (!status.hidden) {
      const seconds = Math.max(0, Math.ceil((Date.parse(current.escalate_at) - Date.now()) / 1000));
      status.textContent = t(current.claimed_by_caller ? "web.workers.input_caller_verifying"
        : "web.workers.input_caller_grace", {seconds: String(seconds)});
    }
    note.hidden = !current.escalation_note;
    if (!note.hidden) note.textContent = t("common.worker_action.escalation_note", {note: current.escalation_note});
    if (approval) return approval.update(current, detail);
    const available = panelCanRespond(current, detail?.turn?.turn_id, false);
    manual.hidden = available;
    if (available && !questionUI) {
      questionUI = answerFields(current, act, () => harnessDisplayName(current.harness_id || detail?.turn?.harness_id));
      box.append(questionUI.fields);
    }
    if (questionUI) {
      questionUI.syncTitle();
      questionUI.fields.hidden = !available;
      for (const control of questionUI.fields.querySelectorAll("button,textarea")) {
        control.toggleAttribute("disabled", locked || !available);
      }
    }
  }
  const showing = () => box.isConnected && Boolean(approval ? approval.showing : (questionUI && !questionUI.fields.hidden));
  return {box, update, showing};
}

/**
 * Manages the pending interaction cards inside `#question-items`.
 * @param {Record<string, any>} dom
 * @param {(payload: Record<string, any>) => any} act
 * @param {{transport: PanelTransport, refresh: () => void, visible: () => boolean, disposed: () => boolean, getHost: () => PanelHostInfo}} hooks
 */
function panelQuestions(dom, act, hooks) {
  /** @type {Map<string, {worker: string, box: HTMLElement, update: Function, showing: () => boolean}>} */
  const forms = new Map();
  const identity = item => JSON.stringify([item.turn_id, item.request_id]);
  /** @type {{turn: string | undefined, ids: Set<string>} | undefined} */
  let lastVisible;
  /** @type {{key: string, feedback: string} | null} */
  let decision = null;

  function onResolved(item, feedback) {
    const key = identity(item);
    if (lastVisible?.ids.has(key)) decision = {key, feedback};
  }

  /**
   * @param {PanelDetailView | null | undefined} current
   * @param {boolean} locked
   * @param {string | undefined} turn
   */
  function update(current, locked, turn) {
    const items = current?.interactions || [];
    const ids = new Set(items.map(identity));
    for (const [key, form] of forms) {
      if (ids.has(key)) continue;
      form.box.remove();
      if (current && form.worker === current.turn.worker_id && !current.interactions_truncated) forms.delete(key);
    }
    dom.questionsSecret.hidden = !current?.has_secret_input;
    dom.questionsMore.hidden = !current?.interactions_truncated;
    dom.questions.hidden = !items.length && dom.questionsSecret.hidden && dom.questionsMore.hidden;
    if (!dom.questions.hidden || turn !== lastVisible?.turn) lastVisible = {turn, ids};
    if (decision && (!lastVisible || !lastVisible.ids.has(decision.key))) decision = null;
    dom.reviewOutcome.hidden = !decision || !dom.questions.hidden;
    const text = dom.reviewOutcome.hidden || !decision ? "" : t(decision.feedback);
    if (dom.reviewOutcome.textContent !== text) dom.reviewOutcome.textContent = text;
    dom.pending.textContent = dom.questions.hidden ? ""
      : (!dom.questionsMore.hidden || !dom.questionsSecret.hidden
        ? t("web.desktop_panel.outstanding")
        : t("common.worker_action.collapsed_summary", {count: String(items.length)}));
    for (const [pos, item] of items.entries()) {
      const key = identity(item);
      let form = forms.get(key);
      if (!form && current) {
        form = {worker: current.turn.worker_id, ...createInteraction(item, act, hooks, onResolved)};
        forms.set(key, form);
      }
      if (!form) continue;
      const at = dom.questionItems.children[pos];
      if (at !== form.box) dom.questionItems.insertBefore(form.box, at || null);
      form.update(item, locked, current);
    }
  }

  function visibleRequests(current, turnID, locked, visible) {
    const host = hooks.getHost();
    return computeVisibleRequestIDs({
      detail: current,
      turnID,
      visible,
      locked,
      hostReviewAvailable: Boolean(host.name && host.review_available),
      isShowing: item => Boolean(forms.get(identity(item))?.showing()),
    });
  }

  return {
    update,
    visibleRequests,
    clear() {
      forms.clear();
      dom.questionItems.replaceChildren();
    },
  };
}

/**
 * Coordinates write operations and lost-response reconciliation per worker.
 * @param {Record<string, any>} dom
 * @param {{transport: PanelTransport, refresh: () => void, disposed: () => boolean}} hooks
 * @param {{message: (text: string) => void, setMessageKey: (key: string, options?: {clearOnTerminal?: boolean}) => void, render: () => void, clearDraft: (turnID: string) => void, selected: () => any}} controls
 */
function panelActions(dom, {transport, refresh, disposed}, {message, setMessageKey, render, clearDraft, selected}) {
  const reconciler = createActionReconciler();
  const current = () => reconciler.forWorker(selected()?.worker_id);

  async function operate(worker, request, checking) {
    reconciler.begin(worker, request);
    render();
    let outcomeKey = "";
    let outcomeText = "";
    try {
      const result = checking
        ? await transport.read({action: "receipt", turn_id: request.turn_id, operation_id: request.operation_id})
        : await transport.write(request);
      if (disposed()) return;
      const done = reconciler.finish(worker, {result, checking});
      if (done.clearDraftTurnID) clearDraft(done.clearDraftTurnID);
      if (done.resolved && done.messageKey) outcomeKey = done.messageKey;
    } catch (err) {
      if (disposed()) return;
      const done = reconciler.finish(worker, {error: err, checking});
      if (done.resolved) outcomeText = localizeError(err, done.messageKey || "web.desktop_panel.rejected");
    } finally {
      if ((outcomeKey || outcomeText) && selected()?.worker_id === worker) {
        if (selected().turn_id !== request.turn_id) {
          message("");
        } else if (outcomeKey) {
          const clearOnTerminal = outcomeKey === "web.desktop_panel.stopped"
            || (outcomeKey === "web.desktop_panel.submitted" && request.action !== "send");
          setMessageKey(outcomeKey, {clearOnTerminal});
        } else {
          message(outcomeText);
        }
      }
      if (!disposed()) { render(); refresh(); }
    }
  }

  function act(payload) {
    const target = selected();
    if (disposed() || current() || !target || target.turn_id !== payload.turn_id) return;
    const request = {...payload, operation_id: createPanelOperationID()};
    return operate(target.worker_id, request, false);
  }

  dom.retry.onclick = () => {
    const record = current();
    if (record && !record.sending) void operate(selected().worker_id, record.request, true);
  };
  dom.dismiss.onclick = () => {
    const workerID = selected()?.worker_id;
    if (!workerID || !reconciler.dismiss(workerID)) return;
    message("");
    render();
  };

  function sync() {
    const record = current();
    dom.retry.hidden = !record;
    dom.retry.disabled = Boolean(record?.sending);
    dom.dismiss.hidden = !record?.missing || record.sending;
    if (record) {
      message(t(record.sending ? "web.desktop_panel.sending"
        : record.missing ? "web.desktop_panel.missing" : "web.desktop_panel.pending"));
    }
  }

  return {
    act,
    get locked() { return Boolean(current()); },
    sync,
    clear: () => reconciler.clear(),
  };
}

/**
 * Manages the panel footer: pending interactions, notices, reconciliation,
 * stop button, and steer/follow-up composer.
 * @param {Record<string, any>} dom
 * @param {{transport: PanelTransport, refresh: () => void, visible: () => boolean, disposed: () => boolean, getHost: () => PanelHostInfo}} hooks
 */
export function createPanelInput(dom, hooks) {
  /** @type {Map<string, {value: string, steer: boolean}>} */
  const drafts = new Map();
  /** @type {(WorkerTurnListItem & {worker_id: string, archived?: boolean, harness_id?: string}) | null} */
  let target = null;
  /** @type {PanelWorkerView | null} */
  let worker = null;
  /** @type {PanelDetailView | null} */
  let current = null;
  let busy = false;
  let activeMessageKey = "";
  let activeMessageClearsOnTerminal = false;

  const actions = panelActions(dom, hooks, {
    message,
    setMessageKey,
    render,
    selected: () => target,
    clearDraft(id) {
      drafts.delete(id);
      if (id === target?.turn_id) dom.draft.value = "";
    },
  });
  const questions = panelQuestions(dom, actions.act, hooks);

  /** @param {string} text */
  function applyNotice(text) {
    const next = text || "";
    const hidden = !next;
    if (dom.notice.hidden !== hidden) dom.notice.hidden = hidden;
    if (dom.message.textContent !== next) dom.message.textContent = next;
  }

  function message(text) {
    activeMessageKey = "";
    activeMessageClearsOnTerminal = false;
    applyNotice(text);
  }

  function syncTerminalNotice() {
    if (actions.locked || !activeMessageKey || !TERMINAL_STATES.has(target?.state || "")) return false;
    if (activeMessageKey === "web.desktop_panel.submitted_tool_boundary") {
      activeMessageKey = "web.desktop_panel.submitted_tool_boundary_ended";
      activeMessageClearsOnTerminal = false;
      return true;
    }
    if (activeMessageClearsOnTerminal) {
      activeMessageKey = "";
      activeMessageClearsOnTerminal = false;
      return true;
    }
    return false;
  }

  /**
   * @param {string} key
   * @param {{clearOnTerminal?: boolean}} [options]
   */
  function setMessageKey(key, {clearOnTerminal = false} = {}) {
    activeMessageKey = key || "";
    activeMessageClearsOnTerminal = Boolean(activeMessageKey && clearOnTerminal);
    syncTerminalNotice();
    applyNotice(activeMessageKey ? t(activeMessageKey) : "");
  }

  function render() {
    const locked = actions.locked;
    actions.sync();
    if (!locked) {
      if (syncTerminalNotice() && !activeMessageKey) applyNotice("");
      else if (activeMessageKey) applyNotice(t(activeMessageKey));
    }
    questions.update(current, locked, target?.turn_id);
    const draft = target ? drafts.get(target.turn_id) : undefined;
    const composer = panelComposerState({target, worker, draft, locked, busy});
    const harness = harnessDisplayName(worker?.harness_id || target?.harness_id || current?.turn?.harness_id);

    dom.composer.hidden = composer.hidden;
    dom.stop.hidden = !composer.canStop;
    dom.stop.disabled = composer.stopDisabled;
    dom.noSteer.hidden = !composer.showNoSteerHint;
    if (composer.showNoSteerHint) {
      dom.noSteer.textContent = harness ? t("web.desktop_panel.no_steer", {harness}) : t("web.desktop_panel.waiting_generic");
    }
    dom.draft.hidden = dom.send.hidden = !composer.canEdit;
    dom.draft.placeholder = harness ? t(composer.placeholderKey, {harness}) : t(composer.submitKey);
    dom.draft.setAttribute("aria-label", dom.draft.placeholder);
    dom.draft.readOnly = locked;
    dom.send.textContent = t(composer.submitKey);
    dom.send.disabled = locked || !dom.draft.value.trim();
  }

  /**
   * @param {WorkerTurnListItem | null | undefined} latest
   * @param {PanelDetailView | null | undefined} detail
   * @param {PanelWorkerView | null | undefined} nextWorker
   */
  function update(latest, detail, nextWorker) {
    const changed = target?.turn_id !== latest?.turn_id || target?.worker_id !== nextWorker?.worker_id;
    const isTerminal = Boolean(latest && TERMINAL_STATES.has(latest.state || ""));
    const ended = target?.state === "running" && isTerminal;
    worker = nextWorker || null;
    target = latest && nextWorker
      ? {...latest, worker_id: nextWorker.worker_id, archived: nextWorker.state === "closed", harness_id: nextWorker.harness_id}
      : null;
    current = detail || null;
    const wasBusy = busy;
    busy = Boolean(nextWorker?.state === "running" && isTerminal);
    if (!actions.locked && wasBusy && !busy) message("");
    if (changed) {
      dom.draft.value = (latest && drafts.get(latest.turn_id)?.value) || "";
      if (!actions.locked) message("");
    }
    if (!actions.locked && busy) setMessageKey("web.desktop_panel.busy");
    if (!actions.locked && ended && target && drafts.get(target.turn_id)?.steer) {
      setMessageKey("web.desktop_panel.old");
    }
    render();
  }

  dom.stop.onclick = () => {
    if (target) void actions.act({action: "cancel", turn_id: target.turn_id});
  };
  dom.draft.oninput = () => {
    if (!target) return;
    const id = target.turn_id;
    const steer = drafts.get(id)?.steer ?? target.state === "running";
    if (dom.draft.value) drafts.set(id, {value: dom.draft.value, steer});
    else {
      drafts.delete(id);
      if (steer && TERMINAL_STATES.has(target.state || "") && !actions.locked) message("");
    }
    render();
  };
  dom.send.onclick = () => {
    if (!target || dom.send.disabled || dom.send.hidden || dom.composer.hidden) return;
    const action = target.state === "running" ? "steer" : "send";
    void actions.act({action, turn_id: target.turn_id, text: dom.draft.value});
  };
  submitOnEnter(dom.draft, () => {
    if (target && TERMINAL_STATES.has(target.state || "") && drafts.get(target.turn_id)?.steer) dom.send.focus();
    else dom.send.click();
  });

  function visibleRequests(turnID) {
    return questions.visibleRequests(current, turnID, actions.locked, hooks.visible());
  }

  return {
    update,
    message,
    render,
    visibleRequests,
    clear() {
      target = worker = current = null;
      activeMessageKey = "";
      activeMessageClearsOnTerminal = false;
      actions.clear();
      questions.clear();
      drafts.clear();
      dom.draft.value = "";
    },
  };
}
