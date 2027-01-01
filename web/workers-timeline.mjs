import {TERMINAL_STATES} from "./sharedweb/workers-timeline-format.mjs";
import {createTurnDetails} from "./workers-turn-detail.mjs";
import {createTimelineView} from "./workers-turn-view.mjs";

export {TERMINAL_STATES, formatDuration, formatTurnTime, stateTone, turnStateLabel} from "./sharedweb/workers-timeline-format.mjs";
export {createWorkerSummaryUpdater, renderWorkerSummary} from "./workers-summary.mjs";
export {createLogRow, isPinnedToBottom} from "./workers-turn-logs.mjs";

const PAGE_SIZE = 20;

function startMs(item) {
  const ms = item?.started_at ? Date.parse(item.started_at) : NaN;
  return Number.isNaN(ms) ? 0 : ms;
}

function isOlder(a, b) {
  const ma = startMs(a);
  const mb = startMs(b);
  if (ma !== mb) return ma < mb;
  const qa = a.turn_seq || 0;
  const qb = b.turn_seq || 0;
  if (qa !== qb) return qa < qb;
  return (a.turn_id || "") < (b.turn_id || "");
}

// One controller per worker. Only matching query tokens can update the
// active filter, loaded pages and expansion state.
export function createTurnTimeline({api, workerID, onAction, isBusy = () => false, notice, copy, onCopyError, now = () => Date.now()}) {
  let filter = "all";
  let itemsFilter = "all";
  let queryEpoch = 0;
  let nextHeadSeq = 0;
  let appliedHeadSeq = 0;
  let items = [];
  let hasMore = false;
  let nextCursor = "";
  let initialized = false;
  let disposed = false;
  let loadingOlder = false;
  const seen = new Set();
  const expanded = new Set();

  const enc = encodeURIComponent;
  const details = createTurnDetails({api, guarded, render});
  const {loadDetail, loadMoreLogs, loadRest} = details;
  const view = createTimelineView({
    expanded, details, collapseAll, setFilter, loadOlder,
    now, isBusy, toggle, loadMoreLogs, loadRest, onAction,
    copy, onCopyError, notice, isDisposed: () => disposed,
  });

  async function loadExpanded(expectedEpoch = queryEpoch) {
    if (disposed || expectedEpoch !== queryEpoch) return;
    const targets = items.filter(x => expanded.has(x.turn_id));
    await Promise.all(targets.map(loadDetail));
  }

  // Merges the newest page into the loaded list only when it belongs to the
  // same filter, is not older than an already-applied head snapshot, and
  // overlaps with cached older pages; otherwise resets pagination to the new
  // head page cursor.
  async function applyFirstPage(res, token) {
    if (disposed) return;
    if (token && (token.epoch !== queryEpoch || token.filter !== filter || (token.headSeq && token.headSeq < appliedHeadSeq))) return;
    if (token?.headSeq) appliedHeadSeq = token.headSeq;
    const activeFilter = token?.filter || filter;
    const rawFirst = Array.isArray(res?.turns) ? res.turns : [];
    const first = rawFirst.filter(x => !x.worker_id || x.worker_id === workerID);
    const resHasMore = Boolean(res?.turns_has_more);
    const resNextCursor = res?.turns_next_cursor || "";

    let nextItems;
    let nextHasMore;
    let nextCur;
    if (itemsFilter !== activeFilter || !resHasMore || !first.length || !items.length) {
      nextItems = first;
      nextHasMore = resHasMore && first.length > 0;
      nextCur = nextHasMore ? resNextCursor : "";
    } else {
      const firstIDs = new Set(first.map(x => x.turn_id));
      const hasOverlap = items.some(x => firstIDs.has(x.turn_id));
      if (hasOverlap) {
        const oldestFirst = first[first.length - 1];
        const tail = items.filter(x => !firstIDs.has(x.turn_id) && isOlder(x, oldestFirst));
        nextItems = first.concat(tail);
        nextHasMore = tail.length > 0 ? hasMore : resHasMore;
        nextCur = tail.length > 0 ? nextCursor : resNextCursor;
      } else {
        nextItems = first;
        nextHasMore = resHasMore;
        nextCur = resNextCursor;
      }
    }

    if (token && (token.epoch !== queryEpoch || token.filter !== filter)) return;
    items = nextItems;
    itemsFilter = activeFilter;
    hasMore = nextHasMore;
    nextCursor = nextCur;
    if (!initialized) {
      if (items.length > 0) {
        initialized = true;
        const target = items.find(x => !TERMINAL_STATES.has(x.state)) || items[0];
        if (target) expanded.add(target.turn_id);
      }
    } else {
      for (const x of first) {
        if (!seen.has(x.turn_id) && !TERMINAL_STATES.has(x.state)) expanded.add(x.turn_id);
      }
    }
    for (const x of items) seen.add(x.turn_id);
    await loadExpanded(token?.epoch ?? queryEpoch);
  }

  async function guarded(fn) {
    try {
      await fn();
    } catch (err) {
      if (!disposed) notice?.(err);
    }
    if (!disposed) render();
  }

  function toggle(id) {
    if (expanded.has(id)) {
      expanded.delete(id);
      render();
      return;
    }
    expanded.add(id);
    const item = items.find(x => x.turn_id === id);
    if (item) void guarded(() => loadDetail(item));
    else render();
  }

  function collapseAll() {
    let changed = false;
    for (const x of items) {
      if (expanded.delete(x.turn_id)) changed = true;
    }
    if (changed) render();
  }

  function setFilter(next) {
    if (next === filter || disposed) return;
    filter = next;
    const myEpoch = ++queryEpoch;
    const token = {filter: next, epoch: myEpoch, headSeq: ++nextHeadSeq};
    loadingOlder = false;
    if (itemsFilter !== next) {
      items = [];
      hasMore = false;
      nextCursor = "";
      itemsFilter = next;
    }
    const {root} = view;
    const scroller = root.parentElement;
    if (scroller && typeof scroller.scrollTop === "number" && typeof root.offsetTop === "number" && scroller.scrollTop > root.offsetTop) {
      scroller.scrollTop = root.offsetTop;
    }
    render();
    void guarded(async () => {
      const q = next !== "all" ? `&filter=${enc(next)}` : "";
      const res = await api(`/api/workers/turns?worker_id=${enc(workerID)}&limit=${PAGE_SIZE}${q}`);
      await applyFirstPage({
        turns: res?.items,
        turns_has_more: res?.has_more,
        turns_next_cursor: res?.next_cursor,
      }, token);
    });
  }

  function loadOlder() {
    if (loadingOlder || !nextCursor) return;
    loadingOlder = true;
    const myEpoch = queryEpoch;
    const activeFilter = filter;
    const cursorUsed = nextCursor;
    render();
    void guarded(async () => {
      try {
        const q = activeFilter !== "all" ? `&filter=${enc(activeFilter)}` : "";
        const res = await api(`/api/workers/turns?worker_id=${enc(workerID)}&limit=${PAGE_SIZE}&cursor=${enc(cursorUsed)}${q}`);
        if (disposed || myEpoch !== queryEpoch || filter !== activeFilter || itemsFilter !== activeFilter || nextCursor !== cursorUsed) return;
        const known = new Set(items.map(x => x.turn_id));
        for (const x of Array.isArray(res.items) ? res.items : []) {
          if (x.worker_id && x.worker_id !== workerID) continue;
          if (!known.has(x.turn_id)) items.push(x);
          seen.add(x.turn_id);
        }
        hasMore = Boolean(res.has_more);
        nextCursor = res.next_cursor || "";
      } finally {
        if (myEpoch === queryEpoch) loadingOlder = false;
      }
    });
  }

  function render(force = false) {
    if (!disposed) view.render({items, filter, hasMore, nextCursor, loadingOlder}, force);
  }

  return {
    root: view.root,
    workerID,
    filter: () => filter,
    queryToken: () => ({filter, epoch: queryEpoch, headSeq: ++nextHeadSeq}),
    invalidateLocale: view.invalidateLocale,
    applyFirstPage,
    render,
    hasActive: () => items.some(x => !TERMINAL_STATES.has(x.state)),
    turnCount: () => items.length,
    dispose: () => { disposed = true; },
  };
}
