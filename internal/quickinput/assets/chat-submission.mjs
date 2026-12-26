import {awaitingReply, unsettled, newerTurn} from './chat-model.mjs';
import {fallbackTitlePreview} from './chat-history-view.mjs';
import {t} from './i18n.mjs';

/**
 * Handles draft submission, topic creation, receipt/envelope reconciliation, and active-turn cancellation.
 * @param {{
 *   state: import('../../../types/chat.d.ts').ChatState,
 *   client: any,
 *   editor: import('../../../types/chat.d.ts').ChatEditorAdapter,
 *   outbox: any,
 *   queue: any,
 *   people: any,
 *   access: any,
 *   images: any,
 *   drafts: any,
 *   titles: any,
 *   historyList: any,
 *   connection: any,
 *   viewport: any,
 *   reconcile: any,
 *   scroll: any,
 *   select: (id: string, meta?: import('../../../types/chat.d.ts').ConversationMeta | null, userAction?: boolean, approvalID?: string, defer?: boolean) => Promise<void>,
 *   setExpanded: (value: boolean) => void,
 *   syncOutbox: () => void,
 *   updateButtons: () => void,
 *   canSubmit: (asText?: boolean) => boolean,
 *   otherSender: (active: any) => any,
 *   sayKey: (key: string, args?: Record<string, unknown>) => any,
 *   sayError: (err: any, fallbackKey?: string) => any,
 *   sayTurn: (suffixKey?: string) => any,
 * }} deps
 */
