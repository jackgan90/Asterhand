import test from "node:test";
import assert from "node:assert/strict";
import {page} from "./web-page-fixture.mjs";
import {deferred, descendants, tick} from "./web-fixture.mjs";
import {t as translate} from "../web/i18n.mjs";

const local = {node_id:"local", name:"A", version:"test", development:true, peer_listen_state:"listening"};
const target = {name:"B", endpoint:"https://127.0.0.1:27435", online:true};
const pending = {id:"pair-1", name:"B", endpoint:target.endpoint, outgoing:true, number:"000271",
  expires:new Date(Date.now() + 180000).toISOString()};

async function pairingFixture(t, initial = {}) {
  const state = {current:{}, info:local, peers:[], ...initial};
  const ui = await page(t, (path, body, options) => {
    switch (path) {
      case "/api/info": return state.info;
      case "/api/network/switch": return state.info = {...local, development:false, peer_listen_state:body.enabled ? "listening" : "disabled"};
      case "/api/pair/window": return {until:pending.expires, pending:state.restored};
      case "/api/pair/candidates": return state.candidates?.() ?? [target, {...target, name:"C", online:false}];
      case "/api/pair/status": return state.status?.() ?? state.current;
      case "/api/pair": return state.current = {...pending};
      case "/api/pair/decision":
        return state.current = body.reject ? {} : {...state.current, approved:true};
      case "/api/peers":
        if (options.method === "DELETE") { state.peers = []; return {saved:true}; }
        if (body) return state.peers[0] = {...state.peers[0], ...body, revision:"after"};
        return state.peers;
    }
  });
  const buttons = () => descendants(ui.select("#pair-candidates")).filter(item => item.tagName === "BUTTON");
  const requests = path => ui.requests.filter(r => r.path === path && r.options.method === "POST");
  return {ui, state, buttons, requests};
}

test("pairing from local-only mode enables Tailscale explicitly and never submits listener addresses", async t => {
  const {ui, requests} = await pairingFixture(t, {info:{...local, development:false, peer_listen_state:"disabled"}});
  ui.select("#pair-open").fire("click");
  await tick();
  assert.equal(ui.select("#pair-enable").hidden, false);
  assert.equal(requests("/api/pair/window").length, 0);
  ui.select("#pair-enable").fire("click");
  await tick();
  assert.deepEqual(requests("/api/network/switch").map(r => r.body), [{enabled:true}]);
  assert.equal(ui.select("#network-switch").checked, true);
  assert.equal(requests("/api/pair/window").length, 1);
  ui.select("#pair").close();
  await tick();
  assert.deepEqual(requests("/api/pair/window").at(-1).body, {close:true});
  ui.select("#network-switch").checked = false;
  ui.select("#network-switch").fire("change");
  await tick();
  assert.deepEqual(requests("/api/network/switch").at(-1).body, {enabled:false});
});

test("candidate refresh keeps existing rows in place but never submits a stale selection", async t => {
  const {ui, state, buttons, requests} = await pairingFixture(t);
  ui.select("#pair-open").fire("click");
  await tick();
  const previous = buttons();
  const loading = deferred();
  state.candidates = () => loading.promise;
  ui.select("#pair-refresh").fire("click");
  await tick();
  assert.equal(buttons().length, previous.length);
  assert.equal(buttons()[0], previous[0]);
  assert.ok(buttons().every(button => button.disabled));
  previous[0].fire("click");
  loading.reject(new Error("offline"));
  await tick();
  assert.equal(ui.select("#pair-error").hidden, false);
  assert.equal(buttons()[0], previous[0]);
  assert.ok(buttons().every(button => button.disabled));
  previous[0].fire("click");
  assert.equal(requests("/api/pair").length, 0);
  const replacement = {...target, endpoint:"https://127.0.0.1:28435"};
  state.candidates = () => [replacement];
  ui.select("#pair-refresh").fire("click");
  await tick();
  assert.equal(buttons().length, 1);
  assert.equal(buttons()[0].disabled, false);
  buttons()[0].fire("click");
  await tick();
  assert.deepEqual(requests("/api/pair").map(r => r.body), [{endpoint:replacement.endpoint}]);
});

