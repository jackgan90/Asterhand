import {node} from "../sharedweb/ui.mjs";
import {t} from "../sharedweb/i18n.mjs";
import {renderWorkerMarkdownBlock} from "../sharedweb/workers-markdown.mjs";
import {formatLogTime} from "../sharedweb/workers-timeline-format.mjs";
import {actionMergeKey, createActionItem, isActiveActionStatus, mergeEntryIntoAction, resolveActionPresentation, summarizeActionGroup} from "../sharedweb/workers-action-log.mjs";
import {isToolGroupEntry} from "./desktop-panel-stream.mjs";

/**
 * @typedef {import("../../types/workers.d.ts").PanelCommentary} PanelCommentary
 * @typedef {import("../../types/workers.d.ts").WorkerActionItem} WorkerActionItem
 * @typedef {import("../../types/workers.d.ts").WorkerLogEntry} WorkerLogEntry
 */

/**
 * Inserts a DOM element before `refChild` (or appends when `refChild` is null),
 * working in both standard browsers and minimal unit-test DOM shims.
 * @param {HTMLElement} parent
 * @param {HTMLElement} child
 * @param {HTMLElement | null | undefined} refChild
 */
function insertChildBefore(parent, child, refChild) {
  if (!refChild) { parent.append(child); return; }
  if (typeof parent.insertBefore === "function") { parent.insertBefore(child, refChild); return; }
  const siblings = [...parent.children].filter(el => el !== child);
  const idx = siblings.indexOf(refChild);
  if (idx < 0) { parent.append(child); return; }
  siblings.splice(idx, 0, child);
  parent.replaceChildren(...siblings);
}

/**
 * @param {WorkerLogEntry} entry
 * @param {PanelCommentary | undefined} commentary
 * @param {Record<string, any>} copyOptions
 */
export function renderInlineEvent(entry, commentary, copyOptions) {
  const row = node("div", null, "event");
  row.dataset.seq = String(entry.seq);
  const when = node("time", formatLogTime(entry.timestamp));
  if (entry.kind === "commentary") {
    row.classList.add("commentary");
    row.append(node("small", t("web.desktop_panel.commentary")), when,
      renderWorkerMarkdownBlock(commentary?.text || entry.summary || "", "", copyOptions));
    if (commentary?.truncated || (entry.truncated && !commentary)) {
      row.append(node("small", t("web.desktop_panel.truncated")));
    }
  } else {
    row.append(node("code", entry.kind || "steer"), when, node("pre", entry.summary || ""));
  }
  return row;
}

/**
 * Updates an action row DOM element in place with the latest merged action
 * presentation (tone, status tag, exit code, start time, and merged summary).
 * @param {HTMLElement} row
 * @param {WorkerActionItem} action
 * @param {{turnState: string, hasMoreForward: boolean, harnessID?: string}} stateOpts
 */
export function patchActionRow(row, action, stateOpts) {
  const pres = resolveActionPresentation(action, stateOpts);
  const seqStr = String(action.firstSeq);
  if (row.dataset.seq !== seqStr) row.dataset.seq = seqStr;
  if (row.dataset.actionKey !== action.key) row.dataset.actionKey = action.key;
  if (pres.tone) {
    if (row.dataset.tone !== pres.tone) row.dataset.tone = pres.tone;
  } else if ("tone" in row.dataset) {
    delete row.dataset.tone;
  }

  const tagParts = [action.kind || "tool"];
  if (pres.statusLabel) tagParts.push(pres.statusLabel);
  if (pres.exitCode !== null) tagParts.push(t("web.desktop_panel.exit", {code: String(pres.exitCode)}));
  const tagText = tagParts.join(" · ");

  /** @type {any} */
  const host = row;
  if (!host._actionTag || !host._actionTime || !host._actionPre) {
    host._actionTag = node("code", tagText);
    host._actionTime = node("time", pres.timeText);
    host._actionPre = node("pre", pres.displaySummary);
    row.replaceChildren(host._actionTag, host._actionTime, host._actionPre);
    return row;
  }
  if (host._actionTag.textContent !== tagText) host._actionTag.textContent = tagText;
  if (host._actionTime.textContent !== pres.timeText) host._actionTime.textContent = pres.timeText;
  if (host._actionPre.textContent !== pres.displaySummary) host._actionPre.textContent = pres.displaySummary;
  return row;
}

/**
 * Collapsible container for a consecutive run of merged logical actions.
 * Collapsed by default; preserves open state and item DOM references across
 * incremental updates, reverse pagination repositioning, and locale switches.
 */
