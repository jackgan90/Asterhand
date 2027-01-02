import test from 'node:test';
import assert from 'node:assert/strict';

import {
  COMMAND_WRAP_THRESHOLD,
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
} from '../web/sharedassets/worker-interaction-model.mjs';
import {createWorkersInteractionsController} from '../web/workers-interactions.mjs';
import {workerActionView} from '../internal/quickinput/assets/worker-action.mjs';

function makeTrackableElement(id = '', tag = 'div', focusLog = []) {
  const listeners = new Map();
  const attrs = new Map();
  const classes = new Set();
  const el = {
    id,
    tagName: tag.toUpperCase(),
    className: '',
    textContent: '',
    value: '',
    hidden: false,
    disabled: false,
    type: '',
    placeholder: '',
    autocomplete: '',
    spellcheck: true,
    dataset: {},
    children: [],
    classList: {
      toggle(name, on) { if (on) classes.add(name); else classes.delete(name); },
      contains(name) { return classes.has(name); },
    },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? null; },
    addEventListener(ev, fn) {
      if (!listeners.has(ev)) listeners.set(ev, []);
      listeners.get(ev).push(fn);
    },
    dispatch(ev, payload = {}) {
      for (const fn of (listeners.get(ev) || [])) fn(payload);
    },
    click() {
      this.dispatch('click', {target: this});
    },
    append(...nodes) {
      for (const n of nodes) {
        if (typeof n === 'string') this.textContent += n;
        else if (n) this.children.push(n);
      }
    },
    appendChild(child) {
      this.children.push(child);
      return child;
    },
    replaceChildren(...kids) {
      this.children = [];
      this.append(...kids);
    },
    querySelectorAll(selector) {
      const cls = selector.startsWith('.') ? selector.slice(1) : '';
      const tagName = cls ? '' : selector.toUpperCase();
      const out = [];
      const walk = node => {
        for (const c of node.children) {
          if (cls && (c.className || '').split(/\s+/).includes(cls)) out.push(c);
          else if (tagName && c.tagName === tagName) out.push(c);
          walk(c);
        }
      };
      walk(this);
      return out;
    },
    focus() {
      focusLog.push(this);
    },
    scrollHeight: 0,
    getBoundingClientRect() { return {height: el.hidden ? 0 : 280}; },
  };
  return el;
}

function makeDesktopDoc(focusLog) {
  const ids = [
    'action-root', 'action-collapsed', 'action-collapsed-text', 'action-expand-btn',
    'action-card', 'action-kind-badge', 'action-source', 'action-pager', 'action-prev',
    'action-counter', 'action-next', 'action-collapse-btn', 'action-queue-summary',
    'action-approval-body', 'action-tool-pill', 'action-risk-pill', 'action-project',
    'action-summary', 'action-cmd-wrap', 'action-cmd', 'action-cmd-toggle', 'action-paths',
    'action-reason', 'btn-allow-once', 'btn-allow-session', 'btn-deny', 'btn-cancel-approval',
    'action-input-body', 'action-input-project', 'action-input-note', 'action-questions', 'action-answer-input',
    'btn-send-answer', 'btn-cancel-input',
  ];
  const map = new Map(ids.map(id => [id, makeTrackableElement(id, 'div', focusLog)]));
  return {
    documentElement: makeTrackableElement('html', 'html', focusLog),
    getElementById(id) { return map.get(id); },
    createElement(tag) { return makeTrackableElement('', tag, focusLog); },
    querySelectorAll() { return []; },
  };
}

