import {node} from "./ui.mjs";
import {t} from "./i18n.mjs";

const STATUS_META = {
  pending: {key: "web.workers.context_pending", tone: ""},
  dispatched: {key: "web.workers.context_dispatched", tone: "warn"},
  delivered: {key: "web.workers.context_delivered", tone: "ok"},
  delivery_uncertain: {key: "web.workers.context_delivery_uncertain", tone: "warn"},
  expired: {key: "web.workers.context_expired", tone: "error"},
};

const WARNING_KEYS = {
  codex_encrypted_notes_omitted: "web.workers.context_warn_codex_encrypted_notes_omitted",
  worker_source_turns_expired: "web.workers.context_warn_worker_source_turns_expired",
  worker_secret_turns_omitted: "web.workers.context_warn_worker_secret_turns_omitted",
};

function formatWarningItem(code) {
  const key = WARNING_KEYS[code];
  return key ? t(key) : String(code);
}

function formatSnapshotSize(bytes) {
  const n = Number(bytes) || 0;
  if (n < 1024) return `${n} B`;
  if (n < 1048576) return `${(n / 1024).toFixed(1)} KiB`;
  return `${(n / 1048576).toFixed(1)} MiB`;
}

function sourceDisplayLabel(snap) {
  if (!snap) return "";
  if (typeof snap.source_ref === "string" && snap.source_ref.startsWith("worker:")) {
    return `${snap.source_harness || "worker"} (${snap.source_ref})`;
  }
  return snap.source_harness || snap.source_ref || "";
}

export function contextSnapshotSignature(snap) {
  if (!snap || typeof snap !== "object") return "";
  return JSON.stringify([
    snap.snapshot_id || "",
    snap.status || "",
    snap.source_harness || "",
    snap.source_ref || "",
    snap.source_windows || 0,
    snap.turns_included || 0,
    snap.byte_len || 0,
    Boolean(snap.body_purged),
    Boolean(snap.truncated),
    Boolean(snap.source_turns_expired),
    Array.isArray(snap.warnings) ? snap.warnings : [],
    snap.hint || "",
  ]);
}

export function contextBadgeNode(snap) {
  if (!snap || !snap.status) return null;
  const meta = STATUS_META[snap.status];
  const label = meta
    ? (snap.status === "delivered"
      ? t(meta.key, {source: sourceDisplayLabel(snap)})
      : t(meta.key))
    : snap.status;
  const badge = node("span", label, "badge worker-context-badge");
  badge.dataset.contextStatus = snap.status;
  if (meta?.tone) badge.dataset.tone = meta.tone;
  return badge;
}

export function contextMetaNode(snap) {
  if (!snap || !snap.status) return null;
  const box = node("div", null, "worker-context-meta");
  const parts = [];
  const src = sourceDisplayLabel(snap);
  if (src) parts.push(t("web.workers.context_meta_source", {source: src}));
  if (snap.source_windows > 0) parts.push(t("web.workers.context_meta_windows", {windows: snap.source_windows}));
  if (snap.turns_included > 0) parts.push(t("web.workers.context_meta_turns", {turns: snap.turns_included}));
  if (snap.body_purged) parts.push(t("web.workers.context_meta_purged"));
  else if (snap.byte_len > 0) parts.push(formatSnapshotSize(snap.byte_len));
  if (snap.truncated) parts.push(t("web.workers.context_meta_truncated"));
  if (snap.source_turns_expired) parts.push(t("web.workers.context_meta_source_expired"));
  if (parts.length > 0) {
    box.append(node("small", parts.join(" · "), "worker-meta-line"));
  }
  if (Array.isArray(snap.warnings) && snap.warnings.length > 0) {
    const rendered = snap.warnings.map(formatWarningItem).join("; ");
    box.append(node("small", t("web.workers.context_meta_warnings", {warnings: rendered}), "worker-context-warn"));
  }
  if (snap.status === "delivery_uncertain" && snap.body_purged) {
    box.append(node("small", t("web.workers.context_uncertain_hint"), "worker-context-hint"));
  }
  return box.children?.length ? box : null;
}