function createToolGroup() {
  const details = /** @type {HTMLDetailsElement} */ (node("details", null, "tool-group"));
  const summary = node("summary", null, "tool-group-summary");
  const caret = node("span", null, "tool-group-caret");
  caret.setAttribute("aria-hidden", "true");
  const label = node("span", null, "tool-group-label");
  summary.append(caret, label);
  const body = node("div", null, "tool-group-body");
  details.append(summary, body);
  /** @type {Array<{key: string, action: WorkerActionItem, row: HTMLElement}>} */
  const items = [];

  function syncTooltip() {
    summary.title = t(details.open ? "web.desktop_panel.action_group_collapse" : "web.desktop_panel.action_group_expand");
  }

  /** @param {{turnState: string, hasMoreForward: boolean, harnessID?: string}} stateOpts */
  function refresh(stateOpts) {
    const meta = summarizeActionGroup(items.map(x => x.action), stateOpts);
    if (meta.tone) details.dataset.tone = meta.tone;
    else delete details.dataset.tone;
    const args = meta.activityKey ? {...meta.args, activity: t(meta.activityKey)} : meta.args;
    const text = t(meta.key, args);
    if (label.textContent !== text) label.textContent = text;
    syncTooltip();
  }

  /** @param {{key: string, action: WorkerActionItem, row: HTMLElement}} item */
  function insertItem(item) {
    const oldIdx = items.findIndex(x => x.key === item.key);
    if (oldIdx >= 0) items.splice(oldIdx, 1);
    let idx = items.length;
    while (idx > 0 && items[idx - 1].action.firstSeq > item.action.firstSeq) idx--;
    const refRow = idx < items.length ? items[idx].row : null;
    items.splice(idx, 0, item);
    insertChildBefore(body, item.row, refRow);
  }

  /** @param {string} key */
  function removeItem(key) {
    const idx = items.findIndex(x => x.key === key);
    if (idx < 0) return null;
    const [removed] = items.splice(idx, 1);
    removed.row.remove();
    return removed;
  }

  /**
   * @param {{turnState: string, hasMoreForward: boolean, harnessID?: string}} stateOpts
   * @param {boolean} [forceAll]
   */
  function refreshRows(stateOpts, forceAll = false) {
    let anyTouched = forceAll;
    for (const item of items) {
      if (!forceAll && !isActiveActionStatus(item.action.rawStatus)) continue;
      patchActionRow(item.row, item.action, stateOpts);
      anyTouched = true;
    }
    if (anyTouched) refresh(stateOpts);
  }

  details.ontoggle = syncTooltip;
  syncTooltip();
  return {
    details,
    body,
    items,
    insertItem,
    removeItem,
    refresh,
    refreshRows,
    minSeq: () => (items.length ? items[0].action.firstSeq : Infinity),
    maxSeq: () => (items.length ? items[items.length - 1].action.firstSeq : -Infinity),
  };
}

/** @param {{kind: "row", seq: number, row: HTMLElement} | {kind: "group", group: ReturnType<typeof createToolGroup>}} block */
function blockElement(block) {
  return block.kind === "group" ? block.group.details : block.row;
}

/**
 * Manages ordered inline rows and collapsible action groups for a single turn,
 * maintaining a turn-scoped `actionIndex` so actions update in place across
 * groups and reposition cleanly by `firstSeq` during reverse pagination.
 * @param {HTMLElement} list
 * @param {Map<string, {row: HTMLElement, entry: WorkerLogEntry}>} summaryRows
 * @param {(entry: WorkerLogEntry, commentary?: PanelCommentary) => HTMLElement} makeInlineRow
 */