test('worker-interaction-model pure helpers enforce shared thresholds, risk facts, and secret rules', () => {
  assert.equal(INTERACTION_SWITCH_GUARD_MS, 400);
  assert.equal(COMMAND_WRAP_THRESHOLD, 140);
  assert.equal(isInteractionGuarded(1000, 1400), true);
  assert.equal(isInteractionGuarded(1400, 1400), false);
  assert.equal(shouldArmSwitchGuard('r1', 'r2', new Set(['r2'])), true);
  assert.equal(shouldArmSwitchGuard('r1', 'r2', new Set(['r1', 'r2'])), false);
  assert.equal(shouldArmSwitchGuard('r1', 'r1', new Set(['r1'])), false);

  assert.equal(shouldWrapCommand('a'.repeat(140)), false);
  assert.equal(shouldWrapCommand('a'.repeat(141)), true);
  assert.equal(shouldWrapCommand('line1\nline2'), true);

  assert.deepEqual(
    classifyInteractionRisk({hard_redline: true, outside_workspace: true, allow_session_ok: true, risk_level: 'low'}),
    {tier: 'critical', riskLevel: 'critical', hardRedline: true, outsideWorkspace: true, scopeIncomplete: false, allowSession: false},
  );
  assert.deepEqual(
    classifyInteractionRisk({hard_redline: false, outside_workspace: true, allow_session_ok: true}),
    {tier: 'outside', riskLevel: 'high', hardRedline: false, outsideWorkspace: true, scopeIncomplete: false, allowSession: true},
  );
  assert.deepEqual(
    classifyInteractionRisk({hard_redline: false, outside_workspace: false, scope_incomplete: true, allow_session_ok: true}),
    {tier: 'unknown', riskLevel: 'high', hardRedline: false, outsideWorkspace: false, scopeIncomplete: true, allowSession: false},
  );
  assert.deepEqual(
    classifyInteractionRisk({hard_redline: false, outside_workspace: false, allow_session_ok: true, risk_level: 'low'}),
    {tier: 'workspace', riskLevel: 'low', hardRedline: false, outsideWorkspace: false, scopeIncomplete: false, allowSession: true},
  );
  assert.deepEqual(
    formatApprovalDetails(
      {workdir: 'F:\\proj', write_paths: ['F:\\out'], read_paths: ['F:\\docs'], network_requested: true, network_target: 'https://api.github.com', scope_incomplete: true},
      (key, args = {}) => `${key}:${Object.values(args).join('|')}`,
    ),
    [
      'common.worker_action.workdir:F:\\proj',
      'common.worker_action.write_paths:F:\\out',
      'common.worker_action.read_paths:F:\\docs',
      'common.worker_action.network_requested_target:https://api.github.com',
      'common.worker_action.scope_incomplete:',
    ],
  );
  const longCmd = '"C:\\Program Files\\PowerShell\\7\\pwsh.exe" -Command "Set-Content -LiteralPath \'F:\\outside\\x.txt\' -Value \'OK\'"';
  assert.equal(distinctApprovalSummary({summary: longCmd, command: longCmd}), '');
  assert.equal(distinctApprovalSummary({summary: longCmd.slice(0, 60) + ' ...', command: longCmd}), '');
  assert.equal(distinctApprovalSummary({summary: longCmd.slice(0, 60) + '…', command: longCmd}), '');
  assert.equal(distinctApprovalSummary({tool_name: 'Bash', summary: `Bash: node -e "console.log('CC-PANEL-B2')"`, command: `node -e "console.log('CC-PANEL-B2')"`}), '');
  assert.equal(distinctApprovalSummary({tool_name: 'Bash', summary: 'Bash: ' + longCmd.slice(0, 60) + '...', command: longCmd}), '');
  assert.equal(distinctApprovalSummary({tool_name: 'execute', summary: 'pwsh: git status', command: 'git status'}), '');
  assert.equal(distinctApprovalSummary({tool_name: 'run_command', summary: 'run_command: npm test', command: 'npm test'}), '');
  assert.equal(distinctApprovalSummary({tool_name: 'Bash', summary: 'Build release: npm run build', command: 'npm run build'}), 'Build release: npm run build');
  assert.equal(distinctApprovalSummary({tool_name: 'Bash', summary: 'Bash: ...', command: 'git status'}), 'Bash: ...');
  assert.equal(distinctApprovalSummary({summary: 'Run shutdown', command: 'shutdown /s /t 0'}), 'Run shutdown');
  assert.equal(distinctApprovalSummary({summary: 'Grant permissions', command: ''}), 'Grant permissions');
  assert.equal(distinctApprovalSummary({summary: '...', command: 'git status'}), '...');

  assert.equal(workspaceFolderName('F:\\proj\\minidb\\'), 'minidb');
  assert.equal(workspaceFolderName('/home/dev/asterhand/'), 'asterhand');
  assert.equal(workspaceFolderName(''), '');

  const secretItem = {
    request_id: 'req-sec',
    kind: 'input',
    questions: [{id: 'tok', question: 'Token', is_secret: true}],
  };
  assert.equal(hasSecretQuestions(interactionQuestions(secretItem)), true);
  assert.equal(isPerQuestionMode(interactionQuestions(secretItem)), true);
  assert.equal(shouldPreserveSecretInputs({item: secretItem, renderedRequestID: 'req-sec'}), true);
  assert.equal(shouldPreserveSecretInputs({item: secretItem, renderedRequestID: 'req-other'}), false);
  assert.equal(shouldPreserveSecretInputs({item: secretItem, renderedRequestID: 'req-sec', hasLiveDom: false}), false);
  assert.equal(shouldPreserveSecretInputs({item: secretItem, renderedRequestID: 'req-sec', localeChanged: true}), false);
  assert.equal(shouldPreserveSecretInputs({item: {...secretItem, kind: 'approval'}, renderedRequestID: 'req-sec'}), false);

  // Secret questions never read from ordinary drafts even if a stale draft entry exists.
  const collected = collectAnswers({
    item: secretItem,
    draft: {text: 'leaked', answers: {tok: 'leaked-draft'}, selected: {tok: new Set(['LeakedOpt'])}},
    secretSelected: new Map(),
    secretValues: new Map([['tok', 'real-secret']]),
  });
  assert.deepEqual(collected, {perQuestion: true, text: '', answers: {tok: ['real-secret']}, hasAnswer: true});
  assert.deepEqual(validateAnswers(secretItem, collected), {valid: true, reason: '', missingQuestionID: ''});

  // Single-question multi_select with is_other merges custom free text into answers[qID] uniformly.
  const singleMultiOther = {
    request_id: 'req-multi-other',
    kind: 'input',
    questions: [{id: 'q1', question: 'Checks', multi_select: true, is_other: true, options: [{label: 'output'}]}],
  };
  const multiCollected = collectAnswers({
    item: singleMultiOther,
    draft: {text: '  memory  ', selected: {q1: new Set(['output'])}, answers: {q1: '  memory  '}},
  });
  assert.deepEqual(multiCollected, {perQuestion: false, text: '', answers: {q1: ['output', 'memory']}, hasAnswer: true});
  assert.deepEqual(validateAnswers(singleMultiOther, multiCollected), {valid: true, reason: '', missingQuestionID: ''});
});

