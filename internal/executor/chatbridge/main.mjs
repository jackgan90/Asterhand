import {Gateway, failure, submissionError} from './gateway.mjs';
import {requestGatewayStop} from './shutdown.mjs';
import {ConnectionState} from './connection.mjs';
import {agentForRole, allRoleEntries, sessionKey} from './role.mjs';
import {admissionFailure, checkAdmission, roleState} from './admission.mjs';
import {PromptMonitor} from './prompt-state.mjs';
import {StreamState, byteSize, fragmentBytes, inputReceipt, observation, visibleHistory, visibleBodyState, HISTORY_MAX_CHARS, FULL_MESSAGE_MAX_CHARS} from './projection.mjs';
import {readHistoryPage} from './history.mjs';
import {messageSelection, selectedMessageText} from './timeline.mjs';
import {fileMessage, validFiles} from './files.mjs';

const streams = new StreamState();
const connection = new ConnectionState();
let closing = false;
const gateway = new Gateway(event => { streams.event(event); connection.event(event); }, () => process.exit(closing ? 0 : 2));
let bootstrapped = false;
let admission;
let promptMonitor;
let inflight = 0;
let input = '';
// A single bounded, short-lived read cache avoids fetching the entire native
// message for every 8 KiB fragment. It is never persisted or used as authority.
let fullMessage = null;
const validID = value => typeof value === 'string' && /^[A-Za-z0-9_-]{16,128}$/.test(value);

async function readHistory(binding, extra = {}) {
  const result = await gateway.readyRead('chat.history', {sessionKey: sessionKey(binding), limit: 50, maxChars: HISTORY_MAX_CHARS, maxBytes: 65536, ...extra});
  if (binding.session && (result.sessionId !== binding.session || result.sessionInfo?.lifecycleRevision !== binding.lifecycle)) {
    throw failure('binding_changed', 'err.chatbridge.native_binding_changed', 'Native session identity or lifecycle changed; stopped accessing previous binding.');
  }
  return result;
}

async function create(binding) {
  await gateway.readyRead('sessions.create', {key: sessionKey(binding)});
  const history = await readHistory(binding);
  if (!history.sessionId || !history.sessionInfo?.lifecycleRevision) {
    throw failure('unavailable', 'err.chatbridge.binding_unconfirmed', 'Conversation binding is not yet confirmed.');
  }
  return {...binding, session: history.sessionId, lifecycle: history.sessionInfo.lifecycleRevision};
}

async function submit(command) {
  const attachments = command.attachments ?? [];
  const files = command.files ?? [];
  command.text ??= '';
  if (!Array.isArray(attachments) || attachments.length > 4 || attachments.some(a =>
    !['image/png','image/jpeg'].includes(a?.mimeType) || typeof a.content !== 'string' || !a.content) ||
    !validFiles(files, attachments.length) || !validID(command.run) ||
    typeof command.text !== 'string' || (!command.text.trim() && !attachments.length && !files.length) ||
    Buffer.byteLength(command.text) > 16000 || command.text.includes('\r') || command.text.trimStart().startsWith('/')) {
    throw failure('rejected', 'err.chatbridge.invalid_or_admin_cmd', 'Chat text is invalid or contains an admin command. Draft preserved.');
  }
  let history;
  try { history = await readHistory(command.binding); }
  catch { throw failure('rejected', 'err.chatbridge.preflight_failed', 'Pre-send session verification failed. Draft preserved; refresh to verify binding.'); }
  promptMonitor.begin(command.run, command.binding.session, command.binding.role_id || 'default');
  const result = await gateway.rpc('chat.send', {
    sessionKey: sessionKey(command.binding), sessionId: command.binding.session, message: fileMessage(command.run, files, command.text),
    ...(attachments.length ? {attachments} : {}),
    idempotencyKey: command.run, deliver: false, timeoutMs: 600000,
    expectedLeafEntryId: history.sessionInfo?.activeLeafEntryId ?? null,
  }, 30000).catch(error => { throw submissionError(error); });
  let receipt = {accepted: Number.isInteger(result.messageSeq) && result.messageSeq > 0, user_message: ''};
  if (!receipt.accepted) {
    try { receipt = inputReceipt(await readHistory(command.binding, {inputRunIds: [command.run]}), command.run); }
    // The send already crossed admission. Read failure leaves delivery unknown;
    // it must never be translated into a pre-send rejection or a second send.
    catch { /* Existing reconciliation will query the original identity again. */ }
  }
  return {...receipt,
    prompt: await promptMonitor.status(command.run, command.binding.session, false, command.binding.role_id || 'default')};
}

