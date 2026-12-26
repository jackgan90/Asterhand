/**
 * @typedef {import("../../../types/chat.d.ts").ChatLastStatus} ChatLastStatus
 * @typedef {import("../../../types/chat.d.ts").ChatPendingOperation} ChatPendingOperation
 * @typedef {import("../../../types/chat.d.ts").ChatState} ChatState
 * @typedef {import("../../../types/chat.d.ts").ChatTurn} ChatTurn
 * @typedef {import("../../../types/chat.d.ts").ConnectionStateSlice} ConnectionStateSlice
 * @typedef {import("../../../types/chat.d.ts").ConversationSelectionSlice} ConversationSelectionSlice
 * @typedef {import("../../../types/chat.d.ts").DraftStateSlice} DraftStateSlice
 * @typedef {import("../../../types/chat.d.ts").HistoryStateSlice} HistoryStateSlice
 * @typedef {import("../../../types/chat.d.ts").MediaStateSlice} MediaStateSlice
 * @typedef {import("../../../types/chat.d.ts").SubmissionStateSlice} SubmissionStateSlice
 */

/** @type {Readonly<ChatLastStatus>} */
const INITIAL_STATUS = Object.freeze({kind: 'key', key: 'quickinput.chat_hint'});

/** @returns {ConversationSelectionSlice} */
export function createConversationSelection() {
  return {
    selected: '',
    epoch: 0,
    destinationEpoch: 0,
    explicitTarget: false,
    quick: false,
    focusApproval: '',
    bumpEpoch() {
      return ++this.epoch;
    },
    bumpDestination() {
      return ++this.destinationEpoch;
    },
    matchesEpoch(version) {
      return this.epoch === version;
    },
    matchesTopic(id, version) {
      return this.selected === id && this.epoch === version;
    },
    matchesDestination(version) {
      return this.destinationEpoch === version;
    },
    clearFocusApproval() {
      this.focusApproval = '';
    },
    resetForNewDraft() {
      this.explicitTarget = true;
      this.epoch++;
      this.selected = '';
      this.focusApproval = '';
      return this.epoch;
    },
    selectConversation(id, {userAction = true, approvalID = ''} = {}) {
      if (userAction) this.explicitTarget = true;
      this.epoch++;
      this.selected = id;
      this.quick = false;
      this.focusApproval = approvalID;
      return this.epoch;
    },
  };
}

/** @returns {SubmissionStateSlice} */
export function createSubmissionState() {
  return {
    sending: false,
    sendingOperation: '',
    stoppingOperation: '',
    createOperation: '',
    /** @type {Promise<string> | null} */
    creatingRequest: null,
    nodeBusy: false,
    canSend: true,
    executionMode: '',
    activityOffset: 0,
    activityOp: '',
    beginSend(operationID) {
      this.sendingOperation = operationID;
      this.sending = true;
    },
    finishSend() {
      this.sendingOperation = '';
      this.sending = false;
    },
    ensureCreateOperation(factory = () => crypto.randomUUID()) {
      this.createOperation ||= factory();
      return this.createOperation;
    },
    clearCreateOperation() {
      this.createOperation = '';
    },
    syncActivityOp(op) {
      if (op !== this.activityOp) {
        this.activityOp = op;
        this.activityOffset = 0;
      }
    },
    advanceActivityOffset(next) {
      if (typeof next === 'number' && next > this.activityOffset) {
        this.activityOffset = next;
      }
    },
    resetForNewDraft() {
      this.stoppingOperation = '';
      this.createOperation = '';
      this.activityOffset = 0;
      this.activityOp = '';
    },
    resetForConversationSwitch() {
      this.stoppingOperation = '';
      this.activityOffset = 0;
      this.activityOp = '';
    },
    resetForDestinationSwitch() {
      this.nodeBusy = false;
      this.executionMode = '';
      this.stoppingOperation = '';
      this.createOperation = '';
      this.activityOffset = 0;
      this.activityOp = '';
    },
    resetForDispose() {
      this.sending = false;
      this.sendingOperation = '';
      this.stoppingOperation = '';
      this.createOperation = '';
      this.creatingRequest = null;
      this.nodeBusy = false;
      this.activityOffset = 0;
      this.activityOp = '';
    },
  };
}

/** @returns {HistoryStateSlice} */
export function createHistoryState() {
  return {
    loaded: false,
    loadingVersion: -1,
    readingOlder: false,
    refreshNeeded: false,
    jumpLatest: false,
    restoring: false,
    changedDuringRead: -1,
    pendingPreview: '',
    preview: false,
    beginRead(version) {
      this.loadingVersion = version;
    },
    finishRead(version) {
      if (this.loadingVersion === version) this.loadingVersion = -1;
    },
    isReading(version) {
      return this.loadingVersion === version;
    },
    isIdle() {
      return this.loadingVersion === -1;
    },
    markChangedDuringRead(version) {
      this.changedDuringRead = version;
    },
    consumeChangedDuringRead(version) {
      if (this.changedDuringRead !== version) return false;
      this.changedDuringRead = -1;
      return true;
    },
    clearPendingPreview() {
      this.pendingPreview = '';
    },
    markRestored() {
      this.restoring = false;
      this.jumpLatest = false;
    },
    resetTopicView() {
      this.preview = false;
    },
    resetForNewDraft() {
      this.pendingPreview = '';
      this.loaded = false;
      this.refreshNeeded = false;
      this.readingOlder = false;
      this.preview = false;
    },
    resetForConversationSwitch({sending = false} = {}) {
      this.restoring = !sending;
      this.loaded = false;
      this.refreshNeeded = false;
      this.readingOlder = false;
    },
    resetForAccessDenied() {
      this.loaded = false;
      this.preview = false;
    },
    resetForDispose() {
      this.loaded = false;
      this.loadingVersion = -1;
      this.readingOlder = false;
      this.refreshNeeded = false;
      this.jumpLatest = false;
      this.restoring = false;
      this.changedDuringRead = -1;
      this.pendingPreview = '';
      this.preview = false;
    },
  };
}