test('Web and Desktop worker Q&A enforce identical required validation, focus targets, answer payloads, and secret isolation', () => {
  const prevDoc = globalThis.document;
  const webFocusLog = [];
  const desktopFocusLog = [];

  try {
    globalThis.document = {
      documentElement: makeTrackableElement('html', 'html', webFocusLog),
      createElement: tag => makeTrackableElement('', tag, webFocusLog),
    };

    const mixedCard = {
      request_id: 'wir_mixed_1',
      kind: 'input',
      worker_id: 'w1',
      worker_alias: 'codex-1',
      harness_id: 'codex',
      workspace_root: 'F:\\repo\\demo',
      summary: 'Configure release target',
      explicit_required: true,
      questions: [
        {id: 'env', question: 'Target environment', is_other: true, required: true, options: [{label: 'staging'}, {label: 'prod'}]},
        {id: 'api_token', question: 'Deploy token', is_secret: true, required: true},
        {id: 'notes', question: 'Optional notes', is_other: true, required: false},
      ],
      visible_to_human: true,
    };
    const siblingCard = {
      request_id: 'wir_other_2',
      kind: 'input',
      worker_id: 'w2',
      worker_alias: 'claude-2',
      harness_id: 'claude-code',
      workspace_root: 'F:\\repo\\demo',
      summary: 'Confirm branch',
      questions: [{id: 'branch', question: 'Branch name'}],
      visible_to_human: true,
    };

    // Mount Web controller.
    const webInteractionsEl = makeTrackableElement('workers-interactions', 'section', webFocusLog);
    const webDecides = [];
    const webCtrl = createWorkersInteractionsController({
      interactionsEl: webInteractionsEl,
      dialog: {open: true},
      getBusyAction: () => false,
      onDecide: payload => webDecides.push(payload),
    });
    webCtrl.setItems([mixedCard]);
    webCtrl.render(true);

    // Mount Desktop view.
    const desktopDoc = makeDesktopDoc(desktopFocusLog);
    const desktopSent = [];
    let desktopMessage = null;
    workerActionView({
      bridge: {
        send: msg => desktopSent.push(msg),
        subscribe: fn => { desktopMessage = fn; },
      },
      document: desktopDoc,
      frame: fn => fn(),
    });
    desktopMessage({kind: 'init', generation: 'g1', theme: 'star', locale: 'en-US'});
    desktopMessage({kind: 'worker_actions', items: [mixedCard], layout: 1, theme: 'star', locale: 'en-US'});

    const findInputByQuestion = (root, qID) => root.querySelectorAll('input').find(el => el.dataset.questionId === qID);
    const webEnvInput = findInputByQuestion(webInteractionsEl, 'env');
    const webTokenInput = findInputByQuestion(webInteractionsEl, 'api_token');
    const desktopQWrap = desktopDoc.getElementById('action-questions');
    const desktopEnvInput = findInputByQuestion(desktopQWrap, 'env');
    const desktopTokenInput = findInputByQuestion(desktopQWrap, 'api_token');

    assert.ok(webEnvInput && webTokenInput, 'Web should render ordinary and secret inputs');
    assert.ok(desktopEnvInput && desktopTokenInput, 'Desktop should render ordinary and secret inputs');
    assert.equal(webTokenInput.type, 'password');
    assert.equal(desktopTokenInput.type, 'password');

    // 1. Submit with all empty -> neither submits, BOTH focus ordinary required input `env`.
    const webSendBtn = () => webInteractionsEl.querySelectorAll('.workers-int-actions').at(-1).querySelectorAll('button')[0];
    webSendBtn().click();
    desktopDoc.getElementById('btn-send-answer').dispatch('click');
    assert.equal(webDecides.length, 0);
    assert.equal(desktopSent.filter(m => m.kind === 'decide').length, 0);
    assert.equal(webFocusLog.at(-1), webEnvInput, 'Web must focus missing ordinary required input');
    assert.equal(desktopFocusLog.at(-1), desktopEnvInput, 'Desktop must focus missing ordinary required input');

    // 2. Fill ordinary required `env`, leave secret required `api_token` empty -> neither submits, BOTH focus secret input.
    webEnvInput.value = '  eu-west-1  ';
    webEnvInput.dispatch('input', {target: webEnvInput});
    desktopEnvInput.value = '  eu-west-1  ';
    desktopEnvInput.dispatch('input', {target: desktopEnvInput});

    webSendBtn().click();
    desktopDoc.getElementById('btn-send-answer').dispatch('click');
    assert.equal(webDecides.length, 0);
    assert.equal(desktopSent.filter(m => m.kind === 'decide').length, 0);
    assert.equal(webFocusLog.at(-1), webTokenInput, 'Web must focus missing secret required input');
    assert.equal(desktopFocusLog.at(-1), desktopTokenInput, 'Desktop must focus missing secret required input');

    // 3. Background queue update adds siblingCard -> BOTH preserve live secret input node & value!
    webTokenInput.value = 'typing-secret';
    desktopTokenInput.value = 'typing-secret';
    webCtrl.setItems([mixedCard, siblingCard]);
    webCtrl.render();
    desktopMessage({kind: 'worker_actions', items: [mixedCard, siblingCard], layout: 2, theme: 'star', locale: 'en-US'});

    assert.equal(findInputByQuestion(webInteractionsEl, 'api_token'), webTokenInput);
    assert.equal(webTokenInput.value, 'typing-secret');
    assert.equal(findInputByQuestion(desktopQWrap, 'api_token'), desktopTokenInput);
    assert.equal(desktopTokenInput.value, 'typing-secret');

    // 4. Switch to siblingCard and back -> ordinary draft `env` survives, secret `api_token` is wiped and never drafted!
    webInteractionsEl.querySelectorAll('.workers-int-pager')[0].querySelectorAll('button')[1].click();
    webInteractionsEl.querySelectorAll('.workers-int-pager')[0].querySelectorAll('button')[0].click();
    desktopDoc.getElementById('action-next').dispatch('click');
    desktopDoc.getElementById('action-prev').dispatch('click');

    assert.equal(webTokenInput.value, '', 'Web must clear old secret input value on card switch');
    assert.equal(desktopTokenInput.value, '', 'Desktop must clear old secret input value on card switch');
    const webEnvAfter = findInputByQuestion(webInteractionsEl, 'env');
    const webTokenAfter = findInputByQuestion(webInteractionsEl, 'api_token');
    const desktopEnvAfter = findInputByQuestion(desktopQWrap, 'env');
    const desktopTokenAfter = findInputByQuestion(desktopQWrap, 'api_token');

    assert.equal(webEnvAfter.value, '  eu-west-1  ', 'Web preserves ordinary draft across switch');
    assert.equal(desktopEnvAfter.value, '  eu-west-1  ', 'Desktop preserves ordinary draft across switch');
    assert.equal(webTokenAfter.value, '', 'Web must never restore secret from draft');
    assert.equal(desktopTokenAfter.value, '', 'Desktop must never restore secret from draft');

    // 5. Fill secret required `api_token` (leaving optional `notes` empty) -> BOTH submit identical answers structure!
    webTokenAfter.value = ' tok-secret-99 ';
    desktopTokenAfter.value = ' tok-secret-99 ';

    webSendBtn().click();
    desktopDoc.getElementById('btn-send-answer').dispatch('click');

    assert.equal(webDecides.length, 1);
    const desktopDecides = desktopSent.filter(m => m.kind === 'decide');
    assert.equal(desktopDecides.length, 1);

    const expectedAnswers = {
      env: ['eu-west-1'],
      api_token: [' tok-secret-99 '],
    };
    assert.deepEqual(webDecides[0].answers, expectedAnswers);
    assert.deepEqual(desktopDecides[0].answers, expectedAnswers);
    assert.deepEqual(webDecides[0].answers, desktopDecides[0].answers);
    assert.equal(webDecides[0].request_id, 'wir_mixed_1');
    assert.equal(desktopDecides[0].request_id, 'wir_mixed_1');
    assert.equal(desktopDecides[0].text, '');
    assert.equal(webTokenAfter.value, '', 'Web wipes secret input after submit');
    assert.equal(desktopTokenAfter.value, '', 'Desktop wipes secret input after submit');

    webCtrl.stop();
  } finally {
    globalThis.document = prevDoc;
  }
});

