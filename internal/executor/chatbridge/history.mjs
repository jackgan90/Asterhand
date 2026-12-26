import {historyCursor, historyPage, textOf} from './projection.mjs';
import {fileBody} from './files.mjs';

// The native page has placeholders. Go fills them with the local manifest
// after the 54 KiB projection budget is applied. Leave room in the 128 KiB
// desktop frame for metadata (including JSON-escaped names) and the envelope.
// Ask the runtime for a smaller page so hidden rows and its next offset stay
// aligned. Never truncate a returned array and skip the intervening rows.
async function boundedPage(read, offset) {
  const page = await read({offset});
  if (page.windowReset) return page;
  let descriptors = 0;
  for (const message of page.messages ?? []) {
    if (message.role !== 'user') continue;
    const media = message.__openclaw?.media;
    if (fileBody(message, textOf(message)) !== null) descriptors += 4;
    else if (Array.isArray(media)) descriptors += Math.min(4, media.filter(item => item?.kind === 'image').length);
    if (descriptors > 24) return read({offset, limit: 6});
  }
  return page;
}

// OpenClaw offset pages do not carry deltaCursor. Compare two latest-page
// snapshots around an older read, rather than treating that missing field as a
// rewrite. A concurrent append/rewrite still invalidates offset pagination.
export async function readHistoryPage(read, project, offset, cursor) {
  const latest = await boundedPage(read, 0);
  const revision = historyCursor(latest);
  const reset = async history => ({...historyPage(await project(history), historyCursor(history)), reset: true});
  if (!offset) return historyPage(await project(latest), revision);
  if (cursor !== revision) return reset(latest);
  const older = await boundedPage(read, offset);
  if (older.windowReset) return reset(await boundedPage(read, 0));
  const projected = await project(older);
  const after = await boundedPage(read, 0);
  if (historyCursor(after) !== revision) return reset(after);
  return historyPage(projected, revision);
}
