import test from "node:test";
import assert from "node:assert/strict";
import {workerSelection} from "../web/workers-selection.mjs";
import {domFixture, deferred, tick} from "./web-fixture.mjs";
import {setLocale, t as translate} from "../web/sharedweb/i18n.mjs";

function makeWorkers(count, overrides = {}) {
  return Array.from({length: count}, (_, index) => ({
    worker_id: `wkr_${index}`,
    alias: `worker-${index}`,
    state: overrides[index] || "idle",
  }));
}

function harness(t, size = 3, {managing = true, states = {}} = {}) {
  const dom = domFixture();
  globalThis.document = dom.document;
  for (const id of [
    "#workers-manage",
    "#workers-selection",
    "#workers-select-all",
    "#workers-selection-count",
    "#workers-archive-selected",
    "#workers-archive-results",
    "#workers-list",
  ]) {
    dom.select(id);
  }
  let workers = makeWorkers(size, states);
  let locked = false;
  let confirms = true;
  let active = true;
  let handler;
  const requests = [];
  const closed = [];
  const prompts = [];

  const selection = workerSelection({
    post: async (path, body) => {
      requests.push({path, body});
      return handler(body);
    },
    confirm: message => {
      prompts.push(message);
      return confirms;
    },
    locked: () => locked,
    lock: value => {
      locked = value;
    },
    active: () => active,
    archived: ids => {
      closed.push(...ids);
      const set = new Set(ids);
      workers = workers.filter(w => !set.has(w.worker_id));
      selection.sync(workers);
    },
    settled: async () => {},
  });

  function render() {
    selection.sync(workers);
    dom.select("#workers-list").replaceChildren(...workers.map(w => selection.checkbox(w)));
  }
  function all(checked = true) {
    dom.select("#workers-select-all").checked = checked;
    selection.selectAll();
  }
  function toggle(index, checked = true) {
    const input = dom.select("#workers-list").children[index];
    input.checked = checked;
    input.fire("change");
  }

  handler = body => ({
    results: body.items.map(item => ({operation_id: item.operation_id, receipt: {state: "completed"}})),
  });
  if (managing) selection.toggle();
  render();
  t.after(() => {
    selection.stop();
    delete globalThis.document;
    setLocale("en-US");
  });
  return {
    ...dom,
    selection,
    requests,
    closed,
    prompts,
    render,
    all,
    toggle,
    setWorkers: next => {
      workers = next;
      render();
    },
    setHandler: value => {
      handler = value;
    },
    confirm: value => {
      confirms = value;
    },
    active: value => {
      active = value;
    },
  };
}

test("only idle workers are selectable, select-all/indeterminate/leave behave cleanly", async t => {
  const h = harness(t, 4, {
    managing: false,
    states: {1: "running", 2: "reconciliation_required", 3: "closed"},
  });
  assert.equal(h.select("#workers-selection").hidden, true);
  assert.equal(h.select("#workers-list").children[0].hidden, true);
  assert.equal(h.select("#workers-manage").className, "secondary");

  h.all();
  await h.selection.submit();
  assert.equal(h.requests.length, 0);

  h.selection.toggle();
  assert.equal(h.select("#workers-manage").className, "");
  assert.equal(h.select("#workers-list").children[0].disabled, false);
  assert.equal(h.select("#workers-list").children[1].disabled, true);
  assert.equal(h.select("#workers-list").children[2].disabled, true);
  assert.equal(h.select("#workers-list").children[3].disabled, true);

  // Attempting to check non-idle worker does not change selection.
  h.toggle(1, true);
  assert.equal(h.select("#workers-archive-selected").disabled, true);

  // Check idle worker then leave manage -> selection cleared.
  h.toggle(0, true);
  h.selection.leave();
  h.selection.toggle();
  assert.equal(h.select("#workers-list").children[0].checked, false);
  assert.equal(h.select("#workers-archive-selected").disabled, true);

  // Select all only selects the 1 idle worker.
  h.all(true);
  assert.equal(h.select("#workers-select-all").checked, true);
  assert.equal(h.select("#workers-select-all").indeterminate, false);
  assert.equal(h.select("#workers-selection-count").textContent, translate("web.workers.selected_count", {count: 1}));

  h.all(false);
  assert.equal(h.select("#workers-archive-selected").disabled, true);

  h.all(true);
  await h.selection.submit();
  assert.deepEqual(h.closed, ["wkr_0"]);
  assert.equal(h.requests[0].path, "/api/workers/close-batch");
  assert.equal(h.requests[0].body.items.length, 1);
  assert.equal(h.select("#workers-archive-results").children.length, 0);
  assert.equal(h.select("#workers-archive-results").hidden, true);
});