export function createTimelineBlockManager(list, summaryRows, makeInlineRow) {
  /** @type {Array<{kind: "row", seq: number, row: HTMLElement, entry: WorkerLogEntry, commentary?: PanelCommentary} | {kind: "group", group: ReturnType<typeof createToolGroup>}>} */
  const blocks = [];
  /** @type {Map<string, {key: string, action: WorkerActionItem, row: HTMLElement, group: ReturnType<typeof createToolGroup>}>} */
  const actionIndex = new Map();

  function insertBlockAt(idx, block) {
    const refEl = idx < blocks.length ? blockElement(blocks[idx]) : null;
    blocks.splice(idx, 0, block);
    insertChildBefore(list, blockElement(block), refEl);
  }

  function removeEmptyGroup(group) {
    if (group.items.length > 0) return;
    const idx = blocks.findIndex(b => b.kind === "group" && b.group === group);
    if (idx >= 0) blocks.splice(idx, 1);
    group.details.remove();
  }

  function mergeAdjacent(stateOpts, dirty) {
    for (let i = 1; i < blocks.length; ) {
      const prev = blocks[i - 1], curr = blocks[i];
      if (prev.kind === "group" && curr.kind === "group") {
        if (curr.group.details.open) prev.group.details.open = true;
        for (const item of [...curr.group.items]) {
          curr.group.removeItem(item.key);
          prev.group.insertItem(item);
          const rec = actionIndex.get(item.key);
          if (rec) rec.group = prev.group;
        }
        curr.group.details.remove();
        blocks.splice(i, 1);
        if (dirty) dirty.add(prev.group);
        else prev.group.refresh(stateOpts);
      } else {
        i++;
      }
    }
  }

  function targetGroupForSeq(seq, preferOpen = false) {
    let idx = blocks.length;
    for (let i = 0; i < blocks.length; i++) {
      const b = blocks[i];
      if (b.kind === "row") {
        if (b.seq > seq) { idx = i; break; }
      } else if (b.group.minSeq() > seq) {
        idx = i;
        break;
      }
    }
    const prev = idx > 0 ? blocks[idx - 1] : null;
    if (prev && prev.kind === "group") return prev.group;
    const curr = idx < blocks.length ? blocks[idx] : null;
    if (curr && curr.kind === "group") return curr.group;
    const group = createToolGroup();
    if (preferOpen) group.details.open = true;
    insertBlockAt(idx, {kind: "group", group});
    return group;
  }

  function placeInline(entry, commentary, dirty) {
    const seq = entry.seq;
    const row = makeInlineRow(entry, commentary);
    if (entry.kind === "commentary" && !commentary && entry.item_id) {
      summaryRows.set(entry.item_id, {row, entry});
    }
    let idx = blocks.length;
    for (let i = 0; i < blocks.length; i++) {
      const b = blocks[i];
      if (b.kind === "row") {
        if (b.seq > seq) { idx = i; break; }
      } else if (seq < b.group.minSeq()) {
        idx = i;
        break;
      } else if (seq < b.group.maxSeq()) {
        const beforeItems = b.group.items.filter(it => it.action.firstSeq < seq);
        const beforeGroup = createToolGroup();
        beforeGroup.details.open = b.group.details.open;
        for (const it of beforeItems) {
          b.group.removeItem(it.key);
          beforeGroup.insertItem(it);
          const rec = actionIndex.get(it.key);
          if (rec) rec.group = beforeGroup;
        }
        insertBlockAt(i, {kind: "group", group: beforeGroup});
        insertBlockAt(i + 1, {kind: "row", seq, row, entry, commentary});
        dirty.add(beforeGroup);
        dirty.add(b.group);
        return;
      }
    }
    insertBlockAt(idx, {kind: "row", seq, row, entry, commentary});
  }

  function applyEntries(entries, stateOpts) {
    /** @type {Set<ReturnType<typeof createToolGroup>>} */
    const dirty = new Set();
    let mutated = false;
    const inlineEntries = [];
    const actionEntries = [];
    for (const pair of entries) {
      if (isToolGroupEntry(pair.entry)) actionEntries.push(pair.entry);
      else inlineEntries.push(pair);
    }
    for (const {entry, commentary} of inlineEntries) {
      placeInline(entry, commentary, dirty);
      mutated = true;
    }
    for (const entry of actionEntries) {
      const key = actionMergeKey(entry);
      const existing = actionIndex.get(key);
      if (existing) {
        const res = mergeEntryIntoAction(existing.action, entry);
        if (!res.changed) continue;
        mutated = true;
        patchActionRow(existing.row, existing.action, stateOpts);
        if (res.movedEarlier) {
          const oldGroup = existing.group;
          const wasOpen = oldGroup.details.open;
          oldGroup.removeItem(key);
          const becameEmpty = oldGroup.items.length === 0;
          if (becameEmpty) removeEmptyGroup(oldGroup);
          else dirty.add(oldGroup);
          const nextGroup = targetGroupForSeq(existing.action.firstSeq, becameEmpty && wasOpen);
          nextGroup.insertItem(existing);
          existing.group = nextGroup;
          dirty.add(nextGroup);
        } else {
          dirty.add(existing.group);
        }
      } else {
        const action = createActionItem(key, entry);
        const row = patchActionRow(node("div", null, "event"), action, stateOpts);
        const group = targetGroupForSeq(action.firstSeq);
        const rec = {key, action, row, group};
        group.insertItem(rec);
        actionIndex.set(key, rec);
        dirty.add(group);
        mutated = true;
      }
    }
    mergeAdjacent(stateOpts, dirty);
    for (const group of dirty) {
      if (group.items.length > 0) group.refresh(stateOpts);
    }
    return mutated;
  }

  function removeAnswerItems(dropSet, stateOpts) {
    let removed = false;
    for (let i = blocks.length - 1; i >= 0; i--) {
      const block = blocks[i];
      if (block.kind === "row" && block.entry.item_id && dropSet.has(block.entry.item_id)) {
        block.row.remove();
        blocks.splice(i, 1);
        removed = true;
      }
    }
    if (removed) mergeAdjacent(stateOpts, null);
  }

  function refreshAll(stateOpts, relocalizeInline = false) {
    for (const block of blocks) {
      if (block.kind === "group") {
        block.group.refreshRows(stateOpts, relocalizeInline);
      } else if (relocalizeInline) {
        const next = makeInlineRow(block.entry, block.commentary);
        block.row.replaceWith(next);
        if (block.entry.item_id && summaryRows.has(block.entry.item_id)) {
          summaryRows.set(block.entry.item_id, {row: next, entry: block.entry});
        }
        block.row = next;
      }
    }
  }

  return {blocks, applyEntries, removeAnswerItems, refreshAll};
}
