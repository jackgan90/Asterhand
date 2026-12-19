import {open} from 'node:fs/promises';
import {join} from 'node:path';
import {Gateway} from './gateway.mjs';

// The lock is a projection owned by the pinned Gateway. Never delete it,
// trust a port from disk, or send a command to a PID taken from that file.
export async function ownedStopTarget(stateDir, pid, port) {
  if (!stateDir || !Number.isSafeInteger(pid) || pid < 1 || !Number.isSafeInteger(port) || port < 1 || port > 65535) return;
  const file = await open(join(stateDir, 'tmp', 'openclaw', 'gateway.state.lock'), 'r');
  try {
    const buf = Buffer.alloc(8192);
    const {bytesRead} = await file.read(buf);
    if (bytesRead === buf.length) return;
    const lock = JSON.parse(buf.toString('utf8', 0, bytesRead));
    if (lock.pid === pid && lock.port === port && typeof lock.ownerId === 'string' && lock.ownerId) {
      return {pid, port, ownerId: lock.ownerId};
    }
  } finally {
    await file.close();
  }
}

// This private connection only exists after the host closes stdin. The
// Gateway checks the full target against its current lock before stopping.
export async function requestGatewayStop(gateway) {
  const target = await ownedStopTarget(process.env.OPENCLAW_STATE_DIR, gateway.child.pid, gateway.port);
  if (!target || gateway.childFailed) return;
  const control = new Gateway(() => {});
  control.port = gateway.port;
  control.token = gateway.token;
  try {
    await control.connect({shutdown: true});
    if (!gateway.childFailed) await control.rpc('gateway.stop.request', {target});
  } finally {
    control.disconnect();
  }
}