test("all non-idle list disables select-all and confirmation cancel does not submit", async t => {
  const h = harness(t, 2, {states: {0: "running", 1: "closed"}});
  assert.equal(h.select("#workers-select-all").disabled, true);

  const h2 = harness(t, 2);
  h2.toggle(0, true);
  assert.equal(h2.select("#workers-select-all").indeterminate, true);
  h2.confirm(false);
  await h2.selection.submit();
  assert.equal(h2.requests.length, 0);
  assert.equal(h2.select("#workers-list").children[0].checked, true);
});

test("chunking >32 idle workers, partial failure localization, and stable result DOM", async t => {
  const h = harness(t, 70);
  h.all();
  h.setHandler(({items}) => ({
    results: items.map(item => item.worker_id === "wkr_20"
      ? {receipt: {state: "rejected"}, error: {code: "worker_busy", message: "Cancel active turn before closing worker"}}
      : {receipt: {state: "completed"}}),
  }));
  await h.selection.submit();
  assert.deepEqual(h.requests.map(r => r.body.items.length), [32, 32, 6]);
  assert.equal(h.closed.length, 69);
  assert.equal(h.select("#workers-selection-count").textContent, translate("web.workers.selected_count", {count: 1}));
  assert.equal(h.select("#workers-archive-results").children.length, 1);
  assert.match(h.select("#workers-archive-results").children[0].textContent, /^worker-20:/);
  assert.ok(h.select("#workers-archive-results").children[0].textContent.includes(translate("web.workers.archive_err_busy")));

  const resultNode = h.select("#workers-archive-results").children[0];
  h.selection.paint();
  assert.equal(h.select("#workers-archive-results").children[0], resultNode, "background updates keep result DOM node stable");
});

test("transport failure stops later chunks and retry reuses original operation_id", async t => {
  const h = harness(t, 35);
  h.all();
  const pending = deferred();
  h.setHandler(() => pending.promise);
  const first = h.selection.submit();
  await tick();

  // Cannot leave management while running.
  h.selection.toggle();
  assert.equal(h.select("#workers-selection").hidden, false);
  await h.selection.submit();
  assert.equal(h.requests.length, 1);

  pending.reject(new Error("lost response"));
  await first;
  assert.equal(h.requests.length, 1);
  assert.equal(h.closed.length, 0);
  const paragraphs = h.select("#workers-archive-results").children.filter(c => c.tagName === "P");
  assert.equal(paragraphs.length, 35);
  assert.ok(paragraphs[34].textContent.includes(translate("web.workers.archive_not_sent")));
  const retryButton = h.select("#workers-archive-results").children.find(c => c.tagName === "BUTTON");
  assert.ok(retryButton && !retryButton.disabled);

  // Leaving and re-entering keeps pending operation_ids for explicit retry.
  h.selection.leave();
  h.selection.toggle();
  h.all();
  h.setHandler(({items}) => ({results: items.map(() => ({receipt: {state: "completed"}}))}));
  await h.selection.submit();
  assert.deepEqual(h.requests[0].body.items, h.requests[1].body.items);
  assert.equal(h.closed.length, 35);
  assert.equal(h.select("#workers-archive-results").children.length, 0);
  assert.equal(h.select("#workers-archive-results").hidden, true);
});