export function createChatSubmission({
  state, client, editor, outbox, queue, people, access, images, drafts, titles,
  historyList, connection, viewport, reconcile, scroll, select, setExpanded,
  syncOutbox, updateButtons, canSubmit, otherSender, sayKey, sayError, sayTurn,
}) {
  const editorConflict = () => Object.assign(new Error('Conversation changed'), {code: 'conflict'});

  function receipt(value) {
    drafts.receipt(value.clear_image_ids);
    if (value.clear_sequence !== undefined) editor.clearIfRevision(value.clear_sequence);
    images?.submitted(value.clear_image_ids);
  }

  function envelope(value) {
    const response = value.response ?? {};
    queue.observe(response.queue);
    if (response.queue_item?.images?.length) outbox.queued(response.queue_item);
    const observed = response.turn ?? response.queue?.active;
    if (observed?.conversation_id === state.selection.selected && (awaitingReply(observed) || unsettled(observed))) {
      state.media.trackOperation(observed.operation_id);
    }
    if (response.queue?.active?.operation_id) titles.trackTurnOp(response.queue.active.operation_id);
    for (const item of response.queue?.entries ?? []) {
      if (item.kind === 'send' && item.operation_id) titles.trackTurnOp(item.operation_id);
    }
    const stale = state.draft.turn && (response.turn?.conversation_id === state.selection.selected || response.conversation?.id === state.selection.selected) &&
      newerTurn(state.draft.turn, response.turn) !== response.turn;
    if (!stale) {
      state.draft.pending = value.pending ?? null;
      state.submission.nodeBusy = response.busy === true;
    }
    outbox.observe(response.turn);
    if (response.turn?.delivery === 'rejected') {
      editor.restoreSubmission(response.turn.operation_id);
      titles.clearRejectedLocalTitle(response.turn.conversation_id, response.turn.operation_id);
    }
    if (response.queue_item?.turn?.delivery === 'rejected' || response.queue_item?.state === 'failed') {
      const failedTurn = response.queue_item.turn;
      titles.clearRejectedLocalTitle(failedTurn?.conversation_id || response.queue_item.conversation_id, failedTurn?.operation_id || response.queue_item.operation_id);
    }
    for (const failure of response.queue?.failures ?? []) {
      if (failure.kind === 'send' && (failure.state === 'failed' || failure.turn?.delivery === 'rejected')) {
        titles.clearRejectedLocalTitle(failure.conversation_id || failure.turn?.conversation_id, failure.operation_id || failure.turn?.operation_id);
      }
    }
    if (response.execution_mode) viewport.updateExecutionMode(response.execution_mode);
    syncOutbox();
    connection.visible(state.draft.visible && state.draft.expanded && state.draft.ready);
    updateButtons();
    viewport.paint();
  }

  /** @param {number} [expectedSelection] */
  async function create(expectedSelection) {
    if (state.submission.creatingRequest) return state.submission.creatingRequest;
    state.submission.creatingRequest = createOnce(expectedSelection).finally(() => { state.submission.creatingRequest = null; });
    return state.submission.creatingRequest;
  }

  /** @param {number} [expectedSelection] */
  async function createOnce(expectedSelection) {
    const operationID = state.submission.ensureCreateOperation();
    const response = await client.call(queue.enabled ? 'prepare' : 'create', {operation_id: operationID});
    if (!queue.enabled && response.conversation?.state !== 'ready') {
      throw Object.assign(new Error(t('quickinput.ui.creating_check')), {messageKey: 'quickinput.ui.creating_check'});
    }
    state.submission.clearCreateOperation();
    if (typeof expectedSelection === 'number' && !state.selection.matchesEpoch(expectedSelection)) throw editorConflict();
    await drafts.claim(people.current(), response.conversation.id, state.selection.quick);
    await select(response.conversation.id, response.conversation);
    return response.conversation.id;
  }

  function prepareSubmission(external, expectedConversation) {
    if (external && state.submission.creatingRequest) throw Object.assign(new Error('Creating conversation'), {code: 'busy'});
    if (external && expectedConversation !== state.selection.selected) throw editorConflict();
    if (access.locked() || external && access.shared) return null;
    if (!external && !images?.items.length && editor.commandSubmit?.()) return null;
    if (!canSubmit()) return null;
    const attachments = (images?.items ?? []).filter(image => !outbox.heldImage(image.id));
    const imageRevision = images?.revision;
    const snapshot = editor.snapshot({imageEdit: attachments.length > 0});
    const quality = attachments.length ? images.quality : '';
    if (external && (images?.busy || attachments.length)) throw editorConflict();
    if (!snapshot || (!snapshot.text.trim() && !attachments.length)) {
      if (images?.items.length) sayKey('err.quickinput.chat_reconcile_first');
      return null;
    }
    return {attachments, imageRevision, snapshot, quality};
  }

  async function resolveTargetConversation(external, expectedSelection, expectedConversation) {
    if (external) {
      if (!state.selection.matchesTopic(expectedConversation, expectedSelection)) throw editorConflict();
      if (state.submission.creatingRequest) throw Object.assign(new Error('Creating conversation'), {code: 'busy'});
      if (!state.selection.selected) {
        const created = await create(expectedSelection);
        if (!state.selection.matchesTopic(created, expectedSelection + 1)) throw editorConflict();
      }
      return;
    }
    if (state.submission.creatingRequest) await state.submission.creatingRequest;
    if (!state.selection.selected) await create();
  }

  /**
   * @param {string} [externalID]
   * @param {string} [expectedConversation]
   */
  async function submit(externalID, expectedConversation) {
    const external = typeof externalID === 'string';
    const expectedSelection = state.selection.epoch;
    const prepared = prepareSubmission(external, expectedConversation);
    if (!prepared) return;
    const {attachments, imageRevision, snapshot, quality} = prepared;
    const operation = external ? externalID : crypto.randomUUID();
    state.submission.beginSend(operation);
    let dispatched = false;
    const draftPreview = (!state.selection.selected || !titles.meta?.title) ? fallbackTitlePreview(snapshot.text || attachments[0]?.name || '') : '';
    let targetConvID = state.selection.selected;
    if (draftPreview && !state.selection.selected) {
      state.history.pendingPreview = draftPreview;
      viewport.updateConversationName();
    }
    state.history.readingOlder = false;
    updateButtons();
    setExpanded(true);
    viewport.paint();
    scroll.scrollTop = scroll.scrollHeight;
    sayTurn();
    try {
      if (client.remote && (!state.draft.ready || !queue.enabled)) {
        throw Object.assign(new Error(t('quickinput.node.offline')), {notDispatched: true, messageKey: 'quickinput.node.offline'});
      }
      if (attachments.length && queue.enabled) await images.checkTarget(attachments);
      await resolveTargetConversation(external, expectedSelection, expectedConversation);
      const id = state.selection.selected, version = state.selection.epoch;
      targetConvID = id;
      if (client.remote && attachments.some(item=>item.kind==='file')) {
        await images.syncFiles(id,attachments,()=>{
          // A late receipt or an edit while preparing a new conversation must
          // not release a changed draft to the previous destination.
          const current=editor.liveState();
          return state.selection.matchesTopic(id, version) && images.revision===imageRevision &&
            current?.revision===snapshot.revision && current.text===snapshot.text &&
            !attachments.some(item=>outbox.heldImage(item.id));
        });
      }
      // Preparation may outlive a keystroke or paste. Never stage the edited
      // draft, and never publish an unsent bubble on a failed preflight.
      if (access.locked() || external && access.shared || images?.busy || images?.revision !== imageRevision || !editor.stageSubmission(operation, snapshot)) {
        if (external) throw editorConflict();
        sayKey('quickinput.ui.draft_changed_reselect');
        return;
      }
      if (!outbox.begin(operation, id, snapshot.text, attachments, true)) {
        editor.restoreSubmission(operation);
        sayKey('quickinput.ui.pending_queue_full');
        return;
      }
      titles.preview(id, draftPreview, operation);
      syncOutbox();
      state.history.clearPendingPreview();
      viewport.updateConversationName();
      viewport.paint();
      scroll.scrollTop = scroll.scrollHeight;
      state.draft.pending = {operation_id: operation, conversation_id: id};
      dispatched = true;
      outbox.dispatched(operation);
      titles.trackTurnOp(operation);
      const response = await client.call(queue.enabled ? 'enqueue' : 'submit', {conversation_id: id, operation_id: operation,
        text: snapshot.text, draft_revision: snapshot.revision,
        ...(external ? {automation: true} : access.submission()),
        ...(attachments.length ? {image_ids: attachments.map(image => image.id), quality} : {})});
      outbox.observe(response.turn);
      historyList.refresh(people.current());
      if (state.selection.matchesTopic(id, version)) {
        state.draft.turn = newerTurn(state.draft.turn, response.turn);
        sayTurn();
        viewport.paint();
        if (!queue.enabled) await reconcile.history();
        titles.observeTurnTitleState(id, version, state.draft.turn, true);
      }
      return response.turn?.delivery === 'accepted' ? 'accepted' : 'queued';
    } catch (error) {
      state.history.clearPendingPreview();
      outbox.observe(error.response?.turn);
      const rejected = outbox.fail(operation, dispatched, error) === 'rejected';
      if (rejected) {
        editor.restoreSubmission(operation);
        titles.clearRejectedLocalTitle(targetConvID, operation);
      }
      viewport.updateConversationName();
      if (error.response?.turn?.conversation_id === state.selection.selected) state.draft.turn = newerTurn(state.draft.turn, error.response.turn);
      sayError(error);
      viewport.paint();
      if (external) {
        if (!dispatched && (error.code === 'busy' || error.code === 'conflict')) throw error;
        throw Object.assign(error, {code: rejected ? 'operation_failed' : 'result_unknown'});
      }
    } finally { state.history.clearPendingPreview(); state.submission.finishSend(); updateButtons(); reconcile.schedule(); }
  }

  async function cancelActive() {
    const active = queue.enabled ? queue.state.active : state.draft.turn;
    if (state.submission.stoppingOperation || otherSender(active) || active?.conversation_id !== state.selection.selected || active?.delivery !== 'accepted' || !unsettled(active)) return;
    const id = state.selection.selected, version = state.selection.epoch;
    state.submission.stoppingOperation = active.operation_id;
    sayKey('quickinput.ui.stopping'); updateButtons();
    try {
      const response = await client.call('cancel', {conversation_id: id, operation_id: active.operation_id});
      if (state.selection.matchesTopic(id, version)) state.draft.turn = newerTurn(state.draft.turn, response.turn);
    } catch (error) {
      if (state.selection.matchesEpoch(version)) throw error;
    } finally {
      if (state.selection.matchesEpoch(version)) {
        state.submission.stoppingOperation = ''; sayTurn(); updateButtons(); reconcile.schedule();
      }
    }
  }

  return {receipt, envelope, submit, cancelActive};
}
