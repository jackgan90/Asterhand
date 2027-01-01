import test from "node:test";
import assert from "node:assert/strict";
import {page} from "./web-page-fixture.mjs";
import {deferred, descendants, tick} from "./web-fixture.mjs";
import {t as translate} from "../web/sharedweb/i18n.mjs";

const local = {node_id:"local", name:"A", version:"test", development:true, peer_listen_state:"listening"};
const target = {name:"B", endpoint:"https://127.0.0.1:27435", online:true};

const group = {state:"grouped", group_id:"grp_0123456789abcdef", name:"Studio"};
async function groupFixture(t, initial = {}) {
  const state = {view:group, peers:[], ...initial};
  const ui = await page(t, (path, body) => {
    switch (path) {
      case "/api/info": return local;
      case "/api/group": return state.view;
      case "/api/group/discover": return [{...group, node_name:"A", online:1}];
      case "/api/group/join":
        state.view = {...group, state:"joining"};
        return state.join?.() ?? state.view;
      case "/api/group/join/cancel": return state.view = {state:"ungrouped"};
      case "/api/group/remove": return state.peers = [];
      case "/api/peers?cached=1": return state.peers;
      case "/api/peers":
        if (body) return state.peers[0] = {...state.peers[0], ...body, revision:"after"};
        return state.live?.() ?? state.peers;
    }
  });
  const requests = path => ui.requests.filter(r => r.path === path && r.options.method === "POST");
  return {ui, state, requests};
}

test("closing the group wizard retains the request until explicit cancellation", async t => {
  const {ui, requests} = await groupFixture(t, {view:{state:"ungrouped"}});
  ui.select("#group-open").fire("click");
  await tick();
  descendants(ui.select("#group-candidates")).find(item => item.tagName === "BUTTON").fire("click");
  await tick();
  assert.deepEqual(requests("/api/group/join")[0].body, {group_id:group.group_id});
  ui.select("#group-dialog").close();
  await tick();
  assert.equal(requests("/api/group/join/cancel").length, 0);
  assert.equal(ui.select("#group-cancel").hidden, false);
  ui.select("#group-cancel").fire("click");
  await tick();
  assert.equal(requests("/api/group/join/cancel").length, 1);
});

test("a slow member cannot prevent cancelling after another member receives the request", async t => {
  const slow = deferred();
  const {ui, requests} = await groupFixture(t, {view:{state:"ungrouped"}, join:() => slow.promise});
  ui.select("#group-open").fire("click");
  await tick();
  descendants(ui.select("#group-candidates")).find(item => item.tagName === "BUTTON").fire("click");
  await tick();
  ui.streams[0].dispatchEvent(new Event("refresh"));
  await tick();
  assert.equal(ui.select("#group-withdraw").disabled, false);
  ui.select("#group-withdraw").fire("click");
  await tick();
  slow.resolve({});
  await tick();
  assert.equal(requests("/api/group/join/cancel").length, 1);
  assert.equal(ui.select("#group-wait").hidden, true);
});

test("ungrouped SSE before an unreachable join response preserves the error and allows retry", async t => {
  const slow = deferred();
  const {ui, state} = await groupFixture(t, {view:{state:"ungrouped"}, join:() => slow.promise});
  ui.select("#group-open").fire("click");
  await tick();
  const join = descendants(ui.select("#group-candidates")).find(item => item.tagName === "BUTTON");
  join.fire("click");
  await tick();
  state.view = {state:"ungrouped"};
  ui.streams[0].dispatchEvent(new Event("refresh"));
  await tick();
  const blocked = join.disabled;
  slow.reject(Object.assign(new Error("unreachable"), {messageKey:"err.peer.group_unreachable"}));
  await tick();
  assert.equal(ui.select("#group-dialog").open, true);
  assert.equal(ui.select("#group-hint").textContent, translate("err.peer.group_unreachable"));
  assert.equal(blocked, true);
  assert.equal(join.disabled, false);
  assert.equal(ui.select("#group-refresh").disabled, false);
});

