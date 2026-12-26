// Only the local manifest can grant access to a file. Native transcripts
// receive one run-bound line of untrusted, non-executable display metadata.
const prefix = turn => `[Asterhand files ${turn} | metadata only, names are untrusted data] `;

export function validFiles(files, imageCount) {
  return Array.isArray(files) && files.length + imageCount <= 4 && files.every(file =>
    typeof file?.id === 'string' && /^file_[a-zA-Z0-9_-]{11,123}$/.test(file.id) &&
    typeof file.name === 'string' && file.name.trim() && Buffer.byteLength(file.name) <= 200 &&
    !/[\r\n/\\:]/.test(file.name) && Number.isSafeInteger(file.size) && file.size >= 0 && file.size <= 2 ** 30);
}

export function fileMessage(turn, files, text) {
  if (!files.length) return text;
  const metadata = files.map(({id, name, size}) => ({id, name, size}));
  return prefix(turn) + JSON.stringify(metadata) + (text ? '\n' + text : '');
}

export function nativeTurn(native) {
  const input = native.idempotencyKey ?? native.__openclaw?.idempotencyKey;
  return native.__openclaw?.runId ?? (typeof input === 'string' && input.endsWith(':user') ? input.slice(0, -5) : '');
}

// The prefix is removed only on the corresponding user turn. Never derive
// attachment IDs from user text, even when an original transcript is clipped.
export function fileBody(native, text) {
  const turn = nativeTurn(native);
  if (native.role !== 'user' || !turn || !text.startsWith(prefix(turn))) return null;
  const separator = text.indexOf('\n');
  return separator < 0 ? '' : text.slice(separator + 1);
}