test('Web and Desktop choice-only multi-select required question focus first chip when missing and submit identical answers', () => {
  const prevDoc = globalThis.document;
  const webFocusLog = [];
  const desktopFocusLog = [];

  try {
    globalThis.document = {
      documentElement: makeTrackableElement('html', 'html', webFocusLog),
      createElement: tag => makeTrackableElement('', tag, webFocusLog),
    };

    const multiChoiceCard = {
      request_id: 'wir_choice_req',
      kind: 'input',
      worker_id: 'w1',
      worker_alias: 'codex-1',
      harness_id: 'codex',
      workspace_root: 'F:\\repo\\demo',
      summary: 'Select checks',
      explicit_required: true,
      questions: [
        {id: 'checks', question: 'Checks to run', multi_select: true, required: true, options: [{label: 'unit'}, {label: 'lint'}]},
        {id: 'reason', question: 'Reason', is_other: true, required: false},
      ],
      visible_to_human: true,
    };

    const webEl = makeTrackableElement('workers-interactions', 'section', webFocusLog);
    const webDecides = [];
    const webCtrl = createWorkersInteractionsController({
      interactionsEl: webEl,
      dialog: {open: true},
      getBusyAction: () => false,
      onDecide: payload => webDecides.push(payload),
    });
    webCtrl.setItems([multiChoiceCard]);
    webCtrl.render(true);

    const desktopDoc = makeDesktopDoc(desktopFocusLog);
    const desktopSent = [];
    let desktopMessage = null;
    workerActionView({
      bridge: {send: msg => desktopSent.push(msg), subscribe: fn => { desktopMessage = fn; }},
      document: desktopDoc,
      frame: fn => fn(),
    });
    desktopMessage({kind: 'init', generation: 'g1', theme: 'star', locale: 'en-US'});
    desktopMessage({kind: 'worker_actions', items: [multiChoiceCard], layout: 1, theme: 'star', locale: 'en-US'});

    const webChips = webEl.querySelectorAll('.workers-int-opt');
    const desktopChips = desktopDoc.getElementById('action-questions').querySelectorAll('.action-opt-chip');
    assert.equal(webChips.length, 2);
    assert.equal(desktopChips.length, 2);

    // Missing choice-only required question focuses first option chip on both surfaces.
    webEl.querySelectorAll('.workers-int-actions').at(-1).querySelectorAll('button')[0].click();
    desktopDoc.getElementById('btn-send-answer').dispatch('click');
    assert.equal(webDecides.length, 0);
    assert.equal(desktopSent.filter(m => m.kind === 'decide').length, 0);
    assert.equal(webFocusLog.at(-1), webChips[0]);
    assert.equal(desktopFocusLog.at(-1), desktopChips[0]);

    // Select both chips and submit -> identical answers payload.
    webChips[0].click();
    webEl.querySelectorAll('.workers-int-opt')[1].click();
    desktopChips[0].dispatch('click');
    desktopDoc.getElementById('action-questions').querySelectorAll('.action-opt-chip')[1].dispatch('click');

    webEl.querySelectorAll('.workers-int-actions').at(-1).querySelectorAll('button')[0].click();
    desktopDoc.getElementById('btn-send-answer').dispatch('click');

    const desktopDecides = desktopSent.filter(m => m.kind === 'decide');
    assert.equal(webDecides.length, 1);
    assert.equal(desktopDecides.length, 1);
    assert.deepEqual(webDecides[0].answers, {checks: ['unit', 'lint']});
    assert.deepEqual(desktopDecides[0].answers, {checks: ['unit', 'lint']});
    webCtrl.stop();
  } finally {
    globalThis.document = prevDoc;
  }
});