test("the initiator compares a six-digit number and waits for both approvals", async t => {
  const {ui, state, buttons, requests} = await pairingFixture(t);
  assert.equal(ui.select("#network-switch").hidden, true);
  assert.equal(ui.select('[data-tab-target="hotkey"]').hidden, true);
  assert.equal(ui.select('[data-tab-target="harnesses"]').hidden, false);
  ui.select("#pair-open").fire("click");
  await tick();
  assert.equal(buttons()[1].disabled, true);
  buttons()[0].fire("click");
  await tick();
  assert.deepEqual(requests("/api/pair").map(r => r.body), [{endpoint:target.endpoint}]);
  assert.equal(ui.select("#pair-number").textContent, pending.number);
  assert.equal(ui.select("#pair-check").hidden, false);
  ui.select("#pair-confirm").fire("click");
  ui.select("#pair-confirm").fire("click");
  await tick();
  assert.deepEqual(requests("/api/pair/decision").map(r => r.body), [{id:pending.id, reject:false}]);
  assert.equal(ui.select("#pair").open, true);
  assert.equal(ui.select("#pair-confirm").hidden, true);
  state.peers = [{...target, id:"other", revision:"before", allow_chat:true, allow_execute:false}];
  state.current = {...state.current, paired:true};
  await ui.clock.fire(1200);
  await tick();
  assert.equal(ui.select("#pair").open, false);
  assert.equal(ui.select("#peer-permissions").hidden, false);
  assert.equal(ui.select("#peer-access").value, "chat");
  assert.equal(ui.select("#node-title").textContent, "B");
  assert.equal([...ui.clock.timers.values()].some(t => t.delay === 1200), false);
});

test("late discovery failure cannot obscure a pending request and polling recovery clears old errors", async t => {
  const listing = deferred();
  const {ui, state} = await pairingFixture(t, {candidates:()=>listing.promise, current:{...pending, outgoing:false}});
  ui.select("#pair-open").fire("click");
  await tick();
  listing.reject(new Error("old listing"));
  await tick();
  assert.equal(ui.select("#pair-error").hidden,true);
  state.status=()=>Promise.reject(new Error("offline"));
  await ui.clock.fire(1200);
  assert.equal(ui.select("#pair-error").hidden,false);
  state.status=null;
  await ui.clock.fire(1200);
  assert.equal(ui.select("#pair-error").hidden,true);
});

test("durable confirmation survives closing the pairing dialog", async t => {
  const {ui, requests}=await pairingFixture(t,{restored:{...pending,approved:true,finalizing:true}});
  ui.select("#pair-open").fire("click");
  await tick();
  assert.equal(ui.select("#pair-instruction").textContent,translate("web.pair.finalizing"));
  assert.equal(ui.select("#pair-reject").disabled,true);
  assert.equal(requests("/api/pair/candidates").length,0);
  ui.select("#pair").close();
  await tick();
  assert.equal(requests("/api/pair/decision").length,0);
});

test("incoming requests can be rejected and closing a pending dialog dismisses the invitation", async t => {
  const {ui, state, requests} = await pairingFixture(t);
  for (const reject of [true, false]) {
    ui.select("#pair-open").fire("click");
    await tick();
    state.current = {...pending, outgoing:false};
    await ui.clock.fire(1200);
    assert.equal(ui.select("#pair-number").textContent, pending.number);
    if (reject) ui.select("#pair-reject").fire("click");
    else ui.select("#pair").close();
    await tick();
    assert.equal(ui.select("#pair").open, false);
    assert.deepEqual(requests("/api/pair/decision").at(-1).body, {id:pending.id, reject:true});
    assert.deepEqual(requests("/api/pair/window").at(-1).body, {close:true});
  }
  assert.equal(requests("/api/pair/decision").length, 2);
});

test("an old status response cannot replace a new pending request or reopen a closed flow", async t => {
  const stale = deferred();
  const {ui, state, buttons} = await pairingFixture(t, {status:() => stale.promise});
  ui.select("#pair-open").fire("click");
  await tick();
  buttons()[0].fire("click");
  await tick();
  stale.resolve({});
  await tick();
  assert.equal(ui.select("#pair-check").hidden, false);
  const afterClose = deferred();
  state.status = () => afterClose.promise;
  const old = ui.clock.fire(1200);
  ui.select("#pair").close();
  afterClose.resolve({...pending, paired:true});
  await old;
  await tick();
  assert.equal(ui.select("#pair").open, false);
  assert.equal(ui.select("#notice").hidden, true);
});

test("a remote access hint is read-only, directional, marked offline, and hidden if unknown", async t => {
  const peer = {...target, revision:"before", allow_chat:true, allow_execute:false};
  const peers = [
    {...peer, id:"one", info:{allow_chat:true, allow_execute:true}},
    {...peer, id:"two", online:false, info:{allow_chat:false, allow_execute:false}},
    {...peer, id:"three"},
    {...peer, id:"four", allow_chat:false, info:{allow_chat:true, allow_execute:false}},
  ];
  const {ui, requests} = await pairingFixture(t, {peers});
  const hint = ui.select("#peer-remote-access");
  const select = index => ui.select("#nodes").children[index].fire("click");
  select(1);
  assert.equal(hint.hidden, false);
  assert.equal(hint.textContent, translate("web.device.remote_execute"));
  assert.equal(ui.select("#peer-access").value, "chat");
  select(2);
  assert.equal(hint.textContent, translate("web.device.remote_cached", {access:translate("web.device.remote_blocked")}));
  select(3);
  assert.equal(hint.hidden, true);
  assert.equal(hint.textContent, "");
  select(4);
  assert.equal(hint.textContent, translate("web.device.remote_chat"));
  assert.equal(ui.select("#peer-access").value, "none");
  select(0);
  assert.equal(hint.hidden, true);
  assert.equal(requests("/api/peers").length, 0);
});

