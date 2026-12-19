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
    node.textContent = t(labelKeys[currentState]);
    node.dataset.state = currentState;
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
        else timer = setTimeout(read, retryDelay || delay());
      }
    }
  }
  show('connecting');
  return {
    switching() {
      if (!disposed) show('connecting');
    },
    visible(value) {
      if (active === value || disposed) return;
      active = value; generation++;
      clearTimeout(timer);
      if (active) { retryDelay = 0; reconnect = true; show('connecting'); void read(); }
    },
    refresh() {
      if (!active || disposed) return;
      generation++; retryDelay = 0; reconnect = true; clearTimeout(timer); show('connecting'); void read();
    },
    unavailable() { if (!disposed) show('unavailable'); },
    relocalize() { if (!disposed) show(currentState); },
    dispose() { disposed = true; active = false; generation++; clearTimeout(timer); },
  };
}