test("retryPending checks lost-reply items even after workers leave active list and localizes expired/unknown errors", async t => {
  const h = harness(t, 2);
  h.toggle(0);
  h.setHandler(() => {
    throw new Error("lost reply");
  });
  await h.selection.submit();
  assert.equal(h.requests.length, 1);

  // Simulate server having already archived wkr_0 so list sync removes it.
  h.setWorkers([{worker_id: "wkr_1", alias: "worker-1", state: "idle"}]);
  assert.equal(h.select("#workers-archive-selected").disabled, true);
  const retryButton = h.select("#workers-archive-results").children.find(c => c.tagName === "BUTTON");
  assert.ok(retryButton && !retryButton.disabled);

  // First retry check receives result_unknown / operation_expired and relocalizes cleanly.
  h.setHandler(() => ({
    results: [{error: {code: "operation_expired", message: "Operation expired"}}],
  }));
  retryButton.fire("click");
  await tick();
  assert.equal(h.requests.length, 2);
  assert.deepEqual(h.requests[1].body.items, h.requests[0].body.items);
  for (const locale of ["zh-CN", "en-US"]) {
    setLocale(locale);
    h.selection.paint();
    const p = h.select("#workers-archive-results").children.find(c => c.tagName === "P");
    assert.ok(p.textContent.startsWith("worker-0: "));
    assert.ok(p.textContent.includes(translate("web.workers.archive_err_expired")));
  }

  // Test result_unknown keeps retry check button available until completed.
  h.toggle(0); // wkr_1 (now index 0)
  h.setHandler(() => ({
    results: [{receipt: {state: "unknown"}, error: {code: "result_unknown"}}],
  }));
  await h.selection.submit();
  for (const locale of ["zh-CN", "en-US"]) {
    setLocale(locale);
    h.selection.paint();
    const p = h.select("#workers-archive-results").children.find(c => c.tagName === "P");
    assert.ok(p.textContent.includes(translate("web.workers.archive_err_result_unknown")));
  }
  const retryBtn2 = h.select("#workers-archive-results").children.find(c => c.tagName === "BUTTON");
  assert.ok(retryBtn2);
  h.setHandler(() => ({results: [{receipt: {state: "completed"}}]}));
  retryBtn2.fire("click");
  await tick();
  assert.equal(h.select("#workers-archive-results").hidden, true);
});