test("access changes and revocation use the peer revision and never expand permissions silently", async t => {
  const peer = {...target, id:"other", revision:"before", allow_chat:true, allow_execute:false};
  const {ui, requests} = await pairingFixture(t, {peers:[peer]});
  ui.select("#nodes").children[1].fire("click");
  const control = ui.select("#peer-access");
  control.value = "execute";
  control.fire("change");
  await tick();
  assert.equal(requests("/api/peers").length, 0);
  assert.equal(control.value, "chat");
  const original = globalThis.confirm;
  t.after(() => { globalThis.confirm = original; });
  globalThis.confirm = () => true;
  control.value = "execute";
  control.fire("change");
  await tick();
  assert.deepEqual(requests("/api/peers")[0].body, {id:"other", revision:"before", allow_chat:true, allow_execute:true, allow_approve:true});
  assert.equal(control.value, "execute");
  assert.equal(ui.select("#peer-approval-row").hidden, false);
  assert.equal(ui.select("#peer-approve").checked, true);
  control.value = "none";
  control.fire("change");
  await tick();
  assert.deepEqual(requests("/api/peers")[1].body, {id:"other", revision:"after", allow_chat:false, allow_execute:false, allow_approve:false});
  assert.equal(ui.select("#peer-approval-row").hidden, true);
  ui.select("#peer-revoke").fire("click");
  await tick();
  assert.deepEqual(ui.requests.find(r => r.options.method === "DELETE").body, {id:"other", revision:"after"});
  assert.equal(ui.select("#nodes").children.length, 1);
});

test("old tool grants stay local until the owner opts into remote decisions", async t => {
  const peer = {...target, id:"other", revision:"before", allow_chat:true, allow_execute:true};
  const {ui, requests} = await pairingFixture(t, {peers:[peer]});
  ui.select("#nodes").children[1].fire("click");
  const toggle = ui.select("#peer-approve");
  assert.equal(toggle.checked, false);
  assert.equal(requests("/api/peers").length, 0);
  for (const allow of [true, false]) {
    toggle.checked = allow;
    toggle.fire("change");
    assert.equal(toggle.checked, allow, "the control keeps the requested value during save");
    await tick();
    assert.equal(toggle.checked, allow);
    assert.equal(ui.select("#peer-access").value, "execute");
    assert.deepEqual(requests("/api/peers").at(-1).body, {
      id:"other", revision:allow ? "before" : "after", allow_chat:true, allow_execute:true, allow_approve:allow,
    });
  }
});

test("pairing renders newly paired peer immediately from cached snapshot and slow live probe survives overlapping refreshes", async t => {
  const peer = {...target, id:"other", revision:"before", allow_chat:true, allow_execute:false};
  let cachedPeers = [];
  let liveCount = 0;
  let liveDeferred = deferred();
  const state = {current:{}, info:local};
  const ui = await page(t, (path, body, options) => {
    if (path === "/api/info") return state.info;
    if (path === "/api/pair/window") return {until:pending.expires};
    if (path === "/api/pair/candidates") return [target];
    if (path === "/api/pair") return state.current = {...pending};
    if (path === "/api/pair/decision") return state.current = {...state.current, approved:true};
    if (path === "/api/pair/status") return state.current;
    if (path === "/api/peers?cached=1") return cachedPeers;
    if (path === "/api/peers") {
      if (options.method === "DELETE") { cachedPeers = []; return {saved:true}; }
      liveCount++;
      return liveDeferred.promise;
    }
  });

  // Resolve initial empty live probe so pairing starts from a clean idle state.
  liveDeferred.resolve([]);
  await tick();
  liveCount = 0;
  liveDeferred = deferred();

  // Complete pairing while the live /api/peers probe hangs on a slow relay.
  ui.select("#pair-open").fire("click");
  await tick();
  descendants(ui.select("#pair-candidates")).find(item => item.tagName === "BUTTON").fire("click");
  await tick();
  ui.select("#pair-confirm").fire("click");
  await tick();
  cachedPeers = [{...peer, online:false, cached:true}];
  state.current = {...state.current, paired:true};
  await ui.clock.fire(1200);
  await tick();

  // Peer must already be visible and selected from /api/peers?cached=1 while live probe is pending.
  assert.equal(ui.select("#nodes").children.length, 2);
  assert.equal(ui.select("#node-title").textContent, "B");
  assert.equal(liveCount, 1);

  // Overlapping SSE refresh and 20s periodic timer must not drop or duplicate the in-flight live probe.
  ui.streams[0].dispatchEvent(new Event("refresh"));
  const firstTimer = ui.clock.fire(20000);
  await tick();
  assert.equal(liveCount, 1);

  // When the single live probe finally returns, B updates to online instead of being discarded.
  liveDeferred.resolve([{...peer, online:true}]);
  await firstTimer;
  await tick();
  assert.match(ui.select("#node-summary").textContent, /在线|Online/);

  // Revoking while a new slow live probe is in flight must not resurrect the revoked peer.
  liveDeferred = deferred();
  const secondTimer = ui.clock.fire(20000);
  await tick();
  assert.equal(liveCount, 2);
  const originalConfirm = globalThis.confirm;
  t.after(() => { globalThis.confirm = originalConfirm; });
  globalThis.confirm = () => true;
  ui.select("#peer-revoke").fire("click");
  await tick();
  assert.equal(ui.select("#nodes").children.length, 1);
  liveDeferred.resolve([{...peer, online:true}]);
  await secondTimer;
  await tick();
  assert.equal(ui.select("#nodes").children.length, 1);
});