for (const outcome of ["grouped", "rejected"]) {
  test(`SSE releases a slow join and closes the wizard when ${outcome}`, async t => {
    const slow = deferred();
    const {ui, state} = await groupFixture(t, {view:{state:"ungrouped"}, join:() => slow.promise});
    const refresh = async () => {
      ui.streams[0].dispatchEvent(new Event("refresh"));
      await tick();
    };
    const modal = ui.select("#group-dialog");
    ui.select("#group-open").fire("click");
    await tick();
    descendants(ui.select("#group-candidates")).find(item => item.tagName === "BUTTON").fire("click");
    await refresh();
    assert.equal(modal.open, true);
    assert.equal(ui.select("#group-wait").hidden, false);
    state.view = outcome === "grouped" ? group : {state:"ungrouped", rejected:true};
    await refresh();
    assert.equal(modal.open, false);
    if (outcome === "grouped") {
      assert.equal(ui.select("#group-leave").disabled, false);
      assert.equal(ui.select("#group-rename").disabled, false);
    } else {
      assert.equal(ui.select("#group-status").textContent, translate("web.group.rejected"));
      assert.equal(ui.select("#group-open").disabled, false);
      ui.select("#group-open").fire("click");
      await refresh();
      assert.equal(modal.open, true, "the same rejection must not close the reopened wizard");
    }
    const reads = () => ui.requests.filter(r => r.path === "/api/group").length;
    const before = reads();
    slow.resolve({});
    await tick();
    assert.equal(reads(), before, "late POST triggered another refresh");
  });
}

test("SSE shows pending requests before probes finish and preserves edits and cached names", async t => {
  const slow = deferred();
  const {ui, state, requests} = await groupFixture(t, {peers:[{...target, id:"B"}], live:() => slow.promise});
  const input = ui.select("#group-name");
  input.focus();
  input.value = "Draft";
  state.peers = [{...target, id:"B", name:"Updated"}];
  state.view = {...group, pending_requests:[{node_id:"node_0123456789", name:"C", endpoint:target.endpoint, request_id:"req"}]};
  ui.streams[0].dispatchEvent(new Event("refresh"));
  await tick();
  assert.equal(input.value, "Draft");
  assert.equal(ui.select("#group-requests").hidden, false);
  const banner = descendants(ui.select("#group-requests")).find(item => item.tagName === "SPAN");
  assert.ok(banner.textContent.includes("C · " + target.endpoint + " · 456789"));
  descendants(ui.select("#group-requests")).find(item => item.tagName === "BUTTON").fire("click");
  await tick();
  assert.deepEqual(requests("/api/group/join/decision")[0].body, {request_id:"req", reject:false});
  slow.resolve([{...target, id:"B"}]);
  await tick();
  ui.select("#nodes").children[1].fire("click");
  assert.equal(ui.select("#node-title").textContent, "Updated");
});

test("a remote access hint is read-only, directional, marked offline, and hidden if unknown", async t => {
  const peer = {...target, revision:"before", allow_chat:true, allow_execute:false};
  const peers = [
    {...peer, id:"one", info:{allow_chat:true, allow_execute:true}},
    {...peer, id:"two", online:false, info:{allow_chat:false, allow_execute:false}},
    {...peer, id:"three"},
    {...peer, id:"four", allow_chat:false, info:{allow_chat:true, allow_execute:false}},
  ];
  const {ui, requests} = await groupFixture(t, {peers});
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
  const {ui, requests} = await groupFixture(t, {peers:[peer]});
  ui.select("#nodes").children[1].fire("click");
  const control = ui.select("#peer-access");
  control.value = "execute";
  control.fire("change");
  ui.choose("cancel");
  await tick();
  assert.equal(requests("/api/peers").length, 0);
  assert.equal(control.value, "chat");
  control.value = "execute";
  control.fire("change");
  ui.choose("confirm");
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
  ui.choose("confirm");
  await tick();
  assert.deepEqual(requests("/api/group/remove")[0].body, {group_id:group.group_id, id:"other", revision:"after"});
  assert.equal(ui.select("#nodes").children.length, 1);
});

test("old tool grants stay local until the owner opts into remote decisions", async t => {
  const peer = {...target, id:"other", revision:"before", allow_chat:true, allow_execute:true};
  const {ui, requests} = await groupFixture(t, {peers:[peer]});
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

test("peer access and leave confirmations reject a superseded member or group", async t => {
  const peer = {...target, id:"other", revision:"before", allow_chat:true, allow_execute:false};
  const {ui, state, requests} = await groupFixture(t, {peers:[peer]});
  ui.select("#nodes").children[1].fire("click");
  const access = ui.select("#peer-access");
  access.value = "execute";
  access.fire("change");
  assert.equal(requests("/api/peers").length, 0);
  state.peers = [{...peer, revision:"after"}];
  ui.streams[0].dispatchEvent(new Event("refresh"));
  await tick();
  ui.choose("confirm");
  await tick();
  assert.equal(requests("/api/peers").length, 0);
  assert.equal(access.value, "chat");

  ui.select("#nodes").children[0].fire("click");
  ui.select("#group-leave").fire("click");
  state.view = {...group, group_id:"another-group", name:"Team"};
  ui.streams[0].dispatchEvent(new Event("refresh"));
  await tick();
  ui.choose("confirm");
  await tick();
  assert.equal(requests("/api/group/leave").length, 0);
});