async function handle(command) {
  if (command.action === 'bootstrap') {
    if (bootstrapped || typeof command.entry !== 'string' || !Number.isInteger(command.port) || !command.token) {
      throw failure('invalid_request', 'err.chatbridge.invalid_init', 'Invalid runtime initialization parameters.');
    }
    bootstrapped = true;
    promptMonitor = new PromptMonitor(command.prompt, command.prompt_instance, async identity => {
      const result = await gateway.rpc('asterhand.chat.promptStatus', identity, 1000);
      return result.record;
    }, command.role_prompts);
    const deadline = Date.now() + (command.startup_timeout_ms ?? 55000);
    await gateway.start(command);
    const roles = allRoleEntries();
    admission = await checkAdmission(gateway, roles, deadline);
    return {ready: roles.length - admission.blocked.size, conflict: admission.conflict};
  }
  if (admission && ['connect', 'connection'].includes(command.action)) {
    if (command.action === 'connect') void gateway.ensureConnected().catch(() => {});
    const agent = command.binding?.role_id ? agentForRole(command.binding.role_id) : undefined;
    const state = await roleState(gateway, admission, agent ?? agentForRole(), command.action);
    if (state !== 'ready') return {state};
    return connection.snapshot(gateway, agent);
  }
  const binding = command.binding;
  if (!admission || !binding || !validID(binding.key) || binding.runtime !== 'openclaw' ||
      !validID(binding.generation) || !agentForRole(binding.role_id)) {
    throw failure('invalid_request', 'err.chatbridge.invalid_binding', 'Invalid conversation binding.');
  }
  await gateway.ensureConnected().catch(error => { throw command.action === 'submit' ? submissionError(error) : error; });
  const state = await roleState(gateway, admission, agentForRole(binding.role_id), command.action);
  if (state !== 'ready') throw admissionFailure(command.action, state);
  switch (command.action) {
    case 'prepare': return {};
    case 'create': return create(binding);
    case 'submit': return submit(command);
    case 'history': {
      const offset = command.offset ?? 0;
      if (!Number.isInteger(offset) || offset < 0) throw failure('invalid_request', 'err.chatbridge.invalid_offset', 'Invalid history offset.');
      const project = value => visibleHistory(value, async (messageId, maxChars) => {
        const result = await gateway.rpc('chat.message.get', {sessionKey: sessionKey(binding),
          sessionId: binding.session, messageId, maxChars});
        return result.ok ? result.message : null;
      });
      return readHistoryPage(extra => readHistory(binding, extra), project, offset, command.cursor ?? '');
    }
    case 'message': {
      if (!validID(command.message)) throw failure('invalid_request', 'err.chatbridge.invalid_message', 'Invalid message ID.');
      await readHistory(binding, {limit: 1});
      const selection = messageSelection(command.message);
      const key = JSON.stringify([binding.key, binding.session, binding.lifecycle, command.message]);
      if (!fullMessage || fullMessage.key !== key || fullMessage.expires < Date.now()) {
        fullMessage = null;
        const result = await gateway.rpc('chat.message.get', {sessionKey: sessionKey(binding), sessionId: binding.session,
          messageId: selection.nativeID, maxChars: FULL_MESSAGE_MAX_CHARS});
        if (!result.ok || !result.message || visibleBodyState(result.message, FULL_MESSAGE_MAX_CHARS) !== 'complete' || byteSize(result.message) > 32 * 1024 * 1024) {
          throw failure('message_unavailable', 'err.chatbridge.message_oversized', 'Runtime cannot return the message within the full-read limit; showing preview.');
        }
        fullMessage = {key, bytes: new TextEncoder().encode(selectedMessageText(result.message, selection)), expires: Date.now() + 30000};
        const entry = fullMessage;
        setTimeout(() => { if (fullMessage === entry) fullMessage = null; }, 30000).unref();
      }
      return fragmentBytes(fullMessage.bytes, command.message, command.offset ?? 0);
    }
    case 'observe': {
      if (!validID(command.run)) throw failure('invalid_request', 'err.chatbridge.invalid_run', 'Invalid turn ID.');
      const history = await readHistory(binding, {inputRunIds: [command.run]});
      const result = observation(history, command.run, command.started, gateway.started, streams.get(command.run, sessionKey(binding)));
      return {...result, prompt: await promptMonitor.status(command.run, binding.session, result.stopped, binding.role_id || 'default')};
    }
    case 'cancel': {
      if (!validID(command.run)) throw failure('invalid_request', 'err.chatbridge.invalid_run', 'Invalid turn ID.');
      await readHistory(binding, {limit: 1});
      // Stop this reply without withdrawing its accepted user input. Native
      // discardPendingInput is a queued-input operation and skips running turns.
      await gateway.rpc('chat.abort', {sessionKey: sessionKey(binding), runId: command.run});
      return {};
    }
    default: throw failure('unsupported', 'err.chatbridge.unsupported_op', 'Runtime does not support this conversation operation.');
  }
}

