import {TERMINAL_STATES} from "./workers-timeline-format.mjs";
import {appendLogs, readTurnLogs} from "./workers-turn-logs.mjs";

const RESULT_PAGE_BYTES = 32 << 10;
const enc = encodeURIComponent;

function pageState(page) {
  if (!page) return null;
  const expired = Boolean(page.expired);
  const complete = page.complete !== false;
  return {
    text: page.text || "",
    complete: expired || complete,
    reachedEnd: !expired && complete,
    nextCursor: expired ? "" : (page.next_cursor || ""),
    expired,
    isFallbackPreview: false,
    partial: Boolean(page.partial),
    partialOutput: page.partial_output || "",
    loading: false,
  };
}

function markPageExpired(page) {
  page.expired = true;
  page.complete = true;
  page.nextCursor = "";
}

function samePageContent(a, b) {
  if (a === b) return true;
  if (!a || !b) return false;
  return a.text === b.text
    && a.complete === b.complete
    && a.nextCursor === b.nextCursor
    && a.expired === b.expired
    && a.partial === b.partial
    && a.partialOutput === b.partialOutput;
}

function sameVCS(a, b) {
  if (a === b) return true;
  if (!a || !b) return false;
  return JSON.stringify(a) === JSON.stringify(b);
}

function turnBodyChanged(prev, next) {
  if (prev === next) return false;
  if (!prev || !next) return true;
  return prev.state !== next.state
    || (prev.error_message || "") !== (next.error_message || "")
    || (prev.partial_output || "") !== (next.partial_output || "")
    || (prev.prompt_bytes || 0) !== (next.prompt_bytes || 0)
    || !sameVCS(prev.baseline_vcs, next.baseline_vcs)
    || !sameVCS(prev.after_vcs, next.after_vcs);
}

function fetchIncrementalLogs(api, id, d) {
  if (d.logsPromise) return d.logsPromise;
  d.logsLoading = true;
  d.logsPromise = (async () => {
    try {
      const res = await readTurnLogs(api, id, d.lastSeq);
      if (res.turn) {
        if (turnBodyChanged(d.turn, res.turn)) d.bodyRev++;
        d.turn = res.turn;
      }
      appendLogs(d, res.entries, res.has_more);
      if (res.result) {
        const nextRes = pageState(res.result);
        if (nextRes) {
          if (!d.result) {
            d.result = nextRes;
            d.bodyRev++;
          } else if (nextRes.expired && !d.result.expired) {
            markPageExpired(d.result);
            d.bodyRev++;
          } else if (!d.result.loading && !d.result.expired && d.result.text.length < nextRes.text.length && !samePageContent(d.result, nextRes)) {
            d.result = nextRes;
            d.bodyRev++;
          }
        }
      }
    } finally {
      d.logsLoading = false;
      d.logsPromise = null;
    }
  })();
  return d.logsPromise;
}

function loadInitialDetail(api, item, d) {
  const id = item.turn_id;
  const promptBytes = item.prompt_bytes || d.turn?.prompt_bytes || 0;
  if (d.logsPromise) return d.logsPromise;
  d.logsLoading = true;
  d.logsPromise = (async () => {
    try {
      const [res, prompt] = await Promise.all([
        readTurnLogs(api, id),
        promptBytes > 0 && !d.prompt
          ? api(`/api/workers/result?turn_id=${enc(id)}&part=prompt&max_bytes=${RESULT_PAGE_BYTES}`)
          : Promise.resolve(null),
      ]);
      d.turn = res.turn || item;
      d.logs = Array.isArray(res.entries) ? res.entries : [];
      d.lastSeq = d.logs.length ? (d.logs[d.logs.length - 1].seq || 0) : 0;
      d.logsHasMore = Boolean(res.has_more);
      d.result = pageState(res.result);
      if (prompt) d.prompt = pageState(prompt);
      d.loaded = true;
      d.bodyRev++;
    } finally {
      d.logsLoading = false;
      d.logsPromise = null;
    }
  })();
  return d.logsPromise;
}

// Each timeline has its own cache. Initial reads and incremental polls share
// one pending log request per turn, including the answer preview it returns.
export function createTurnDetails({api, guarded, render}) {
  const details = new Map();

  function detailFor(id) {
    let d = details.get(id);
    if (!d) {
      d = {
        turn: null,
        logs: [],
        lastSeq: 0,
        logsHasMore: false,
        logsLoading: false,
        logsPromise: null,
        result: null,
        prompt: null,
        loaded: false,
        logsOpen: null,
        bodyRev: 0,
      };
      details.set(id, d);
    }
    return d;
  }

  async function loadDetail(item) {
    const id = item.turn_id;
    const d = detailFor(id);
    if (!d.loaded) return loadInitialDetail(api, item, d);
    const stale = !TERMINAL_STATES.has(d.turn?.state || "") || d.turn?.state !== item.state || d.logsHasMore;
    if (!stale) return;
    await fetchIncrementalLogs(api, id, d);
  }

  function loadMoreLogs(id) {
    const d = details.get(id);
    if (!d || !d.logsHasMore || d.logsLoading) return;
    void guarded(async () => {
      const p = fetchIncrementalLogs(api, id, d);
      render();
      await p;
    });
  }

  function loadRest(id, part) {
    const d = details.get(id);
    const page = part === "prompt" ? d?.prompt : d?.result;
    if (!page || page.complete || !page.nextCursor || page.loading) return;
    const cursor = page.nextCursor;
    page.loading = true;
    d.bodyRev++;
    render();
    void guarded(async () => {
      try {
        const q = part === "prompt" ? "&part=prompt" : "";
        const res = await api(`/api/workers/result?turn_id=${enc(id)}${q}&cursor=${enc(cursor)}&max_bytes=${RESULT_PAGE_BYTES}`);
        if (res.text) page.text += res.text;
        if (!res.expired && res.complete !== false) page.reachedEnd = true;
        if (res.expired || page.expired) {
          markPageExpired(page);
        } else {
          page.complete = res.complete !== false;
          page.nextCursor = res.next_cursor || "";
        }
      } finally {
        page.loading = false;
        d.bodyRev++;
      }
    });
  }

  return {get: id => details.get(id), loadDetail, loadMoreLogs, loadRest};
}
