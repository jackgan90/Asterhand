import {t} from './i18n.mjs';
import {capacityError} from './chat-client.mjs';

// A failed peer handshake precedes normal connection polling. Recover only
// the selected, visible read, never a submission or an approval.
export function remoteReadRetry(active, retry) {
  let timer, delay = 0;
  function reset() {
    clearTimeout(timer);
    timer = undefined;
    delay = 0;
  }
  function schedule(error) {
    if (!active() || !['unavailable', 'unknown'].includes(error.code)) return false;
    if (!timer) {
      delay = Math.min(30_000, delay * 2 || 2000);
      timer = setTimeout(() => {
        timer = undefined;
        if (active()) retry();
      }, delay);
    }
    return true;
  }
  return {reset, schedule};
}

const labelKeys = {
  connecting: 'quickinput.conn.connecting',
  connected: 'quickinput.conn.connected',
  unavailable: 'quickinput.conn.unavailable',
};

// Serial, visibility-scoped reads keep delayed replies from overwriting a newer
// view. Connection status is independent of message delivery and reply feedback.
export function connectionView(node, client, isBusy = () => false) {
  let active = false, disposed = false, generation = 0, timer = null, running = false, reconnect = false;
  let currentState = 'connecting';
  let recovery = '';
  /** @type {{promise: Promise<void>, resolve: (value?: void) => void, reject: (reason?: any) => void} | undefined} */
  let retryConnect;
  let failures = 0, idle = 0, retryDelay = 0;
  function delay() {
    if (currentState === 'unavailable') {
      idle = 0;
      failures = Math.min(failures + 1, 5);
      return Math.min(30000, 1000 * 2 ** failures);
    }
    failures = 0;
    if (currentState !== 'connected' || isBusy()) {
      idle = 0;
      return 1000;
    }
    idle = Math.min(idle + 1, 6);
    return [1000, 1000, 1000, 2000, 5000, 10000, 30000][idle];
  }
  function show(state) {
    currentState = labelKeys[state] ? state : 'unavailable';
    // A transport poll cannot resolve an outstanding history recovery.
    const restoring = recovery === 'pending' || Boolean(retryConnect);
    const shown = restoring ? 'connecting' : recovery === 'failed' ? 'unavailable' : currentState;
    const text = t(restoring ? 'quickinput.conn.restoring' : labelKeys[shown]);
    if (node.textContent !== text) node.textContent = text;
    node.dataset.state = shown;
  }
  function settleConnect() {
    retryConnect?.resolve();
    retryConnect = undefined;
  }
  function beginConnect() {
    // Only an explicit connect can reopen a failed runtime. Serialize history
    // behind that first response, including capacity retries and a stale poll.
    const promiseCtor = /** @type {typeof Promise & {withResolvers: <T = void>() => {promise: Promise<T>, resolve: (value?: T) => void, reject: (reason?: any) => void}}} */ (Promise);
    if (recovery === 'failed') retryConnect ??= promiseCtor.withResolvers();
    retryDelay = 0; reconnect = true; show('connecting'); void read();
  }
  async function read() {
    if (!active || disposed || running) return;
    running = true;
    const version = generation, connect = reconnect;
    reconnect = false;
    if (connect) failures = idle = 0;
    try {
      const response = await client.call(connect ? 'connect' : 'connection');
      if (active && version === generation) {
        retryDelay = 0;
        show(response.connection);
      }
    } catch (error) {
      if (!active || version !== generation) return;
      if (capacityError(error)) {
        // The host did not dispatch the query. Keep the last observation
        // and retry the same intent, including the first on-demand connect.
        retryDelay = Math.min(3000, retryDelay * 2 || 200);
        reconnect = connect;
      } else {
        retryDelay = 0;
        show('unavailable');
      }
    } finally {
      running = false;
      if (active && !disposed) {
        if (version !== generation) void read();
        else {
          if (connect && !reconnect) settleConnect();
          timer = setTimeout(read, retryDelay || delay());
        }
      }
    }
  }
  show('connecting');
  return {
    get recoveryFailed() { return recovery === 'failed'; },
    get retryConnect() { return retryConnect?.promise; },
    historyRecovery(value) {
      if (disposed) return;
      settleConnect();
      recovery = value;
      show(currentState);
    },
    switching() {
      if (!disposed) show('connecting');
    },
    visible(value) {
      if (active === value || disposed) return;
      active = value; generation++;
      settleConnect();
      clearTimeout(timer);
      if (active) beginConnect();
    },
    refresh() {
      if (!active || disposed) return;
      generation++; clearTimeout(timer); beginConnect();
    },
    unavailable() { if (!disposed) show('unavailable'); },
    relocalize() { if (!disposed) show(currentState); },
    dispose() { disposed = true; active = false; generation++; settleConnect(); clearTimeout(timer); },
  };
}