function reply(value) {
  const serialized = JSON.stringify(value);
  if (Buffer.byteLength(serialized) >= 128 * 1024 || process.stdout.writableLength > 1024 * 1024) process.exit(3);
  if (!process.stdout.write(serialized + '\n')) {
    process.stdin.pause();
    process.stdout.once('drain', () => process.stdin.resume());
  }
}

async function dispatch(line) {
  let command;
  try {
    command = JSON.parse(line);
    if (typeof command.id !== 'string' || command.id.length > 32 || ++inflight > 32) process.exit(3);
    const result = await handle(command);
    if (byteSize(result) > 64 * 1024) throw failure('unavailable', 'err.chatbridge.page_oversized', 'Conversation result exceeds pagination limit.');
    reply({id: command.id, result});
  } catch (error) {
    if (!command?.id) process.exit(3);
    // Native errors may carry provider diagnostics. Only adapter-authored public
    // messages leave this process; native payloads are never forwarded or logged.
    reply({
      id: command.id,
      error: {
        code: error.publicMessage ? error.code : 'unavailable',
        message: error.publicMessage ? error.message : 'Session runtime is temporarily unavailable. Check status.',
        message_key: error.publicMessage ? error.message_key : 'err.chatbridge.runtime_unavailable',
      },
    });
  } finally {
    inflight--;
  }
}

process.stdin.setEncoding('utf8');
process.stdin.on('data', chunk => {
  input += chunk;
  if (input.length > 7 * 1024 * 1024) process.exit(3);
  for (;;) {
    const end = input.indexOf('\n');
    if (end < 0) break;
    const line = input.slice(0, end);
    input = input.slice(end + 1);
    void dispatch(line);
  }
});
process.stdin.on('end', () => {
  closing = true;
  // Only the child's exit completes a scheduled stop. Go holds a bounded
  // watchdog and owns the Job even if the control connection is interrupted.
  if (!gateway.child || gateway.childFailed) process.exit(0);
  void requestGatewayStop(gateway).catch(() => {});
});
