import {webview2Bridge} from './webview2-bridge.mjs';
import {applyI18n, setLocale, t} from './i18n.mjs';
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
} from '../../../web/sharedassets/worker-interaction-model.mjs';

const RESIZE_FALLBACK_MS = 120;
const RISK_LABEL_KEYS = {
  critical: 'common.worker_action.risk_critical',
  outside: 'common.worker_action.risk_outside',
  unknown: 'common.worker_action.risk_unknown_scope',
  workspace: 'common.worker_action.risk_workspace',
};

export function workerActionView({
  bridge,
  document,
  frame = requestAnimationFrame,
  cancelFrame = frame === globalThis.requestAnimationFrame ? globalThis.cancelAnimationFrame : undefined,
  now = () => Date.now(),
  schedule = setTimeout,
  cancelSchedule = clearTimeout,
  window: win = globalThis.window,
}) {
  const byID = id => document.getElementById(id);
  const root = document.documentElement;
  const main = byID('action-root');
  const collapsedBox = byID('action-collapsed');
  const cardBox = byID('action-card');
  const answerInput = byID('action-answer-input');
  const cleanup = [];
  const listen = (target, event, callback) => {
    if (!target?.addEventListener) return;
    target.addEventListener(event, callback);
    cleanup.push(() => target.removeEventListener?.(event, callback));
  };

  let epoch = '';
  let items = [];
  let activeRequestID = '';
  let collapsed = false;
  let cmdExpanded = false;
  let composing = false;
  let submittingID = '';
  let renderSeq = 0;
  let frameID = null;
  let lastLayout = 0;
  let lastReportedHeight = 0;
  let guardUntil = 0;
  let guardTimer = null;
  let resizing = false;
  let resizeTimer = null;
  let disposed = false;
  const drafts = new Map(); // request_id -> { text, answers: { [qID]: string }, selected: { [qID]: Set<string> } } (never stores secret values or secret option selections)
  const secretInputs = new Map(); // question_id -> HTMLInputElement (type=password)
  const secretSelected = new Map(); // question_id -> Set<string> (current secret card only)
  const questionInputs = new Map(); // question_id -> HTMLInputElement (type=text)
  const questionChips = new Map(); // question_id -> HTMLButtonElement[]
  let firstInputFocusTarget = null;
  let secretRenderedReqID = '';

  const post = (kind, fields = {}) => { if (!disposed) bridge.send({version: 1, kind, generation: epoch, ...fields}); };

  function clearSecretInputs() {
    for (const input of secretInputs.values()) {
      input.value = '';
    }
    secretInputs.clear();
    secretSelected.clear();
    secretRenderedReqID = '';
  }

  function clearRenderedQuestionControls() {
    questionInputs.clear();
    questionChips.clear();
    firstInputFocusTarget = null;
  }

  function isActionGuarded() {
    return isInteractionGuarded(now(), guardUntil);
  }

  function clearSwitchGuard() {
    if (guardTimer !== null) {
      cancelSchedule(guardTimer);
      guardTimer = null;
    }
    guardUntil = 0;
  }

  function armSwitchGuard() {
    clearSwitchGuard();
    guardUntil = now() + INTERACTION_SWITCH_GUARD_MS;
    guardTimer = schedule(() => {
      guardTimer = null;
      if (!disposed && items.length) paint();
    }, INTERACTION_SWITCH_GUARD_MS);
  }

  function finishResizeMask() {
    if (resizeTimer !== null) {
      cancelSchedule(resizeTimer);
      resizeTimer = null;
    }
    if (!resizing) return;
    resizing = false;
    main.classList.toggle('resizing', false);
  }

  function beginResizeMask() {
    resizing = true;
    main.classList.toggle('resizing', true);
    if (resizeTimer !== null) cancelSchedule(resizeTimer);
    resizeTimer = schedule(() => {
      resizeTimer = null;
      finishResizeMask();
    }, RESIZE_FALLBACK_MS);
  }

  function currentItem() {
    if (!items.length) return null;
    const found = items.find(it => it.request_id === activeRequestID);
    if (found) return found;
    activeRequestID = items[0].request_id;
    return items[0];
  }

  function currentIndex() {
    const cur = currentItem();
    if (!cur) return -1;
    return items.findIndex(it => it.request_id === cur.request_id);
  }

  function getDraft(reqID) {
    if (!drafts.has(reqID)) {
      drafts.set(reqID, {text: '', answers: {}, selected: {}});
    }
    return drafts.get(reqID);
  }

  function reportHeight() {
    if (disposed) return;
    const seq = ++renderSeq;
    if (frameID != null) {
      cancelFrame?.(frameID);
      frameID = null;
    }
    frameID = frame(() => {
      if (disposed || seq !== renderSeq) return;
      frameID = frame(() => {
        frameID = null;
        if (disposed || seq !== renderSeq || !items.length) return;
        const activeBox = collapsed ? collapsedBox : cardBox;
        const boxH = activeBox ? Math.ceil(activeBox.scrollHeight || activeBox.getBoundingClientRect().height || 0) : 0;
        const mainH = Math.ceil(Math.max(main.scrollHeight || 0, main.getBoundingClientRect().height || 0));
        const h = Math.max(mainH, boxH > 0 ? boxH + 2 : 0);
        if (h > 0) {
          const unchanged = h === lastReportedHeight;
          lastReportedHeight = h;
          post('rendered', {layout: lastLayout, height: h});
          if (unchanged && resizing) frame(() => { if (!disposed) finishResizeMask(); });
        }
      });
    });
  }

  function paint() {
    if (disposed || !items.length) return;
    const item = currentItem();
    const idx = currentIndex();
    const approvalCount = items.filter(it => it.kind === 'approval').length;
    const inputCount = items.length - approvalCount;

    collapsedBox.hidden = !collapsed;
    cardBox.hidden = collapsed;
    if (collapsed) {
      byID('action-collapsed-text').textContent = t('common.worker_action.collapsed_summary', {count: items.length});
      reportHeight();
      return;
    }

    const badge = byID('action-kind-badge');
    badge.dataset.kind = item.kind;
    badge.textContent = t(item.kind === 'approval' ? 'common.worker_action.badge_approval' : 'common.worker_action.badge_input');

    const alias = item.worker_alias || item.worker_id || '';
    byID('action-source').textContent = alias ? `${alias} · ${item.harness_id}` : item.harness_id;

    const pager = byID('action-pager');
    pager.hidden = items.length <= 1;
    byID('action-counter').textContent = `${idx + 1} / ${items.length}`;

    const qSum = byID('action-queue-summary');
    if (items.length > 1) {
      qSum.hidden = false;
      qSum.textContent = t('common.worker_action.queue_breakdown', {approvals: approvalCount, inputs: inputCount});
    } else {
      qSum.hidden = true;
    }

    const isApproval = item.kind === 'approval';
    byID('action-approval-body').hidden = !isApproval;
    byID('action-input-body').hidden = isApproval;
    const busy = submittingID === item.request_id;
    const actionDisabled = busy || isActionGuarded();
    const proj = workspaceFolderName(item.workspace_root);

    if (isApproval) {
      if (secretInputs.size > 0) clearSecretInputs();
      clearRenderedQuestionControls();
      const toolPill = byID('action-tool-pill');
      toolPill.textContent = item.tool_name || 'action';
      const riskPill = byID('action-risk-pill');
      const risk = classifyInteractionRisk(item);
      riskPill.dataset.risk = risk.riskLevel;
      riskPill.textContent = t(RISK_LABEL_KEYS[risk.tier]);
      byID('action-project').textContent = proj;
      const summaryEl = byID('action-summary');
      const summaryText = distinctApprovalSummary(item);
      summaryEl.textContent = summaryText;
      summaryEl.hidden = !summaryText;

      const cmdWrap = byID('action-cmd-wrap');
      const cmdPre = byID('action-cmd');
      const cmdToggle = byID('action-cmd-toggle');
      if (item.command) {
        cmdWrap.hidden = false;
        cmdPre.textContent = item.command;
        cmdPre.classList.toggle('expanded', cmdExpanded);
        const longCmd = shouldWrapCommand(item.command);
        cmdToggle.hidden = !longCmd;
        cmdToggle.textContent = t(cmdExpanded ? 'common.worker_action.cmd_collapse' : 'common.worker_action.cmd_expand');
      } else {
        cmdWrap.hidden = true;
      }

      const truncated = Boolean(item.details_truncated);
      const pathsEl = byID('action-paths');
      const detailLines = formatApprovalDetails(item, t);
      if (truncated) detailLines.push(t('common.worker_action.details_truncated'));
      if (detailLines.length) {
        pathsEl.hidden = false;
        pathsEl.textContent = detailLines.join('\n');
      } else {
        pathsEl.hidden = true;
      }

      const reasonEl = byID('action-reason');
      if (item.reason && item.reason !== summaryText && item.reason !== item.command) {
        reasonEl.hidden = false;
        reasonEl.textContent = item.reason;
      } else {
        reasonEl.hidden = true;
      }

      byID('btn-allow-once').disabled = actionDisabled || truncated;
      const allowSessBtn = byID('btn-allow-session');
      allowSessBtn.hidden = !risk.allowSession || truncated;
      allowSessBtn.disabled = actionDisabled || truncated;
      byID('btn-deny').disabled = actionDisabled;
      byID('btn-cancel-approval').disabled = actionDisabled;
    } else {
      byID('action-input-project').textContent = proj;
      const noteEl = byID('action-input-note');
      if (noteEl) {
        if (item.escalation_note) {
          noteEl.hidden = false;
          noteEl.textContent = t('common.worker_action.escalation_note', {note: item.escalation_note});
        } else {
          noteEl.hidden = true;
        }
      }
      const draft = getDraft(item.request_id);
      const qWrap = byID('action-questions');
      const qs = interactionQuestions(item);
      const hasSecret = hasSecretQuestions(qs);
      const perQuestion = isPerQuestionMode(qs);
      if (shouldPreserveSecretInputs({
        item,
        renderedRequestID: secretRenderedReqID,
        hasLiveDom: secretInputs.size > 0,
      })) {
        const placeholder = t('common.worker_action.answer_placeholder');
        for (const input of secretInputs.values()) {
          input.disabled = busy;
          input.placeholder = placeholder;
        }
        for (const input of questionInputs.values()) {
          input.disabled = busy;
          input.placeholder = placeholder;
        }
        for (const chips of questionChips.values()) {
          for (const chip of chips) chip.disabled = busy;
        }
        answerInput.hidden = true;
        answerInput.value = '';
      } else {
        if (secretInputs.size > 0) clearSecretInputs();
        clearRenderedQuestionControls();
        qWrap.replaceChildren();
        for (const q of qs) {
          const qID = q.id || 'q1';
          const qBox = document.createElement('div');
          qBox.className = 'action-q-item';
          const qText = document.createElement('div');
          qText.className = 'action-q-text';
          qText.textContent = q.question || item.summary || '';
          qBox.appendChild(qText);
          let optWrap = null;
          if (q.options && q.options.length) {
            optWrap = document.createElement('div');
            optWrap.className = 'action-q-opts';
            const chips = [];
            let sel;
            if (q.is_secret) {
              if (!secretSelected.has(qID)) secretSelected.set(qID, new Set());
              sel = secretSelected.get(qID);
            } else {
              if (!draft.selected[qID]) draft.selected[qID] = new Set();
              sel = draft.selected[qID];
            }
            for (const opt of q.options) {
              const chip = document.createElement('button');
              chip.type = 'button';
              chip.className = 'action-opt-chip';
              chip.textContent = opt.description ? `${opt.label} — ${opt.description}` : opt.label;
              const active = sel.has(opt.label);
              chip.setAttribute('aria-pressed', active ? 'true' : 'false');
              chip.disabled = busy;
              chip.addEventListener('click', () => {
                if (q.multi_select) {
                  if (sel.has(opt.label)) sel.delete(opt.label);
                  else sel.add(opt.label);
                } else {
                  const had = sel.has(opt.label);
                  sel.clear();
                  if (!had) {
                    sel.add(opt.label);
                    if (!q.is_secret) {
                      draft.answers[qID] = '';
                      const qi = questionInputs.get(qID);
                      if (qi) qi.value = '';
                      if (!perQuestion) {
                        draft.text = '';
                        answerInput.value = '';
                      }
                    }
                  }
                }
                if (hasSecret) {
                  for (const child of optWrap.children) {
                    const label = child.dataset?.optionLabel;
                    if (label !== undefined) {
                      child.setAttribute('aria-pressed', sel.has(label) ? 'true' : 'false');
                    }
                  }
                } else {
                  paint();
                }
              });
              chip.dataset.optionLabel = opt.label;
              chips.push(chip);
              optWrap.appendChild(chip);
            }
            questionChips.set(qID, chips);
            qBox.appendChild(optWrap);
          }
          if (perQuestion) {
            if (q.is_secret) {
              const secInput = document.createElement('input');
              secInput.type = 'password';
              secInput.className = 'action-secret-input';
              secInput.autocomplete = 'new-password';
              secInput.spellcheck = false;
              secInput.placeholder = t('common.worker_action.answer_placeholder');
              secInput.dataset.questionId = qID;
              secInput.disabled = busy;
              secInput.addEventListener('keydown', event => {
                if (event.key === 'Enter' && !event.isComposing) {
                  event.preventDefault();
                  submitAnswer();
                }
              });
              secretInputs.set(qID, secInput);
              if (!firstInputFocusTarget) firstInputFocusTarget = secInput;
              qBox.appendChild(secInput);
            } else if (!q.options || !q.options.length || q.is_other) {
              const txtInput = document.createElement('input');
              txtInput.type = 'text';
              txtInput.className = 'action-secret-input';
              txtInput.placeholder = t('common.worker_action.answer_placeholder');
              txtInput.dataset.questionId = qID;
              txtInput.value = draft.answers[qID] || '';
              txtInput.disabled = busy;
              let composing = false;
              const syncSingleChoice = () => {
                draft.answers[qID] = txtInput.value;
                if (!q.multi_select && txtInput.value.trim() && draft.selected[qID]?.size) {
                  draft.selected[qID].clear();
                  if (optWrap) {
                    for (const child of optWrap.children) {
                      if (child.dataset?.optionLabel !== undefined) {
                        child.setAttribute('aria-pressed', 'false');
                      }
                    }
                  }
                }
              };
              txtInput.addEventListener('compositionstart', () => { composing = true; });
              txtInput.addEventListener('compositionend', () => { composing = false; syncSingleChoice(); });
              txtInput.addEventListener('input', syncSingleChoice);
              txtInput.addEventListener('keydown', event => {
                if (event.key === 'Enter' && !composing && !event.isComposing) {
                  event.preventDefault();
                  submitAnswer();
                }
              });
              questionInputs.set(qID, txtInput);
              if (!firstInputFocusTarget) firstInputFocusTarget = txtInput;
              qBox.appendChild(txtInput);
            }
          }
          qWrap.appendChild(qBox);
        }
        if (perQuestion) {
          if (hasSecret) secretRenderedReqID = item.request_id;
          answerInput.hidden = true;
          answerInput.value = '';
        } else {
          answerInput.hidden = false;
          if (answerInput.value !== draft.text) {
            answerInput.value = draft.text;
          }
          answerInput.disabled = busy;
        }
      }
      byID('btn-send-answer').disabled = actionDisabled;
      byID('btn-cancel-input').disabled = actionDisabled;
    }

    reportHeight();
  }

  function submitApproval(decision) {
    const item = currentItem();
    if (!item || submittingID === item.request_id || isActionGuarded()) return;
    if (item.details_truncated && (decision === 'allow_once' || decision === 'allow_session')) return;
    clearSecretInputs();
    submittingID = item.request_id;
    paint();
    post('decide', {request_id: item.request_id, decision});
  }

  function submitAnswer() {
    const item = currentItem();
    if (!item || submittingID === item.request_id || isActionGuarded()) return;
    const draft = getDraft(item.request_id);
    const qs = interactionQuestions(item);
    const hasSecret = hasSecretQuestions(qs);
    const secretValues = new Map();
    for (const [qID, input] of secretInputs.entries()) {
      secretValues.set(qID, input.value || '');
    }
    const collected = collectAnswers({item, draft, secretSelected, secretValues});
    const validation = validateAnswers(item, collected);
    if (!validation.valid) {
      if (collected.perQuestion) {
        const missing = validation.missingQuestionID;
        const firstChip = questionChips.values().next().value?.[0];
        const target = (missing && (
          secretInputs.get(missing)
          || questionInputs.get(missing)
          || questionChips.get(missing)?.[0]
        )) || firstInputFocusTarget || firstChip;
        target?.focus?.();
      } else {
        answerInput.focus?.();
      }
      return;
    }
    if (collected.perQuestion && hasSecret) clearSecretInputs();
    submittingID = item.request_id;
    paint();
    post('decide', {
      request_id: item.request_id,
      decision: 'answer',
      text: collected.text,
      answers: collected.answers,
    });
  }

  listen(byID('action-collapse-btn'), 'click', () => {
    collapsed = true;
    beginResizeMask();
    paint();
  });
  listen(byID('action-expand-btn'), 'click', () => {
    collapsed = false;
    beginResizeMask();
    paint();
  });
  listen(byID('action-prev'), 'click', () => {
    if (items.length <= 1) return;
    clearSecretInputs();
    const idx = (currentIndex() - 1 + items.length) % items.length;
    activeRequestID = items[idx].request_id;
    cmdExpanded = false;
    beginResizeMask();
    paint();
  });
  listen(byID('action-next'), 'click', () => {
    if (items.length <= 1) return;
    clearSecretInputs();
    const idx = (currentIndex() + 1) % items.length;
    activeRequestID = items[idx].request_id;
    cmdExpanded = false;
    beginResizeMask();
    paint();
  });
  listen(byID('action-cmd-toggle'), 'click', () => {
    cmdExpanded = !cmdExpanded;
    beginResizeMask();
    paint();
  });

  listen(byID('btn-allow-once'), 'click', () => submitApproval('allow_once'));
  listen(byID('btn-allow-session'), 'click', () => submitApproval('allow_session'));
  listen(byID('btn-deny'), 'click', () => submitApproval('deny'));
  listen(byID('btn-cancel-approval'), 'click', () => submitApproval('cancel_turn'));
  listen(byID('btn-send-answer'), 'click', submitAnswer);
  listen(byID('btn-cancel-input'), 'click', () => submitApproval('cancel_turn'));

  const syncAnswerInput = () => {
    const item = currentItem();
    if (!item) return;
    const draft = getDraft(item.request_id);
    draft.text = answerInput.value;
    const qs = interactionQuestions(item);
    if (qs.length === 1 && !qs[0].multi_select && answerInput.value.trim()) {
      const qID = qs[0].id || 'q1';
      if (draft.selected[qID]?.size) {
        draft.selected[qID].clear();
        paint();
      }
    }
  };
  listen(answerInput, 'compositionstart', () => { composing = true; });
  listen(answerInput, 'compositionend', () => {
    composing = false;
    syncAnswerInput();
  });
  listen(answerInput, 'input', syncAnswerInput);
  listen(answerInput, 'keydown', event => {
    if (event.key === 'Enter' && !event.shiftKey && !composing && !event.isComposing) {
      event.preventDefault();
      submitAnswer();
    }
  });

  const unsubscribe = bridge.subscribe(message => {
    if (disposed) return;
    if (message.kind === 'init') {
      epoch = message.generation;
      root.dataset.theme = message.theme;
      setLocale(message.locale);
      applyI18n(document);
      post('initialized');
    } else if (message.kind === 'worker_actions') {
      const prevActiveID = activeRequestID;
      const wasResizing = resizing;
      lastLayout = message.layout || 0;
      items = Array.isArray(message.items) ? message.items : [];
      const liveIDs = new Set(items.map(it => it.request_id));
      for (const k of drafts.keys()) {
        if (!liveIDs.has(k)) drafts.delete(k);
      }
      if (!liveIDs.has(submittingID)) submittingID = '';
      if (!liveIDs.has(activeRequestID)) {
        clearSecretInputs();
        clearRenderedQuestionControls();
        activeRequestID = items.length ? items[0].request_id : '';
        cmdExpanded = false;
      }
      if (!items.length) {
        clearSecretInputs();
        clearRenderedQuestionControls();
        collapsed = false;
        lastReportedHeight = 0;
        clearSwitchGuard();
        finishResizeMask();
      } else if (shouldArmSwitchGuard(prevActiveID, activeRequestID, liveIDs)) {
        armSwitchGuard();
        if (!wasResizing) beginResizeMask();
      }
      root.dataset.theme = message.theme;
      setLocale(message.locale);
      applyI18n(document);
      paint();
      if (wasResizing && items.length) {
        frame(() => { if (!disposed) finishResizeMask(); });
      }
    } else if (message.kind === 'resized') {
      if (resizing) frame(() => { if (!disposed) finishResizeMask(); });
    } else if (message.kind === 'theme') {
      root.dataset.theme = message.theme;
    } else if (message.kind === 'locale') {
      setLocale(message.locale);
      applyI18n(document);
      paint();
    }
  });

  function dispose() {
    if (disposed) return;
    disposed = true;
    renderSeq++;
    if (frameID != null) {
      cancelFrame?.(frameID);
      frameID = null;
    }
    clearSwitchGuard();
    finishResizeMask();
    clearSecretInputs();
    clearRenderedQuestionControls();
    drafts.clear();
    items = [];
    activeRequestID = '';
    submittingID = '';
    unsubscribe?.();
    for (const remove of cleanup) remove();
    cleanup.length = 0;
  }

  listen(win, 'pagehide', dispose);
  post('ready');
  return {dispose};
}

if (globalThis.window?.chrome?.webview) workerActionView({bridge: webview2Bridge(), document});