/** @returns {DraftStateSlice} */
export function createDraftState() {
  return {
    inNewDraft: false,
    expanded: false,
    visible: false,
    ready: false,
    started: false,
    /** @type {ChatTurn | null} */
    turn: null,
    /** @type {ChatPendingOperation | null} */
    pending: null,
    /** @type {ChatLastStatus} */
    lastStatus: {...INITIAL_STATUS},
    setStatusKey(key, args) {
      this.lastStatus = {kind: 'key', key, args};
    },
    setStatusError(err, fallbackKey = '') {
      this.lastStatus = {kind: 'error', err, fallbackKey};
    },
    setStatusTurn(suffixKey = '') {
      this.lastStatus = {kind: 'turn', suffixKey};
    },
    markReady() {
      this.ready = true;
      this.started = true;
    },
    resetForNewDraft() {
      this.inNewDraft = true;
      this.turn = null;
    },
    resetForConversationSwitch() {
      this.inNewDraft = false;
      this.turn = null;
    },
    resetForDestinationSwitch() {
      this.pending = null;
      this.ready = false;
    },
    resetForAccessDenied() {
      this.ready = false;
      this.turn = null;
    },
    hideForReuse() {
      this.visible = false;
    },
    showFromReuse() {
      this.visible = true;
    },
    resetForDispose() {
      this.visible = false;
      this.ready = false;
      this.turn = null;
      this.pending = null;
    },
  };
}

/** @returns {MediaStateSlice} */
export function createMediaState() {
  return {
    operation: '',
    trackOperation(operationID) {
      this.operation = operationID || '';
    },
    consumeOperation(operationID) {
      if (!this.operation || this.operation !== operationID) return false;
      this.operation = '';
      return true;
    },
    reset() {
      this.operation = '';
    },
  };
}

/** @returns {ConnectionStateSlice} */
export function createConnectionState() {
  return {
    offline: false,
    denied: false,
    /** @type {Promise<void> | null} */
    connecting: null,
    markConnected() {
      const wasOffline = this.offline;
      this.offline = false;
      return wasOffline;
    },
    markDenied() {
      this.denied = true;
      this.connecting = null;
      this.offline = false;
    },
    clearDenied() {
      this.denied = false;
    },
    clearConnecting() {
      this.connecting = null;
    },
    resetTopicView() {
      this.offline = false;
    },
    resetForDestinationSwitch() {
      this.connecting = null;
    },
    resetForDispose() {
      this.connecting = null;
      this.offline = false;
    },
  };
}

/** @returns {ChatState} */
export function createChatState() {
  const selection = createConversationSelection();
  const submission = createSubmissionState();
  const history = createHistoryState();
  const draft = createDraftState();
  const media = createMediaState();
  const connection = createConnectionState();

  return {
    selection,
    submission,
    history,
    draft,
    media,
    connection,
    resetForNewDraft() {
      connection.clearDenied();
      const epoch = selection.resetForNewDraft();
      submission.resetForNewDraft();
      history.resetForNewDraft();
      draft.resetForNewDraft();
      media.reset();
      return epoch;
    },
    resetForConversationSwitch(id, options = {}) {
      connection.clearDenied();
      const epoch = selection.selectConversation(id, options);
      submission.resetForConversationSwitch();
      history.resetForConversationSwitch({sending: Boolean(submission.sendingOperation)});
      draft.resetForConversationSwitch();
      media.reset();
      return epoch;
    },
    resetForDestinationSwitch() {
      const destinationEpoch = selection.bumpDestination();
      connection.resetForDestinationSwitch();
      draft.resetForDestinationSwitch();
      submission.resetForDestinationSwitch();
      media.reset();
      return destinationEpoch;
    },
    resetForAccessDenied() {
      connection.markDenied();
      selection.bumpDestination();
      selection.bumpEpoch();
      draft.resetForAccessDenied();
      history.resetForAccessDenied();
      media.reset();
    },
    resetTopicView() {
      history.resetTopicView();
      connection.resetTopicView();
    },
    hideForReuse() {
      draft.hideForReuse();
    },
    showFromReuse() {
      draft.showFromReuse();
    },
    dispose() {
      draft.resetForDispose();
      selection.bumpDestination();
      selection.bumpEpoch();
      connection.resetForDispose();
      history.resetForDispose();
      submission.resetForDispose();
      media.reset();
    },
  };
}
