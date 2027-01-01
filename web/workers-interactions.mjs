import {node} from "./sharedweb/ui.mjs";
import {t} from "./sharedweb/i18n.mjs";
import {
  INTERACTION_SWITCH_GUARD_MS,
  classifyInteractionRisk,
  collectAnswers,
  distinctApprovalSummary,
  formatApprovalDetails,
  hasSecretQuestions,
  interactionQuestions,
  isInteractionGuarded,
  isPerQuestionMode,
  shouldArmSwitchGuard,
  shouldPreserveSecretInputs,
  shouldWrapCommand,
  validateAnswers,
  workspaceFolderName,
} from "./sharedassets/worker-interaction-model.mjs";

const RISK_LABEL_KEYS = {
  critical: "common.worker_action.risk_critical",
  outside: "common.worker_action.risk_outside",
  unknown: "common.worker_action.risk_unknown_scope",
  workspace: "common.worker_action.risk_workspace",
};
const RISK_TONES = {
  critical: "error",
  outside: "warn",
  unknown: "warn",
  workspace: "",
};

export function createWorkersInteractionsController({
  interactionsEl,
  dialog,
  isVisible = () => Boolean(dialog?.open),
  desktop = false,
  now = () => Date.now(),
  getBusyAction,
  onDecide,
  onDraftChange = () => {},
}) {
  let interactions = [];
  let collapsed = false;
  let activeInteractionID = "";
  let interactionCmdExpanded = false;
  let lastInteractionsSig = null;
  let lastLocaleTag = "";
  let interactionGuardUntil = 0;
  let interactionGuardTimer = null;
  let countdownEl = null;
  let countdownMeta = null;
  let countdownTimer = null;

  // Ordinary drafts (non-secret fields only). Secret text and secret option
  // selections live strictly for the lifetime of the currently displayed card.
  const interactionDrafts = new Map();
  const secretInputs = new Map(); // question_id -> HTMLInputElement (type=password)
  const secretSelected = new Map(); // question_id -> Set<string>
  let renderedSecretReqID = "";
  let secretHeadEl = null;
  let secretActionButtons = [];
  let secretControlInputs = [];

  function hasSecretDraft() {
    for (const input of secretInputs.values()) if (input.value) return true;
    for (const selected of secretSelected.values()) if (selected.size) return true;
    return false;
  }

  function hasAnswer(draft) {
    return Boolean(draft.text || Object.values(draft.answers).some(Boolean) ||
      Object.values(draft.selected).some(options => options.size));
  }

  function clearSecretState() {
    if (hasSecretDraft()) onDraftChange();
    for (const input of secretInputs.values()) {
      input.value = "";
    }
    secretInputs.clear();
    secretSelected.clear();
    renderedSecretReqID = "";
    secretHeadEl = null;
    secretActionButtons = [];
    secretControlInputs = [];
  }

  function clearInteractionGuard() {
    if (interactionGuardTimer !== null) {
      clearTimeout(interactionGuardTimer);
      interactionGuardTimer = null;
    }
    interactionGuardUntil = 0;
  }

  function isGuarded() {
    return isInteractionGuarded(now(), interactionGuardUntil);
  }

  function armInteractionGuard() {
    clearInteractionGuard();
    interactionGuardUntil = now() + INTERACTION_SWITCH_GUARD_MS;
    interactionGuardTimer = setTimeout(() => {
      interactionGuardTimer = null;
      if (isVisible() && interactions.length) render(true);
    }, INTERACTION_SWITCH_GUARD_MS);
  }

  function clearCountdown() {
    if (countdownTimer !== null) {
      clearTimeout(countdownTimer);
      countdownTimer = null;
    }
    countdownEl = null;
    countdownMeta = null;
  }

  function paintCountdown() {
    if (!countdownEl || !countdownMeta) return;
    const secs = Math.max(0, Math.ceil((countdownMeta.dueMs - now()) / 1000));
    const key = countdownMeta.claimed ? "web.workers.input_caller_verifying" : "web.workers.input_caller_grace";
    countdownEl.textContent = t(key, {seconds: String(secs)});
  }

  function armCountdown(el, item) {
    clearCountdown();
    const dueMs = Date.parse(item.escalate_at);
    if (!el || Number.isNaN(dueMs)) return;
    countdownEl = el;
    countdownMeta = {dueMs, claimed: Boolean(item.claimed_by_caller)};
    paintCountdown();
    const tick = () => {
      countdownTimer = null;
      if (!isVisible() || !countdownEl || !countdownMeta) {
        clearCountdown();
        return;
      }
      paintCountdown();
      if (countdownMeta.dueMs > now()) {
        countdownTimer = setTimeout(tick, 1000);
      }
    };
    if (dueMs > now()) {
      countdownTimer = setTimeout(tick, 1000);
    }
  }

  function setVisible(visible) {
    if (!visible) {
      if (countdownTimer !== null) clearTimeout(countdownTimer);
      countdownTimer = null;
      return;
    }
    const active = interactions.find(item => item.request_id === activeInteractionID);
    if (countdownEl && active?.escalate_at) armCountdown(countdownEl, active);
  }

  function getInteractionDraft(reqID) {
    if (!interactionDrafts.has(reqID)) {
      interactionDrafts.set(reqID, {text: "", answers: {}, selected: {}});
    }
    return interactionDrafts.get(reqID);
  }

  function setItems(nextItems) {
    interactions = Array.isArray(nextItems) ? nextItems : [];
    // A reply may finish while the view is hidden and render() is paused.
    const live = new Set(interactions.map(item => item.request_id));
    for (const [id, draft] of interactionDrafts) {
      if (live.has(id)) continue;
      if (hasAnswer(draft)) onDraftChange();
      interactionDrafts.delete(id);
    }
    if (renderedSecretReqID && !live.has(renderedSecretReqID)) clearSecretState();
  }

  function hasItems() {
    return interactions.length > 0;
  }

  function invalidateLocale() {
    lastInteractionsSig = null;
    lastLocaleTag = "";
  }

  function stop() {
    clearSecretState();
    clearInteractionGuard();
    clearCountdown();
    activeInteractionID = "";
    lastInteractionsSig = null;
    lastLocaleTag = "";
    if (interactionsEl) {
      interactionsEl.hidden = true;
      interactionsEl.replaceChildren();
    }
  }

  function toggleQueue() {
    collapsed = !collapsed;
    clearSecretState();
    clearCountdown();
    lastInteractionsSig = null;
    render(true);
    interactionsEl.querySelectorAll(".workers-int-toggle")[0]?.focus({preventScroll: true});
  }

  function queueToggle() {
    const text = collapsed ? t("web.workers.queue_show") : t("web.workers.queue_hide");
    const button = node("button", text, "secondary workers-int-toggle");
    button.type = "button";
    button.setAttribute("aria-expanded", String(!collapsed));
    button.addEventListener("click", toggleQueue);
    return button;
  }

  function renderReminder() {
    const count = interactions.length;
    const approvals = interactions.filter(item => item.kind === "approval").length;
    const label = t("common.worker_action.queue_breakdown", {approvals, inputs: count - approvals});
    const signature = JSON.stringify([label, count]);
    if (signature === lastInteractionsSig) return;
    lastInteractionsSig = signature;
    interactionsEl.hidden = false;
    interactionsEl.replaceChildren(node("strong", t("web.workers.pending_count", {count})),
      node("span", label, "worker-meta-line"), queueToggle());
  }

  function buildHead(item, idx) {
    const head = node("div", null, "workers-int-head");
    const left = node("div", null, "workers-int-head-left");
    const kindBadge = node("span", t(item.kind === "approval" ? "common.worker_action.badge_approval" : "common.worker_action.badge_input"), "badge");
    kindBadge.dataset.tone = item.kind === "approval" ? "warn" : "ok";
    const src = `${item.worker_alias || item.worker_id} · ${item.harness_id}`;
    left.append(kindBadge, node("strong", src));
    if (item.workspace_root) left.append(node("span", workspaceFolderName(item.workspace_root), "worker-meta-line"));
    head.append(left);

    if (interactions.length > 1) {
      const approvals = interactions.filter(x => x.kind === "approval").length;
      const inputs = interactions.length - approvals;
      const pager = node("div", null, "workers-int-pager");
      const prev = node("button", "‹", "secondary");
      prev.type = "button";
      prev.setAttribute("aria-label", t("common.worker_action.prev"));
      prev.addEventListener("click", () => {
        clearSecretState();
        activeInteractionID = interactions[(idx - 1 + interactions.length) % interactions.length].request_id;
        interactionCmdExpanded = false;
        render(true);
      });
      const next = node("button", "›", "secondary");
      next.type = "button";
      next.setAttribute("aria-label", t("common.worker_action.next"));
      next.addEventListener("click", () => {
        clearSecretState();
        activeInteractionID = interactions[(idx + 1) % interactions.length].request_id;
        interactionCmdExpanded = false;
        render(true);
      });
      pager.append(
        node("span", t("common.worker_action.queue_breakdown", {approvals, inputs})),
        prev,
        node("span", `${idx + 1} / ${interactions.length}`),
        next,
      );
      head.append(pager);
    }
    if (desktop) head.append(queueToggle());
    return head;
  }

  function activeItem() {
    const liveIDs = new Set(interactions.map(x => x.request_id));
    if (!interactions.length) {
      clearSecretState();
      interactionsEl.hidden = true;
      interactionsEl.replaceChildren();
      activeInteractionID = "";
      collapsed = false;
      lastInteractionsSig = "";
      clearInteractionGuard();
      clearCountdown();
      return;
    }

    const prevActiveID = activeInteractionID;
    if (!liveIDs.has(activeInteractionID)) {
      if (renderedSecretReqID && renderedSecretReqID !== interactions[0].request_id) {
        clearSecretState();
      }
      activeInteractionID = interactions[0].request_id;
      interactionCmdExpanded = false;
    }
    if (shouldArmSwitchGuard(prevActiveID, activeInteractionID, liveIDs)) {
      armInteractionGuard();
    }

    return activeInteractionID;
  }

  function render(force = false) {
    if (!interactionsEl || (desktop && !isVisible()) || !activeItem()) return;
    if (desktop) {
      interactionsEl.dataset.collapsed = String(collapsed);
      if (collapsed) return renderReminder();
    }
    const idx = Math.max(0, interactions.findIndex(x => x.request_id === activeInteractionID));
    const item = interactions[idx];
    const busyAction = Boolean(getBusyAction?.());
    const guarded = isGuarded();
    const actionDisabled = busyAction || guarded;
    const draft = getInteractionDraft(item.request_id);
    const localeTag = t("common.worker_action.badge_approval");
    const qs = interactionQuestions(item);
    const isSecretCard = item.kind !== "approval" && hasSecretQuestions(qs);

    // Keep live secret input DOM intact when the same secret card stays active
    // across background polls, newly queued interactions from other workers, or
    // busy/guard state transitions. Update header pager & disabled states in place.
    if (shouldPreserveSecretInputs({
      item,
      renderedRequestID: renderedSecretReqID,
      hasLiveDom: Boolean(secretHeadEl),
      localeChanged: localeTag !== lastLocaleTag,
    })) {
      const freshHead = buildHead(item, idx);
      secretHeadEl.replaceChildren(...freshHead.children);
      for (const btn of secretActionButtons) {
        btn.disabled = actionDisabled;
      }
      for (const el of secretControlInputs) {
        el.disabled = busyAction;
      }
      paintCountdown();
      return;
    }

    const sig = JSON.stringify({
      locale: localeTag,
      ids: interactions.map(x => x.request_id),
      active: item.request_id,
      visible: Boolean(item.visible_to_human),
      claimed: Boolean(item.claimed_by_caller),
      escalateAt: item.escalate_at || "",
      note: item.escalation_note || "",
      expanded: interactionCmdExpanded,
      busyAction,
      guarded,
      selected: Object.fromEntries(Object.entries(draft.selected).map(([k, v]) => [k, Array.from(v)])),
    });
    if (!force && sig === lastInteractionsSig) {
      paintCountdown();
      return;
    }
    lastInteractionsSig = sig;
    lastLocaleTag = localeTag;
    clearCountdown();
    clearSecretState();

    interactionsEl.hidden = false;
    interactionsEl.replaceChildren();

    const head = buildHead(item, idx);
    interactionsEl.append(head);
    const body = desktop ? node("div", null, "workers-int-body") : interactionsEl;
    if (desktop) interactionsEl.append(body);

    if (item.kind === "approval") {
      renderApprovalBody(body, item, actionDisabled);
    } else {
      renderInputBody(body, item, qs, draft, busyAction, actionDisabled, isSecretCard ? head : null);
    }
  }

  function renderApprovalBody(body, item, actionDisabled) {
    const meta = node("div", null, "workers-int-actions");
    if (item.tool_name) meta.append(node("span", item.tool_name, "badge"));
    const risk = classifyInteractionRisk(item);
    const riskBadge = node("span", t(RISK_LABEL_KEYS[risk.tier]), "badge");
    if (RISK_TONES[risk.tier]) riskBadge.dataset.tone = RISK_TONES[risk.tier];
    meta.append(riskBadge);
    body.append(meta);

    const detailsScroll = node("div", null, "workers-int-scroll");
    const summary = distinctApprovalSummary(item);
    if (summary) detailsScroll.append(node("p", summary, "worker-meta-line"));
    for (const line of formatApprovalDetails(item, t)) {
      detailsScroll.append(node("p", line, "worker-meta-line"));
    }
    if (item.reason && item.reason !== summary && item.reason !== item.command) {
      detailsScroll.append(node("p", item.reason, "worker-meta-line"));
    }
    if (item.command) {
      const pre = node("pre", item.command, interactionCmdExpanded ? "workers-int-cmd expanded" : "workers-int-cmd");
      detailsScroll.append(pre);
      if (shouldWrapCommand(item.command)) {
        const toggle = node("button", t(interactionCmdExpanded ? "common.worker_action.cmd_collapse" : "common.worker_action.cmd_expand"), "secondary");
        toggle.type = "button";
        toggle.addEventListener("click", () => { interactionCmdExpanded = !interactionCmdExpanded; render(true); });
        detailsScroll.append(toggle);
      }
    }
    if (detailsScroll.children.length > 0) body.append(detailsScroll);
    const actions = node("div", null, "workers-int-actions");
    const bOnce = node("button", t("common.worker_action.allow_once"));
    bOnce.type = "button";
    bOnce.disabled = actionDisabled;
    bOnce.addEventListener("click", () => void onDecide({request_id: item.request_id, decision: "allow_once"}));
    actions.append(bOnce);

    if (risk.allowSession) {
      const bSess = node("button", t("common.worker_action.allow_session"), "secondary");
      bSess.type = "button";
      bSess.disabled = actionDisabled;
      bSess.addEventListener("click", () => void onDecide({request_id: item.request_id, decision: "allow_session"}));
      actions.append(bSess);
    }

    const bDeny = node("button", t("common.worker_action.deny"), "secondary");
    bDeny.type = "button";
    bDeny.disabled = actionDisabled;
    bDeny.addEventListener("click", () => void onDecide({request_id: item.request_id, decision: "deny"}));
    actions.append(bDeny);

    const bCancel = node("button", t("common.worker_action.cancel_turn"), "danger");
    bCancel.type = "button";
    bCancel.disabled = actionDisabled;
    bCancel.addEventListener("click", () => void onDecide({request_id: item.request_id, decision: "cancel_turn"}));
    actions.append(bCancel);
    interactionsEl.append(actions);
  }

  function addQuestionOptions(body, q, qID, draft, controls) {
    const {questionChips, questionInputs, hasSecret, perQuestion, busyAction} = controls;
    let sel;
    if (q.is_secret) {
      if (!secretSelected.has(qID)) secretSelected.set(qID, new Set());
      sel = secretSelected.get(qID);
    } else {
      if (!draft.selected[qID]) draft.selected[qID] = new Set();
      sel = draft.selected[qID];
    }
    const optRow = node("div", null, "workers-int-opts");
    const chips = [];
    for (const opt of q.options) {
      const chip = node("button", opt.description ? `${opt.label} — ${opt.description}` : opt.label, "workers-int-opt");
      chip.type = "button";
      chip.dataset.optionLabel = opt.label;
      chip.setAttribute("aria-pressed", sel.has(opt.label) ? "true" : "false");
      chip.disabled = busyAction;
      chip.addEventListener("click", () => {
        onDraftChange();
        if (q.multi_select) {
          if (sel.has(opt.label)) sel.delete(opt.label); else sel.add(opt.label);
        } else {
          const had = sel.has(opt.label);
          sel.clear();
          if (!had) {
            sel.add(opt.label);
            if (!q.is_secret) {
              draft.answers[qID] = "";
              const qi = questionInputs.get(qID);
              if (qi) qi.value = "";
              if (!perQuestion) draft.text = "";
            }
          }
        }
        if (hasSecret) {
          for (const c of chips) {
            c.setAttribute("aria-pressed", sel.has(c.dataset.optionLabel) ? "true" : "false");
          }
        } else {
          render(true);
        }
      });
      chips.push(chip);
      if (hasSecret) secretControlInputs.push(chip);
      optRow.append(chip);
    }
    questionChips.set(qID, chips);
    body.append(optRow);
  }

  function addTextarea(body, item, draft, singleQ, {questionChips, busyAction}) {
    const textarea = node("textarea", null, "workers-int-input");
    textarea.placeholder = t("common.worker_action.answer_placeholder");
    textarea.value = draft.text || "";
    textarea.disabled = busyAction;
    let composing = false;
    const syncSingleTextarea = () => {
      onDraftChange();
      draft.text = textarea.value;
      if (singleQ && !singleQ.multi_select && textarea.value.trim()) {
        const qID = singleQ.id || "q1";
        if (draft.selected[qID]?.size) {
          draft.selected[qID].clear();
          for (const c of questionChips.get(qID) || []) {
            c.setAttribute("aria-pressed", "false");
          }
        }
      }
    };
    textarea.addEventListener("compositionstart", () => { composing = true; });
    textarea.addEventListener("compositionend", () => { composing = false; syncSingleTextarea(); });
    textarea.addEventListener("input", syncSingleTextarea);
    const submitAns = () => {
      const collected = collectAnswers({item, draft});
      const validation = validateAnswers(item, collected);
      if (!validation.valid) {
        textarea.focus?.();
        return;
      }
      void onDecide({
        request_id: item.request_id,
        decision: "answer",
        text: collected.text,
        answers: collected.answers,
      });
    };
    textarea.addEventListener("keydown", ev => {
      if (ev.key === "Enter" && !ev.shiftKey && !composing && !ev.isComposing) {
        ev.preventDefault();
        submitAns();
      }
    });
    body.append(textarea);
    return submitAns;
  }

  function addQuestionInput(body, q, qID, draft, controls, submit) {
    const {questionChips, questionInputs, hasSecret, busyAction} = controls;
    if (!q.is_secret && q.options?.length && !q.is_other) return null;
    const input = node("input", null, q.is_secret ? "workers-int-secret" : "workers-int-input");
    input.type = q.is_secret ? "password" : "text";
    input.placeholder = t("common.worker_action.answer_placeholder");
    input.dataset.questionId = qID;
    input.disabled = busyAction;
    let composing = false;
    if (q.is_secret) {
      input.autocomplete = "new-password";
      input.spellcheck = false;
      secretInputs.set(qID, input);
    } else {
      input.value = draft.answers[qID] || "";
      questionInputs.set(qID, input);
      const sync = () => {
        draft.answers[qID] = input.value;
        if (!q.multi_select && input.value.trim() && draft.selected[qID]?.size) {
          draft.selected[qID].clear();
          for (const chip of questionChips.get(qID) || []) chip.setAttribute("aria-pressed", "false");
        }
      };
      input.addEventListener("compositionend", sync);
      input.addEventListener("input", sync);
    }
    input.addEventListener("input", () => onDraftChange());
    input.addEventListener("compositionstart", () => { composing = true; });
    input.addEventListener("compositionend", () => { composing = false; onDraftChange(); });
    input.addEventListener("keydown", ev => {
      if (ev.key === "Enter" && !composing && !ev.isComposing) {
        ev.preventDefault();
        submit();
      }
    });
    if (hasSecret) secretControlInputs.push(input);
    body.append(input);
    return input;
  }

  function renderInputBody(body, item, qs, draft, busyAction, actionDisabled, headEl) {
    if (!item.visible_to_human && item.escalate_at) {
      const waitBadge = node("span", "", "badge");
      waitBadge.dataset.tone = "warn";
      armCountdown(waitBadge, item);
      body.append(waitBadge);
    }
    if (item.escalation_note) {
      body.append(node("p", t("common.worker_action.escalation_note", {note: item.escalation_note}), "worker-meta-line"));
    }
    const hasSecret = hasSecretQuestions(qs);
    const perQuestion = isPerQuestionMode(qs);
    const questionInputs = new Map();
    const questionChips = new Map();
    let focusTarget = null;
    let submitAns = () => {};

    const controls = {questionChips, questionInputs, hasSecret, perQuestion, busyAction};
    for (const q of qs) {
      const qID = q.id || "q1";
      body.append(node("p", q.question || item.summary || "", "worker-meta-line"));
      if (Array.isArray(q.options) && q.options.length) {
        addQuestionOptions(body, q, qID, draft, controls);
      }
      if (perQuestion) {
        const input = addQuestionInput(body, q, qID, draft, controls, () => submitAns());
        if (!focusTarget) focusTarget = input;
      }
    }

    if (perQuestion) {
      if (hasSecret) {
        renderedSecretReqID = item.request_id;
        secretHeadEl = headEl;
      }
      submitAns = () => {
        if (isGuarded() || getBusyAction?.()) return;
        const secretValues = new Map();
        for (const [qID, input] of secretInputs.entries()) {
          secretValues.set(qID, input.value || "");
        }
        const collected = collectAnswers({item, draft, secretSelected, secretValues});
        const validation = validateAnswers(item, collected);
        if (!validation.valid) {
          const missing = validation.missingQuestionID;
          const firstChip = questionChips.values().next().value?.[0];
          const target = (missing && (
            secretInputs.get(missing)
            || questionInputs.get(missing)
            || questionChips.get(missing)?.[0]
          )) || focusTarget || firstChip;
          target?.focus?.();
          return;
        }
        if (hasSecret) clearSecretState();
        void onDecide({request_id: item.request_id, decision: "answer", answers: collected.answers});
      };
    } else {
      submitAns = addTextarea(body, item, draft, qs.length === 1 ? qs[0] : null, controls);
    }

    const actions = node("div", null, "workers-int-actions");
    const bSend = node("button", t("common.worker_action.send_answer"));
    bSend.type = "button";
    bSend.disabled = actionDisabled;
    bSend.addEventListener("click", submitAns);
    const bCancel = node("button", t("common.worker_action.cancel_turn"), "danger");
    bCancel.type = "button";
    bCancel.disabled = actionDisabled;
    bCancel.addEventListener("click", () => {
      clearSecretState();
      void onDecide({request_id: item.request_id, decision: "cancel_turn"});
    });
    if (hasSecret) {
      secretActionButtons.push(bSend, bCancel);
    }
    actions.append(bSend, bCancel);
    interactionsEl.append(actions);
  }

  return {
    closeState: () => ({
      dirty: [...interactionDrafts.values()].some(hasAnswer),
      sensitive: hasSecretDraft(),
    }),
    setItems,
    setVisible,
    hasItems,
    isGuarded,
    render,
    invalidateLocale,
    stop,
  };
}