test("retrying pending preserves prior rejected and not_sent items, new submit preserves pending names, and cancelled errors localize", async t => {
  // 1. Multi-chunk: chunk 1 has rejected, chunk 2 loses reply (pending), chunk 3 is not_sent.
  const h = harness(t, 65);
  h.all();
  let callIndex = 0;
  h.setHandler(({items}) => {
    callIndex++;
    if (callIndex === 1) {
      return {
        results: items.map(item => item.worker_id === "wkr_0"
          ? {receipt: {state: "rejected"}, error: {code: "worker_busy"}}
          : {receipt: {state: "completed"}}),
      };
    }
    throw new Error("chunk 2 lost");
  });
  await h.selection.submit();

  const retryBtn = h.select("#workers-archive-results").children.find(c => c.tagName === "BUTTON");
  assert.ok(retryBtn);
  h.setHandler(({items}) => ({
    results: items.map(item => item.worker_id === "wkr_32"
      ? {receipt: {state: "rejected", code: "cancelled"}, error: {code: "cancelled", message: "The original operation was rejected"}}
      : {receipt: {state: "completed"}}),
  }));
  retryBtn.fire("click");
  await tick();
  await tick();

  // chunk 1 rejected (wkr_0), chunk 2 cancelled (wkr_32), and chunk 3 not_sent (wkr_64) are all preserved.
  const texts = h.select("#workers-archive-results").children
    .filter(c => c.tagName === "P")
    .map(p => p.textContent);
  assert.equal(texts.length, 3);
  assert.ok(texts[0].includes("worker-0: ") && texts[0].includes(translate("web.workers.archive_err_busy")));
  assert.ok(texts[1].includes("worker-64: ") && texts[1].includes(translate("web.workers.archive_not_sent")));
  assert.ok(texts[2].includes("worker-32: ") && texts[2].includes(translate("web.workers.archive_err_cancelled")));

  for (const locale of ["zh-CN", "en-US"]) {
    setLocale(locale);
    h.selection.paint();
    const cancelledRow = h.select("#workers-archive-results").children
      .filter(c => c.tagName === "P")
      .find(p => p.textContent.startsWith("worker-32: "));
    assert.ok(cancelledRow.textContent.includes(translate("web.workers.archive_err_cancelled")));
  }

  // 2. Existing pending item keeps its name/entry when a different worker is newly submitted.
  const h2 = harness(t, 2);
  h2.toggle(0);
  h2.setHandler(() => { throw new Error("lost"); });
  await h2.selection.submit();
  h2.toggle(0, false);
  h2.toggle(1, true);
  h2.setHandler(({items}) => ({results: items.map(() => ({receipt: {state: "completed"}}))}));
  await h2.selection.submit();

  const h2Texts = h2.select("#workers-archive-results").children
    .filter(c => c.tagName === "P")
    .map(p => p.textContent);
  assert.equal(h2Texts.length, 1);
  assert.ok(h2Texts[0].startsWith("worker-0: "));
  assert.ok(h2.select("#workers-archive-results").children.some(c => c.tagName === "BUTTON"));
});

test("locale switch preserves selection/errors and teardown ignores late results", async t => {
  const h = harness(t, 2);
  h.toggle(1);
  h.render();
  for (const locale of ["zh-CN", "en-US"]) {
    setLocale(locale);
    h.selection.paint();
    assert.equal(h.select("#workers-selection-count").textContent, translate("web.workers.selected_count", {count: 1}));
    assert.equal(h.select("#workers-list").children[1].checked, true);
    assert.equal(
      h.select("#workers-list").children[1].getAttribute("aria-label"),
      translate("web.workers.select_worker", {name: "worker-1"}),
    );
  }
  const pending = deferred();
  h.setHandler(() => pending.promise);
  const sending = h.selection.submit();
  await tick();
  h.selection.stop();
  pending.resolve({results: [{receipt: {state: "completed"}}]});
  await sending;
  assert.equal(h.closed.length, 0);
});

test("async archive confirmation rechecks idle state, selected revisions and current selection", async t => {
  const h = harness(t, 3);
  for (const change of ["revision", "state", "selection", "leave"]) {
    h.setWorkers(makeWorkers(3));
    h.all(false);
    h.toggle(0);
    const gate = deferred();
    h.confirm(gate.promise);
    const submitting = h.selection.submit();
    await h.selection.submit();
    const rows = makeWorkers(3);
    if (change === "revision") rows[0].updated_at = "2027-03-15T15:00:00Z";
    if (change === "state") rows[0].state = "running";
    if (change === "selection") h.toggle(1);
    if (change === "leave") h.selection.leave();
    h.setWorkers(rows);
    gate.resolve(true);
    await submitting;
    assert.equal(h.requests.length, 0, change);
  }
  assert.equal(h.prompts.length, 4, "double click does not open another confirmation");
});

test("archive prompt leaves unrelated workers free to change, and cancellation never posts", async t => {
  const h = harness(t);
  h.toggle(1);
  h.confirm(Promise.resolve(false));
  await h.selection.submit();
  assert.equal(h.requests.length, 0);
  const gate = deferred();
  h.confirm(gate.promise);
  const submitting = h.selection.submit();
  h.setWorkers(makeWorkers(3, {2: "running"}).reverse());
  gate.resolve(true);
  await submitting;
  assert.deepEqual(h.closed, ["wkr_1"]);
});
