import {node} from "./ui.mjs";
import {t, localizeError} from "./i18n.mjs";
import {TERMINAL_STATES} from "./workers-timeline-format.mjs";
import {classifyInteractionRisk, collectAnswers, hasSecretQuestions, interactionQuestions, validateAnswers} from "./worker-interaction-model.mjs";
import {panelOperationID} from "./codex-panel-bridge.mjs";

// Only report requests that have a usable control in this panel.
function panelCanRespond(item, detail) {
  if (!item?.turn_id || item.turn_id !== detail?.turn?.turn_id || !item.request_id ||
      item.details_truncated || hasSecretQuestions(interactionQuestions(item))) return false;
  return item.kind === "input" || (item.kind === "approval" && detail.review_available === true);
}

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

function fieldForQuestion(question, draft, submit, onEdit) {
  const id = question.id || "q1";
  const section = node("fieldset");
  const legend = node("legend", question.question);
  if (question.required) legend.append(node("small", " · " + t("web.codex_panel.required")));
  section.append(legend);
  const selected = draft.selected[id] = new Set();
  const free = node("textarea");
  const buttons = [];
  function paint() {
    for (const button of buttons) button.setAttribute("aria-pressed", String(selected.has(button.dataset.label)));
  }
  for (const option of question.options || []) {
    const button = node("button", [option.label, option.description].filter(Boolean).join(" — "));
    button.type = "button";
    button.dataset.label = option.label;
    button.onclick = () => {
      const had = selected.has(option.label);
      if (!question.multi_select) {
        selected.clear();
        draft.text = draft.answers[id] = free.value = "";
      }
      if (had) selected.delete(option.label);
      else selected.add(option.label);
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

// This form belongs to one (turn, request) pair. Waiting for the native host
// form must not lock the worker or enter the panel_action receipt flow.
function approvalControl(box, title, item, {bridge, refresh, disposed}, onResolved) {
  const details = node("pre"), button = node("button", null, "primary"), hint = node("p");
  button.type = "button";
  hint.setAttribute("role", "status");
  box.append(details, hint);
  let available = false, waiting = false, resolved = false, failed = false, feedback = "";

  function render() {
    if (available && !resolved) {
      if (!button.parentNode) box.insertBefore(button, hint);
      button.disabled = waiting;
      const label = t(waiting ? "web.codex_panel.reviewing" : "web.codex_panel.review");
      if (button.textContent !== label) button.textContent = label;
    } else button.remove();
    hint.hidden = available && !feedback;
    const text = hint.hidden ? "" : t(available || resolved ? feedback : "web.codex_panel.manual");
    if (hint.textContent !== text) hint.textContent = text;
  }

  button.onclick = async () => {
    if (!button.isConnected || !available || waiting || resolved || disposed()) return;
    waiting = true;
    failed = false;
    feedback = "";
    render();
    try {
      const {status, unavailable} = await bridge.review({turn_id: item.turn_id, request_id: item.request_id});
      resolved = status === "allow_once" || status === "deny";
      failed = unavailable || (!resolved && status !== "pending");
      feedback = status === "allow_once" ? "web.codex_panel.review_allowed" :
        status === "deny" ? "web.codex_panel.review_denied" :
        status === "pending" ? "web.codex_panel.review_pending" : "web.codex_panel.review_failed";
    } catch {
      failed = true;
      feedback = "web.codex_panel.review_failed";
    }
    if (disposed()) return;
    waiting = false;
    if (resolved) onResolved(item, feedback);
    render();
    refresh();
  };

  function update(current, detail) {
    const risk = classifyInteractionRisk(current);
    const tiers = {workspace: "common.worker_action.risk_workspace", outside: "common.worker_action.risk_outside", critical: "common.worker_action.risk_critical"};
    const label = [t("common.worker_action.badge_approval"), current.tool_name, t(tiers[risk.tier]), risk.riskLevel].filter(Boolean).join(" · ");
    if (title.textContent !== label) title.textContent = label;
    const text = [current.summary, current.command, ...(current.paths || []), current.reason].filter(Boolean).join("\n");
    if (details.textContent !== text) details.textContent = text;
    details.hidden = !text;
    available = panelCanRespond(current, detail);
    render();
  }
  return {update, get showing() { return available && !failed && !resolved; }};
}

function answerFields(item, act) {
  const fields = node("div");
  const questions = interactionQuestions(item);
  const draft = {text: "", selected: Object.create(null), answers: Object.create(null)};
  const submit = node("button", t("common.worker_action.send_answer"), "primary");
  submit.dataset.i18nTitle = "web.codex_panel.reply";
  submit.title = t(submit.dataset.i18nTitle);
  const validation = node("span", null, "issue");
  function validate(collected) {
    const {valid, reason} = validateAnswers(item, collected);
    validation.textContent = valid ? "" : t(reason === "empty" ?
      "web.codex_panel.question_empty" : "web.codex_panel.question_error");
    return valid;
  }
  function onEdit() {
    if (validation.textContent) validate(collectAnswers({item, draft}));
  }
  submit.dataset.i18n = "common.worker_action.send_answer";
  submit.onclick = () => {
    const collected = collectAnswers({item, draft});
    if (!validate(collected)) return;
    // Keep the custom choice alongside the checked options, as collectAnswers
    // already does for multi-question forms.
    const q = questions[0];
    if (questions.length === 1 && q.multi_select && q.is_other && collected.text) {
      const id = q.id || "q1";
      collected.answers[id] = [...(collected.answers[id] || []), collected.text];
      collected.text = "";
    }
    act({action: "reply", turn_id: item.turn_id, request_id: item.request_id,
      text: collected.text, answers: collected.answers});
  };
  for (const question of questions) fields.append(fieldForQuestion(question, draft, () => submit.click(), onEdit));
  fields.append(submit, validation);
  return fields;
}

function createInteraction(item, act, hooks, onResolved) {
  const box = node("div", null, "interaction"), title = node("strong");
  const status = node("p", null, "muted"), note = node("p");
  box.append(title, status, note);
  const approval = item.kind === "approval" ? approvalControl(box, title, item, hooks, onResolved) : null;
  const manual = node("p", t("web.codex_panel.manual"));
  manual.dataset.i18n = "web.codex_panel.manual";
  let fields;
  if (!approval) {
    title.dataset.i18n = "common.worker_action.badge_input";
    title.textContent = t(title.dataset.i18n);
    box.append(manual);
  }
  function update(current, locked, detail) {
    status.hidden = !current.escalate_at || current.visible_to_human;
    if (!status.hidden) {
      const seconds = Math.max(0, Math.ceil((Date.parse(current.escalate_at) - Date.now()) / 1000));
      status.textContent = t(current.claimed_by_caller ? "web.workers.input_caller_verifying" :
        "web.workers.input_caller_grace", {seconds});
    }
    note.hidden = !current.escalation_note;
    if (!note.hidden) note.textContent = t("common.worker_action.escalation_note", {note: current.escalation_note});
    if (approval) return approval.update(current, detail);
    // A smaller page budget can temporarily omit the questions. Keep the
    // draft, but only expose its fields while the full question is available.
    const available = panelCanRespond(current, detail);
    manual.hidden = available;
    if (available && !fields) {
      fields = answerFields(current, act);
      box.append(fields);
    }
    if (fields) {
      fields.hidden = !available;
      for (const control of fields.querySelectorAll("button,textarea")) control.toggleAttribute("disabled", locked || !available);
    }
  }
  const showing = () => box.isConnected && (approval ? approval.showing : fields && !fields.hidden);
  return {box, update, showing};
}

function panelQuestions(dom, act, hooks) {
  const forms = new Map();
  const secret = node("p", t("web.codex_panel.secret"));
  secret.dataset.i18n = "web.codex_panel.secret";
  const other = node("p", t("web.codex_panel.manual"));
  other.dataset.i18n = "web.codex_panel.manual";
  dom.questions.append(secret, other);
  const outcome = node("output");
  dom.questions.after(outcome);
  const identity = item => JSON.stringify([item.turn_id, item.request_id]);
  let lastVisible, decision;
  function onResolved(item, feedback) {
    const key = identity(item);
    if (lastVisible?.ids.has(key)) decision = {key, feedback};
  }
  function update(current, locked, turn) {
    const items = current?.interactions || [];
    const ids = new Set(items.map(identity));
    for (const [key, form] of forms) {
      if (ids.has(key)) continue;
      // A worker switch only detaches the form. The next authoritative detail
      // for its own worker tells us whether the request is still pending.
      form.box.remove();
      if (current && form.worker === current.turn.worker_id && !current.interactions_truncated) forms.delete(key);
    }
    secret.hidden = !current?.has_secret_input;
    other.hidden = !current?.interactions_truncated;
    dom.questions.hidden = !items.length && secret.hidden && other.hidden;
    // A poll may remove the resolved card before the host returns its result.
    // Remember its identity until another request or selection replaces it.
    if (!dom.questions.hidden || turn !== lastVisible?.turn) lastVisible = {turn, ids};
    if (decision && !lastVisible.ids.has(decision.key)) decision = null;
    outcome.hidden = !decision || !dom.questions.hidden;
    const text = outcome.hidden ? "" : t(decision.feedback);
    if (outcome.textContent !== text) outcome.textContent = text;
    dom.pending.textContent = dom.questions.hidden ? "" : !other.hidden || !secret.hidden
      ? t("web.codex_panel.outstanding") : t("common.worker_action.collapsed_summary", {count: items.length});
    for (const [pos, item] of items.entries()) {
      const key = identity(item);
      let form = forms.get(key);
      if (!form) {
        form = {worker: current.turn.worker_id, ...createInteraction(item, act, hooks, onResolved)};
        forms.set(key, form);
      }
      const at = dom.questions.children[pos + 2];
      if (at !== form.box) dom.questions.insertBefore(form.box, at || null);
      form.update(item, locked, current);
    }
  }
  function visibleRequests(current, locked) {
    return (current?.interactions || []).filter(item =>
      !(locked && item.kind === "input") && forms.get(identity(item))?.showing()
    ).map(item => item.request_id);
  }
  return {update, visibleRequests, clear: () => forms.clear()};
}

// A lost response blocks duplicate actions on this worker only. Reconciliation
// always reads the original operation id, including after switching workers.
function panelActions(dom, {bridge, refresh, disposed}, {message, render, clearDraft, selected}) {
  const pending = new Map();
  const current = () => pending.get(selected()?.worker_id);

  async function operate(worker, record, checking) {
    const {request} = record;
    record.sending = true;
    pending.set(worker, record);
    render();
    let outcome = "";
    try {
      const result = checking ? await bridge.read({
        action: "receipt", turn_id: request.turn_id, operation_id: request.operation_id,
      }) : await bridge.write(request);
      if (disposed()) return;
      if (result.status === "completed") {
        if (request.action === "steer" || request.action === "send") clearDraft(request.turn_id);
        outcome = t(request.action === "cancel" ? "web.codex_panel.stopped" : "web.codex_panel.submitted");
      } else if (result.status === "rejected") outcome = t("web.codex_panel.rejected");
    } catch (err) {
      if (disposed()) return;
      if (checking) record.missing = err.code === "operation_not_found" || err.code === "operation_expired";
      else if (typeof err.code === "string" && !["result_unknown", "disconnected", "wait_timeout"].includes(err.code)) {
        outcome = localizeError(err, "web.codex_panel.rejected");
      }
    } finally {
      record.sending = false;
      if (outcome) {
        pending.delete(worker);
        if (selected()?.worker_id === worker) message(selected().turn_id === request.turn_id ? outcome : "");
      }
      if (!disposed()) { render(); refresh(); }
    }
  }

  function act(payload) {
    const target = selected();
    if (disposed() || current() || !target || target.turn_id !== payload.turn_id) return;
    const request = {...payload, operation_id: panelOperationID()};
    return operate(target.worker_id, {request}, false);
  }
  dom.retry.onclick = () => {
    const record = current();
    if (record && !record.sending) void operate(selected().worker_id, record, true);
  };
  dom.dismiss.onclick = () => {
    const record = current();
    if (!record?.missing || record.sending) return;
    pending.delete(selected().worker_id);
    message("");
    render();
  };
  function sync() {
    const record = current();
    dom.retry.hidden = !record;
    dom.retry.disabled = Boolean(record?.sending);
    dom.dismiss.hidden = !record?.missing || record.sending;
    if (record) message(t(record.sending ? "web.codex_panel.sending" :
      record.missing ? "web.codex_panel.missing" : "web.codex_panel.pending"));
  }
  return {act, get locked() { return Boolean(current()); }, sync, clear: () => pending.clear()};
}

export function createPanelInput(dom, hooks) {
  const drafts = new Map();
  let target, current, busy = false;
  const actions = panelActions(dom, hooks, {message, render, selected: () => target, clearDraft(id) {
    drafts.delete(id);
    if (id === target?.turn_id) dom.draft.value = "";
  }});
  const questions = panelQuestions(dom, actions.act, hooks);
  function message(text) {
    dom.notice.hidden = !text;
    dom.message.textContent = text || "";
  }
  function render() {
    const locked = actions.locked;
    actions.sync();
    questions.update(current, locked, target?.turn_id);
    const followup = TERMINAL_STATES.has(target?.state);
    const steer = target?.state === "running";
    dom.composer.hidden = !target || target.archived || busy || target.state === "reconciliation_required";
    dom.stop.hidden = followup;
    dom.stop.disabled = locked;
    dom.draft.hidden = dom.send.hidden = !steer && !followup;
    dom.draft.placeholder = t(steer ? "web.codex_panel.text" : "web.codex_panel.next");
    dom.draft.setAttribute("aria-label", dom.draft.placeholder);
    dom.draft.readOnly = locked;
    const late = followup && drafts.get(target?.turn_id)?.steer;
    dom.send.textContent = t(late ? "web.codex_panel.followup" : steer ? "web.codex_panel.steer" : "web.codex_panel.ask");
    dom.send.disabled = locked || !dom.draft.value.trim();
  }
  function update(latest, detail, worker) {
    const changed = target?.turn_id !== latest?.turn_id;
    const ended = target?.state === "running" && TERMINAL_STATES.has(latest?.state);
    target = latest ? {...latest, worker_id: worker.worker_id, archived: worker?.state === "closed"} : null;
    current = detail;
    const wasBusy = busy;
    busy = Boolean(worker?.state === "running" && TERMINAL_STATES.has(latest?.state));
    if (!actions.locked && wasBusy && !busy) message("");
    if (changed) {
      dom.draft.value = drafts.get(latest?.turn_id)?.value || "";
      if (!actions.locked) message("");
    }
    if (!actions.locked && busy) message(t("web.codex_panel.busy"));
    if (!actions.locked && ended && drafts.get(target?.turn_id)?.steer) message(t("web.codex_panel.old"));
    render();
  }
  dom.stop.onclick = () => actions.act({action: "cancel", turn_id: target.turn_id});
  dom.draft.oninput = () => {
    if (!target) return;
    const id = target.turn_id;
    const steer = drafts.get(id)?.steer ?? target.state === "running";
    if (dom.draft.value) drafts.set(id, {value: dom.draft.value, steer});
    else {
      drafts.delete(id);
      if (steer && TERMINAL_STATES.has(target.state) && !actions.locked) message("");
    }
    render();
  };
  dom.send.onclick = () => {
    if (!target || dom.send.disabled || dom.send.hidden || dom.composer.hidden) return;
    const action = target.state === "running" ? "steer" : "send";
    void actions.act({action, turn_id: target.turn_id, text: dom.draft.value});
  };
  submitOnEnter(dom.draft, () => {
    if (TERMINAL_STATES.has(target?.state) && drafts.get(target.turn_id)?.steer) dom.send.focus();
    else dom.send.click();
  });
  function visibleRequests(turn) {
    if (!hooks.visible() || turn !== current?.turn.turn_id) return [];
    return questions.visibleRequests(current, actions.locked);
  }
  return {update, message, render, visibleRequests, clear() {
    target = current = null;
    actions.clear();
    questions.clear();
    drafts.clear();
    dom.draft.value = "";
    dom.questions.replaceChildren();
  }};
}
