import test from "node:test";
import assert from "node:assert/strict";
import {
  createRequestGuard,
  createSerialQueue,
  createSettingsTracker,
  isRevisionConflict,
} from "../web/settings-async.mjs";
import {deferred, tick} from "./web-fixture.mjs";

test("createRequestGuard tracks monotonic generations and invalidates superseded, invalidated, or ended sessions", () => {
  let scope = {active: true};
  const guard = createRequestGuard(() => scope);

  assert.equal(guard.current(), 0);
  const g1 = guard.next();
  assert.equal(g1, 1);
  assert.equal(guard.current(), 1);
  assert.equal(guard.isAlive(scope, g1), true);
  assert.equal(guard.isAlive(g1), true);

  // Superseding with next() invalidates g1.
  const g2 = guard.next();
  assert.equal(g2, 2);
  assert.equal(guard.isAlive(scope, g1), false);
  assert.equal(guard.isAlive(scope, g2), true);

  // invalidate() invalidates g2 without requiring a new request.
  const g3 = guard.invalidate();
  assert.equal(g3, 3);
  assert.equal(guard.isAlive(scope, g2), false);
  assert.equal(guard.isAlive(scope, g3), true);

  // Deactivating the captured scope kills isAlive even if a new session later starts.
  const oldScope = scope;
  const g4 = guard.next();
  assert.equal(guard.isAlive(oldScope, g4), true);
  oldScope.active = false;
  scope = {active: true};
  assert.equal(guard.isAlive(oldScope, g4), false);
  assert.equal(guard.isAlive(scope, g4), true);
  assert.equal(guard.isAlive(null, g4), false);
  assert.equal(guard.isAlive(undefined, g4), false);
});

test("isRevisionConflict recognizes revision conflict shapes and rejects unrelated 409 errors", () => {
  assert.equal(isRevisionConflict({code: "revision_conflict"}), true);
  assert.equal(isRevisionConflict({status: 409, details: {code: "revision_conflict"}}), true);
  assert.equal(isRevisionConflict({code: "conflict", messageKey: ""}), true);
  assert.equal(isRevisionConflict({status: 409, rawMessage: "conflict: settings changed"}), true);
  assert.equal(isRevisionConflict({status: 409, message: "Conflict: stale revision"}), true);
  assert.equal(
    isRevisionConflict({messageKey: "err.web_search.conflict"}, ["err.web_search.conflict"]),
    true,
  );
  assert.equal(
    isRevisionConflict({status: 409, details: {message_key: "err.workspace.conflict"}}, "err.workspace.conflict"),
    true,
  );

  // Non-revision 409 errors must NOT be misclassified as revision conflicts.
  assert.equal(
    isRevisionConflict({status: 409, code: "conflict", messageKey: "err.role.name_duplicate"}, ["err.role.revision_conflict"]),
    false,
  );
  assert.equal(
    isRevisionConflict({status: 409, messageKey: "err.conv.busy_before_model_settings"}, ["err.workspace.conflict"]),
    false,
  );
  assert.equal(
    isRevisionConflict({status: 409, details: {code: "dev_worker_confirmation_required"}}),
    false,
  );
  assert.equal(isRevisionConflict({status: 409, rawMessage: "busy"}), false);
  assert.equal(isRevisionConflict({status: 500, code: "internal"}), false);
  assert.equal(isRevisionConflict(null), false);
  assert.equal(isRevisionConflict(undefined), false);
  assert.equal(isRevisionConflict("conflict"), false);
});

test("createSerialQueue executes tasks strictly in FIFO order even after rejections", async () => {
  const enqueue = createSerialQueue();
  const order = [];
  const firstGate = deferred();

  const p1 = enqueue(async () => {
    order.push("start-1");
    await firstGate.promise;
    order.push("fail-1");
    throw new Error("boom");
  });
  const p2 = enqueue(async () => {
    order.push("run-2");
    return "ok-2";
  });

  await tick();
  assert.deepEqual(order, ["start-1"]);
  firstGate.resolve();
  await assert.rejects(p1, /boom/);
  assert.equal(await p2, "ok-2");
  assert.deepEqual(order, ["start-1", "fail-1", "run-2"]);
});

test("createSettingsTracker guards loads, saves, superseding, and reset", async () => {
  const scope = {active: true};
  const tracker = createSettingsTracker(() => scope);
  const firstLoad = deferred();
  const secondLoad = deferred();
  const events = [];

  const r1 = tracker.runGuardedLoad({
    before: ({gen}) => events.push(`load-start:${gen}`),
    load: () => firstLoad.promise,
    onSuccess: (val) => events.push(`load-ok:${val}`),
    onSettled: () => events.push("load-settled-1"),
  });
  assert.equal(tracker.isPending(), true);

  // While load 1 is pending, a save is skipped.
  const skipped = await tracker.runGuardedSave({
    save: () => { events.push("should-not-run"); },
  });
  assert.equal(skipped.skipped, true);

  // Supersede with load 2; resolving load 1 must NOT apply or clear pending.
  const r2 = tracker.runGuardedLoad({
    before: ({gen}) => events.push(`load-start:${gen}`),
    load: () => secondLoad.promise,
    onSuccess: (val) => events.push(`load-ok:${val}`),
    onSettled: () => events.push("load-settled-2"),
  });
  firstLoad.resolve("stale-value");
  assert.deepEqual(await r1, {stale: true, gen: 1});
  assert.equal(tracker.isPending(), true);

  secondLoad.resolve("fresh-value");
  const res2 = await r2;
  assert.equal(res2.stale, false);
  assert.equal(res2.ok, true);
  assert.equal(res2.value, "fresh-value");
  assert.equal(tracker.isPending(), false);
  assert.deepEqual(events, ["load-start:1", "load-start:2", "load-ok:fresh-value", "load-settled-2"]);

  // Reset mid-save clears pending and ignores the late save settlement.
  const saveGate = deferred();
  const savePromise = tracker.runGuardedSave({
    save: () => saveGate.promise,
    onSuccess: () => events.push("stale-save-applied"),
    onSettled: () => events.push("stale-save-settled"),
  });
  assert.equal(tracker.isPending(), true);
  tracker.reset();
  assert.equal(tracker.isPending(), false);
  saveGate.resolve("late-save");
  assert.equal((await savePromise).stale, true);
  assert.deepEqual(events, ["load-start:1", "load-start:2", "load-ok:fresh-value", "load-settled-2"]);
});
