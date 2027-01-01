import test from "node:test";
import assert from "node:assert/strict";
import {
  applyTextContinuation,
  createTextPageState,
  markTextPageExpired,
  resolveTextPageNoticeKey,
  sameTextPageContent,
} from "../web/sharedweb/workers-text-page.mjs";

test("workers-text-page handles initial state, continuation, concurrent expiry, and notice keys", () => {
  const page = createTextPageState({text: "part-1", complete: false, next_cursor: "6"});
  assert.ok(page);
  assert.equal(page.complete, false);
  assert.equal(page.reachedEnd, false);
  assert.equal(page.nextCursor, "6");
  assert.equal(resolveTextPageNoticeKey(page, "answer"), "");

  // Concurrent background poll observes expiry while continuation is in flight.
  markTextPageExpired(page);
  assert.equal(page.expired, true);
  assert.equal(page.complete, true);
  assert.equal(page.nextCursor, "");
  assert.equal(resolveTextPageNoticeKey(page, "answer"), "web.workers.continuation_expired");

  // Middle continuation arrives after expiry -> keeps continuation_expired and clears cursor.
  applyTextContinuation(page, {text: "+part-2", complete: false, next_cursor: "13"});
  assert.equal(page.text, "part-1+part-2");
  assert.equal(page.nextCursor, "");
  assert.equal(page.reachedEnd, false);
  assert.equal(resolveTextPageNoticeKey(page, "answer"), "web.workers.continuation_expired");

  // Final continuation arrives after expiry -> marks reachedEnd and switches to result_expired.
  applyTextContinuation(page, {text: "+end", complete: true});
  assert.equal(page.text, "part-1+part-2+end");
  assert.equal(page.reachedEnd, true);
  assert.equal(resolveTextPageNoticeKey(page, "answer"), "web.workers.result_expired");
});

test("workers-text-page distinguishes prompt, partial, fallback preview, and truncated notices", () => {
  const promptExpired = createTextPageState({text: "", expired: true});
  assert.equal(resolveTextPageNoticeKey(promptExpired, "prompt"), "web.workers.prompt_expired");

  const partialExpired = createTextPageState({text: "", expired: true, partial: true, partial_output: "preview"});
  assert.ok(partialExpired);
  partialExpired.text = partialExpired.partialOutput;
  partialExpired.isFallbackPreview = true;
  assert.equal(resolveTextPageNoticeKey(partialExpired, "answer"), "web.workers.partial_expired");

  const truncated = createTextPageState({text: "full stored slice", complete: true, result_truncated: true});
  assert.equal(resolveTextPageNoticeKey(truncated, "answer", "web.desktop_panel.truncated"), "web.desktop_panel.truncated");
  assert.equal(resolveTextPageNoticeKey(truncated, "answer"), "");

  const copy = createTextPageState({text: "full stored slice", complete: true, result_truncated: true});
  assert.equal(sameTextPageContent(truncated, copy), true);
  if (copy) copy.text = "changed";
  assert.equal(sameTextPageContent(truncated, copy), false);
});
