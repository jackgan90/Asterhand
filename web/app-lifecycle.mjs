import {createAdminTransport} from "./platform/admin-transport.mjs";

// A session is an immutable identity with a revocable active flag. Subscribe
// only after authentication. Restarting or leaving tears down the old stream.
export function appLifecycle({client, initialize, refreshPeers, refreshDesktop, refreshWorkers,
  connection, stopped, failed, editors, clock = globalThis}) {
  let current, admin, peerTimer;
  function stop() {
    if (current) current.active = false;
    admin?.dispose();
    admin = undefined;
    clock.clearInterval(peerTimer);
    peerTimer = undefined;
    stopped();
  }
  async function run(session, fn) {
    if (!session.active) return;
    try { await fn(session); }
    catch (error) { if (session.active) failed(error); }
  }
  async function start(token) {
    stop();
    const session = current = {active:true};
    await run(session, async () => {
      await initialize(session, token);
      if (!session.active) return;
      admin = createAdminTransport({client, editors, connection, onError: failed});
      admin.subscribe(domain => {
        if (domain === "nodes") void run(session, () => refreshPeers({waitPeers:false}));
        if (domain === "settings") void run(session, refreshDesktop);
        if (domain === "workers" && refreshWorkers) void run(session, refreshWorkers);
      });
      peerTimer = clock.setInterval(() => run(session, refreshPeers), 20000);
    });
  }
  return {start, stop, session:() => current};
}