test("stale live probe never reverts cross-tab permission downgrade, revoke, or new pair received via SSE", async t => {
  const peer = {...target, id:"other", revision:"r1", allow_chat:true, allow_execute:true, allow_approve:true};
  let cachedPeers = [{...peer, online:false, cached:true}];
  const liveProbes = [];
  const ui = await page(t, path => {
    if (path === "/api/info") return local;
    if (path === "/api/peers?cached=1") return cachedPeers;
    if (path === "/api/peers") {
      const next = deferred();
      liveProbes.push(next);
      return next.promise;
    }
  });

  // Finish initial live probe so peer is online with execute enabled.
  assert.equal(liveProbes.length, 1);
  liveProbes[0].resolve([{...peer, online:true}]);
  await tick();
  ui.select("#nodes").children[1].fire("click");
  assert.equal(ui.select("#peer-access").value, "execute");

  // 1) Cross-tab permission downgrade while a slow live probe is in flight.
  const tDowngrade = ui.clock.fire(20000);
  await tick();
  assert.equal(liveProbes.length, 2);
  cachedPeers = [{...peer, revision:"r2", allow_execute:false, allow_approve:false, online:false, cached:true}];
  ui.streams[0].dispatchEvent(new Event("refresh"));
  await tick();
  assert.equal(ui.select("#peer-access").value, "chat");
  liveProbes[1].resolve([{...peer, revision:"r1", allow_execute:true, allow_approve:true, online:true}]);
  await tDowngrade;
  await tick();
  assert.equal(ui.select("#peer-access").value, "chat", "stale probe must not revert cross-tab downgrade");
  assert.equal(liveProbes.length, 3, "mutation discovered via SSE must trigger one fresh follow-up probe");
  liveProbes[2].resolve([{...peer, revision:"r2", allow_execute:false, allow_approve:false, online:true}]);
  await tick();

  // 2) Cross-tab revoke while a slow live probe is in flight.
  const tRevoke = ui.clock.fire(20000);
  await tick();
  assert.equal(liveProbes.length, 4);
  cachedPeers = [];
  ui.streams[0].dispatchEvent(new Event("refresh"));
  await tick();
  assert.equal(ui.select("#nodes").children.length, 1);
  liveProbes[3].resolve([{...peer, revision:"r2", allow_execute:false, online:true}]);
  await tRevoke;
  await tick();
  assert.equal(ui.select("#nodes").children.length, 1, "stale probe must not resurrect cross-tab revoked peer");
  if (liveProbes[4]) {
    liveProbes[4].resolve([]);
    await tick();
  }

  // 3) Cross-tab new pair while a slow live probe is in flight.
  const tNewPair = ui.clock.fire(20000);
  await tick();
  const staleIdx = liveProbes.length - 1;
  const freshPeer = {...target, id:"peer-new", name:"NewNode", revision:"r1", allow_chat:true, allow_execute:false};
  cachedPeers = [{...freshPeer, online:false, cached:true}];
  ui.streams[0].dispatchEvent(new Event("refresh"));
  await tick();
  assert.equal(ui.select("#nodes").children.length, 2);
  liveProbes[staleIdx].resolve([]);
  await tNewPair;
  await tick();
  assert.equal(ui.select("#nodes").children.length, 2, "stale probe must not erase cross-tab newly paired peer");
  assert.ok(liveProbes.length > staleIdx + 1, "new pair discovered via SSE must trigger a follow-up probe");
  liveProbes.at(-1).resolve([{...freshPeer, online:true}]);
  await tick();
});
