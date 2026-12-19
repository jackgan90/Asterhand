import test from 'node:test';
import assert from 'node:assert/strict';

import {setLocale} from '../internal/quickinput/assets/i18n.mjs';
import {harness, A, B, target, message, flush} from './chat-ui-fixture.mjs';

setLocale('zh-CN');

test('new chat stays a local draft without creating empty conversations and refreshes generated title after completion', async () => {
  const h = harness();
  try {
    h.setRunning(false);
    await h.open();
    assert.equal(h.elements.get('chat-conversation-name').textContent, '排查网络延迟');
    assert.equal(h.elements.get('chat-conversation-name').getAttribute('title'), '排查网络延迟 · ' + A.slice(0, 8));

    await h.elements.get('chat-new').fire('click'); await flush();
    await h.elements.get('chat-new').fire('click'); await flush();
    assert.equal(h.requests.filter(r => r.action === 'create' || r.action === 'prepare').length, 0);
    assert.equal(h.elements.get('chat-conversation-name').textContent, '新对话');
    assert.equal(h.elements.get('chat-conversation-name').getAttribute('title'), null);
    setLocale('en-US');
    assert.equal(h.elements.get('chat-conversation-name').textContent, 'New Chat');
    setLocale('zh-CN');
    assert.equal(h.elements.get('chat-conversation-name').textContent, '新对话');

    let summaryReady = false;
    h.override('select', req => req.conversation_id === B ? ({
      conversation: {
        id: B,
        state: 'ready',
        title: summaryReady ? '优化标题总结逻辑' : '帮我分析一下聊天历史标题生成',
        title_source: summaryReady ? 'generated' : 'fallback',
      },
    }) : {});
    h.override('history', () => ({
      conversation: {id: B, state: 'ready', title: '帮我分析一下聊天历史标题生成', title_source: 'fallback'},
      turn: {id: 'done-turn', operation_id: 'op-done', conversation_id: B, delivery: 'accepted', run: 'completed', persistence: 'saved'},
      page: {messages: [{id: 'm1', role: 'user', blocks: [{type: 'text', text: '帮我分析一下聊天历史标题生成'}]}]},
    }));

    h.setDraft('帮我分析一下聊天历史标题生成');
    await h.editor.submit(); await flush();
    assert.equal(h.requests.filter(r => r.action === 'create').length, 1);
    assert.equal(h.elements.get('chat-conversation-name').textContent, '帮我分析一下聊天历史标题生成');
    assert.equal(h.titleTimers, 1);

    summaryReady = true;
    await h.titleTick();
    assert.equal(h.elements.get('chat-conversation-name').textContent, '优化标题总结逻辑');
    assert.equal(h.titleTimers, 0);
  } finally { h.close(); }
});

test('history list shows titles, highlights active conversation, toggles on repeat click, and preserves draft on host rebuild', async () => {
  const h = harness();
  try {
    h.setRunning(false);
    await h.open();
    await h.elements.get('chat-history').fire('click'); await flush();
    const list = h.elements.get('chat-conversations');
    assert.equal(list.hidden, false);
    assert.equal(list.children.length, 2);
    assert.equal(list.children[0].getAttribute('aria-current'), 'true');
    assert.equal(list.children[1].getAttribute('aria-current'), null);
    assert.match(list.children[0].textContent, /排查网络延迟/);
    assert.doesNotMatch(list.children[0].textContent, new RegExp(A.slice(0, 8)));

    // Clicking active entry closes the list without refetching.
    await list.children[0].fire('click'); await flush();
    assert.equal(list.hidden, true);

    // Clicking history twice toggles open and closed.
    await h.elements.get('chat-history').fire('click'); await flush();
    assert.equal(list.hidden, false);
    await h.elements.get('chat-history').fire('click'); await flush();
    assert.equal(list.hidden, true);

    // Selecting an older fallback-titled conversation read-only must not schedule background title refresh polls.
    await h.elements.get('chat-history').fire('click'); await flush();
    await list.children[1].fire('click'); await flush();
    assert.equal(h.elements.get('chat-conversation-name').textContent, '整理周报摘要');
    assert.equal(h.titleTimers, 0);

    // Rebuilding host with an unsent draft in new-chat state does not snap back to existing conversation A.
    h.override('hello', () => ({target: {node_id: 'reviewer-node-0001', role_id: 'default'}, can_send: true}));
    const h2 = harness();
    try {
      h2.restore('');
      h2.setDraft('unsent new chat draft');
      h2.bridge.emit({kind: 'focus'}); await flush();
      assert.equal(h2.elements.get('chat-conversation-name').textContent, '新对话');
      assert.equal(h2.editor.snapshot().text, 'unsent new chat draft');
    } finally { h2.close(); }
  } finally { h.close(); }
});

test('opening an untitled multi-page legacy conversation polls for backfilled title and stops once received or switched', async () => {
  const h = harness();
  try {
    h.setRunning(false);
    let backfilled = false;
    h.override('list', () => ({conversations: [
      {id: A, updated_at: '2026-10-27T00:00:00Z', state: 'ready', title: '', title_source: ''},
      {id: B, updated_at: '2026-10-26T00:00:00Z', state: 'ready', title: '已有标题单页会话', title_source: 'fallback'},
    ]}));
    h.override('select', req => req.conversation_id === A ? ({
      conversation: {
        id: A,
        state: 'ready',
        title: backfilled ? '最初的开场需求' : '',
        title_source: backfilled ? 'fallback' : '',
      },
    }) : ({
      conversation: {id: req.conversation_id, state: 'ready', title: '已有标题单页会话', title_source: 'fallback'},
    }));
    h.override('history', req => ({
      conversation: {id: req.conversation_id, state: 'ready', title: req.conversation_id === B ? '已有标题单页会话' : '', title_source: req.conversation_id === B ? 'fallback' : ''},
      turn: null,
      page: {messages: [message(99)], cursor: 'c1', next_offset: 50, has_more: req.conversation_id === A},
    }));

    await h.open();
    assert.equal(h.elements.get('chat-conversation-name').textContent, '对话 ' + A.slice(0, 8));
    assert.equal(h.backfillTimers, 1);

    await h.backfillTick();
    assert.equal(h.backfillTimers, 1);

    backfilled = true;
    await h.backfillTick();
    assert.equal(h.elements.get('chat-conversation-name').textContent, '最初的开场需求');
    assert.equal(h.backfillTimers, 0);

    // Clicking an untitled multi-page conversation then switching away clears its pending backfill timer.
    backfilled = false;
    await h.elements.get('chat-history').fire('click'); await flush();
    const list = h.elements.get('chat-conversations');
    assert.equal(list.children.length, 2);
    await list.children[1].fire('click'); await flush();
    assert.equal(h.elements.get('chat-conversation-name').textContent, '已有标题单页会话');
    assert.equal(h.backfillTimers, 0);

    await h.elements.get('chat-history').fire('click'); await flush();
    await list.children[0].fire('click'); await flush();
    assert.equal(h.backfillTimers, 1);
    await h.elements.get('chat-history').fire('click'); await flush();
    await list.children[1].fire('click'); await flush();
    assert.equal(h.backfillTimers, 0);
  } finally { h.close(); }
});

test('clicking New Chat during connect or restoring cleared selection keeps new chat draft and routes first send to new conversation', async () => {
  const h = harness();
  try {
    h.setRunning(false);
    h.hold('hello');
    h.bridge.emit({kind: 'focus'});
    await flush();
    // User clicks New Chat before hello completes while historical conversation A exists.
    await h.elements.get('chat-new').fire('click');
    await flush();
    h.reply('hello', {target, can_send: true});
    await flush();
    assert.equal(h.elements.get('chat-conversation-name').textContent, '新对话');
    assert.equal(h.panel.liveTarget().conversation_id, '');

    h.setDraft('发往新会话的首条消息');
    await h.editor.submit();
    await flush();
    const submitted = h.requests.find(r => r.action === 'submit');
    assert.equal(submitted.conversation_id, B);

    // Rebuilding host after user explicitly cleared selection stays in New Chat even without draft text.
    const h2 = harness();
    try {
      h2.setRunning(false);
      h2.bridge.subscribe(() => {});
      h2.override('hello', () => ({target, can_send: true}));
      h2.override('list', () => ({conversations: [{id: A, state: 'ready', title: '旧会话A', title_source: 'generated'}]}));
      h2.hold('hello');
      h2.bridge.emit({kind: 'focus'});
      await flush();
      h2.reply('hello', {target, can_send: true}, {selection_cleared: true});
      await flush();
      assert.equal(h2.elements.get('chat-conversation-name').textContent, '新对话');
      assert.equal(h2.panel.liveTarget().conversation_id, '');
    } finally { h2.close(); }

    // Rebuilding host with both selection_cleared=true AND a leftover pending receipt for A recovers pending independently and keeps New Chat.
    const h3 = harness(true);
    try {
      h3.setRunning(false);
      const oldOp = 'pending-op-for-a-0001';
      h3.override('list', () => ({conversations: [{id: A, state: 'ready', title: '旧会话A', title_source: 'generated'}]}));
      h3.override('queue_item', () => ({
        queue_item: {operation_id: oldOp, conversation_id: A, kind: 'send', state: 'queued', text: 'A的排队消息',
          turn: {id: 't-a', operation_id: oldOp, conversation_id: A, delivery: 'queued', run: 'queued'}},
      }));
      h3.hold('hello');
      h3.bridge.emit({kind: 'focus'});
      await flush();
      h3.reply('hello', {target, can_send: true}, {selection_cleared: true, pending: {operation_id: oldOp, conversation_id: A}});
      await flush();
      assert.equal(h3.elements.get('chat-conversation-name').textContent, '新对话');
      assert.equal(h3.panel.liveTarget().conversation_id, '');
      h3.setDraft('新会话B的消息');
      await h3.editor.submit();
      await flush();
      const enq = h3.requests.find(r => r.action === 'enqueue');
      assert.equal(enq.conversation_id, B);
    } finally { h3.close(); }
  } finally { h.close(); }
});

test('queued turn completing between polls triggers title refresh and visibility restore resumes pending title refresh', async () => {
  const h = harness(true);
  try {
    h.setRunning(false);
    h.restore('');
    h.override('list', () => ({conversations: []}));
    await h.open();

    let summaryReady = false;
    h.override('select', req => req.conversation_id === B ? ({
      conversation: {
        id: B,
        state: 'ready',
        title: summaryReady ? '队列快进完成总结标题' : '触发队列快进的问题',
        title_source: summaryReady ? 'generated' : 'fallback',
      },
    }) : {});
    h.override('history', () => ({
      conversation: {id: B, state: 'ready', title: summaryReady ? '队列快进完成总结标题' : '触发队列快进的问题', title_source: summaryReady ? 'generated' : 'fallback'},
      turn: {id: 'q-turn', operation_id: '', conversation_id: B, delivery: 'accepted', run: 'completed', persistence: 'saved'},
      page: {messages: [{id: 'm1', role: 'user', blocks: [{type: 'text', text: '触发队列快进的问题'}]}]},
    }));

    h.setDraft('触发队列快进的问题');
    await h.editor.submit();
    await flush();

    // Simulate turn finishing between polls: queue empties, queue_item settles to accepted+completed.
    const enqOp = h.requests.find(r => r.action === 'enqueue').operation_id;
    h.queueState.entries.length = 0;
    h.override('queue_item', req => ({
      queue_item: {operation_id: req.operation_id, conversation_id: req.conversation_id, kind: 'send', state: 'settled',
        turn: {id: 'q-turn', operation_id: enqOp, conversation_id: B, delivery: 'accepted', run: 'completed', persistence: 'saved'}},
    }));
    await h.tick();
    assert.equal(h.titleTimers, 1);

    // Hide panel (clears timers) and show again (resumes pending generated title refresh).
    h.bridge.emit({kind: 'visibility', visible: false});
    await flush();
    assert.equal(h.titleTimers, 0);
    h.bridge.emit({kind: 'visibility', visible: true});
    await flush();
    assert.equal(h.titleTimers, 1);

    summaryReady = true;
    await h.titleTick();
    assert.equal(h.elements.get('chat-conversation-name').textContent, '队列快进完成总结标题');
    assert.equal(h.titleTimers, 0);
  } finally { h.close(); }
});

test('a delayed second history page cannot replace the first page after reopening', async () => {
  const h = harness();
  try {
    h.setRunning(false);
    await h.open();
    const button = h.elements.get('chat-history');
    const list = h.elements.get('chat-conversations');
    const first = Array.from({length: 50}, (_, i) => ({id: 'conversation-' + i, title: 'row ' + i}));
    h.override('list', () => ({conversations: first}));
    await button.fire('click');
    await flush();
    const more = list.children.at(-1);
    assert.equal(more.id, 'chat-list-more');

    h.hold('list');
    const older = more.fire('click');
    await flush();
    const offsets = () => h.requests.filter(req => req.action === 'list').map(req => req.offset);
    assert.equal(offsets().at(-1), 50);
    await button.fire('click');
    await button.fire('click');
    await flush();
    assert.equal(offsets().at(-1), 0);
    h.reply('list', {conversations: [{id: B, title: 'old page'}]});
    await older;
    assert.equal(list.hidden, false);
    assert.match(list.textContent, /row 49/);
    assert.doesNotMatch(list.textContent, /old page/);
    h.reply('list', {conversations: [{id: A, title: 'fresh page'}]});
    await flush();
    assert.equal(list.hidden, false);
    assert.match(list.textContent, /fresh page/);
    assert.doesNotMatch(list.textContent, /old page/);
  } finally { h.close(); }
});

test('late list pagination reply and collapse during initial list load do not reopen collapsed conversation list', async () => {
  const h = harness();
  try {
    h.setRunning(false);
    await h.open();
    h.hold('list');
    // 1. Initial load: click History twice before first page arrives.
    await h.elements.get('chat-history').fire('click');
    await flush();
    await h.elements.get('chat-history').fire('click');
    await flush();
    assert.equal(h.elements.get('chat-conversations').hidden, true);
    assert.equal(h.elements.get('chat-history').getAttribute('aria-expanded'), 'false');
    h.reply('list', {conversations: [{id: A, updated_at: '2026-10-27T00:00:00Z', state: 'ready', title: '排查网络延迟', title_source: 'generated'}]});
    await flush();
    assert.equal(h.elements.get('chat-conversations').hidden, true);
    assert.equal(h.elements.get('chat-history').getAttribute('aria-expanded'), 'false');

    // 2. Pagination load: expand list, then collapse while list fetch is inflight.
    await h.elements.get('chat-history').fire('click');
    await flush();
    h.elements.get('chat-conversations').hidden = false;
    await h.elements.get('chat-history').fire('click');
    await flush();
    assert.equal(h.elements.get('chat-conversations').hidden, true);
    h.reply('list', {conversations: [{id: A, updated_at: '2026-10-27T00:00:00Z', state: 'ready', title: '排查网络延迟', title_source: 'generated'}]});
    await flush();
    assert.equal(h.elements.get('chat-conversations').hidden, true);
    assert.equal(h.elements.get('chat-history').getAttribute('aria-expanded'), 'false');
  } finally { h.close(); }
});

test('title refresh keeps polling while backend title_pending is true beyond initial window and stops when settled', async () => {
  const h = harness();
  try {
    h.setRunning(false);
    await h.open();
    await h.elements.get('chat-new').fire('click'); await flush();

    let stage = 'pending';
    h.override('select', req => req.conversation_id === B ? ({
      conversation: {
        id: B,
        state: 'ready',
        title: stage === 'generated' ? '慢模型后台总结标题' : '触发长等待总结',
        title_source: stage === 'generated' ? 'generated' : 'fallback',
        title_pending: stage === 'pending',
      },
    }) : {});
    h.override('history', () => ({
      conversation: {id: B, state: 'ready', title: '触发长等待总结', title_source: 'fallback', title_pending: true},
      turn: {id: 'done-turn', operation_id: 'op-done', conversation_id: B, delivery: 'accepted', run: 'completed', persistence: 'saved'},
      page: {messages: [{id: 'm1', role: 'user', blocks: [{type: 'text', text: '触发长等待总结'}]}]},
    }));

    h.setDraft('触发长等待总结');
    await h.editor.submit(); await flush();

    // Exhaust all 3 initial delays [1500, 3500, 5000] while title_pending remains true -> continues with 2500ms followup.
    for (let i = 0; i < 3; i++) {
      assert.equal(h.titleTimers, 1);
      await h.titleTick();
    }
    assert.equal(h.titleTimers, 1);
    stage = 'generated';
    await h.titleTick();
    assert.equal(h.elements.get('chat-conversation-name').textContent, '慢模型后台总结标题');
    assert.equal(h.titleTimers, 0);
  } finally { h.close(); }
});

test('rejected first submit clears rejected local preview and retry updates preview with revised text', async () => {
  const h = harness();
  try {
    h.setRunning(false);
    await h.open();
    await h.elements.get('chat-new').fire('click'); await flush();

    h.override('submit', () => ({
      error: {code: 'rejected', message: 'rejected'},
      turn: {id: 'rej-turn', operation_id: h.requests.find(r => r.action === 'submit').operation_id, conversation_id: B, delivery: 'rejected', run: 'failed'},
    }));
    h.setDraft('被拒绝的旧标题');
    await h.editor.submit(); await flush();
    assert.equal(h.elements.get('chat-conversation-name').textContent, '对话 ' + B.slice(0, 8));

    h.override('submit', req => ({
      turn: {id: 'ok-turn', operation_id: req.operation_id, conversation_id: B, delivery: 'accepted', run: 'running', persistence: 'pending'},
    }));
    h.setDraft('修改后的新重试标题');
    await h.editor.submit(); await flush();
    assert.equal(h.elements.get('chat-conversation-name').textContent, '修改后的新重试标题');
  } finally { h.close(); }
});

test('rebuilt host seeing fallback title with title_pending=true triggers refresh without prior local turn tracking', async () => {
  const h = harness();
  try {
    h.setRunning(false);
    let summaryReady = false;
    h.override('list', () => ({conversations: [
      {id: A, updated_at: '2026-10-27T00:00:00Z', state: 'ready', title: '重建恢复中的占位标题', title_source: 'fallback', title_pending: true},
    ]}));
    h.override('select', req => req.conversation_id === A ? ({
      conversation: {
        id: A,
        state: 'ready',
        title: summaryReady ? '重建后自动同步的新标题' : '重建恢复中的占位标题',
        title_source: summaryReady ? 'generated' : 'fallback',
        title_pending: !summaryReady,
      },
    }) : {});
    h.override('history', () => ({
      conversation: {id: A, state: 'ready', title: '重建恢复中的占位标题', title_source: 'fallback', title_pending: true},
      turn: {id: 'old-turn', operation_id: 'op-before-rebuild', conversation_id: A, delivery: 'accepted', run: 'completed', persistence: 'saved'},
      page: {messages: [{id: 'm1', role: 'user', blocks: [{type: 'text', text: '重建恢复中的占位标题'}]}]},
    }));

    await h.open();
    assert.equal(h.elements.get('chat-conversation-name').textContent, '重建恢复中的占位标题');
    assert.equal(h.titleTimers, 1);

    summaryReady = true;
    await h.titleTick();
    assert.equal(h.elements.get('chat-conversation-name').textContent, '重建后自动同步的新标题');
    assert.equal(h.titleTimers, 0);
  } finally { h.close(); }
});

test('double-clicking History while cold connect is still in flight cancels open intent before expand', async () => {
  const h = harness();
  try {
    h.setRunning(false);
    h.hold('hello');
    h.hold('list');
    h.bridge.emit({kind: 'focus'});
    await flush();
    await h.elements.get('chat-history').fire('click');
    await flush();
    await h.elements.get('chat-history').fire('click');
    await flush();
    h.reply('hello', {target, can_send: true});
    await flush();
    assert.equal(h.requests.filter(r => r.action === 'list').length, 1);
    h.reply('list', {conversations: [{id: A, updated_at: '2026-10-27T00:00:00Z', state: 'ready', title: '排查网络延迟', title_source: 'generated'}]});
    await flush();
    assert.equal(h.elements.get('chat-conversations').hidden, true);
    assert.equal(h.elements.get('chat-history').getAttribute('aria-expanded'), 'false');
  } finally { h.close(); }
});

test('queued prepare failure clears local preview and allows retry with revised draft preview', async () => {
  const h = harness(true);
  try {
    h.setRunning(false);
    h.restore('');
    h.override('list', () => ({conversations: []}));
    await h.open();
    h.setDraft('准备失败的队列文本');
    await h.editor.submit(); await flush();
    const enq1 = h.requests.find(r => r.action === 'enqueue');
    assert.equal(h.elements.get('chat-conversation-name').textContent, '准备失败的队列文本');

    // Simulate prepare failure surfaced via queue.failures / queue_item.turn.
    h.queueState.entries.length = 0;
    h.queueState.failures.push({
      operation_id: enq1.operation_id,
      conversation_id: B,
      kind: 'send',
      state: 'failed',
      turn: {id: 'fail-turn', operation_id: enq1.operation_id, conversation_id: B, delivery: 'rejected', run: 'failed'},
    });
    h.override('queue_item', () => ({
      queue_item: {operation_id: enq1.operation_id, conversation_id: B, kind: 'send', state: 'failed',
        turn: {id: 'fail-turn', operation_id: enq1.operation_id, conversation_id: B, delivery: 'rejected', run: 'failed'}},
    }));
    await h.tick();
    assert.equal(h.elements.get('chat-conversation-name').textContent, '对话 ' + B.slice(0, 8));

    h.setDraft('修复后的新队列问题');
    await h.editor.submit(); await flush();
    assert.equal(h.elements.get('chat-conversation-name').textContent, '修复后的新队列问题');
  } finally { h.close(); }
});

test('untitled multi-page conversation receiving fallback title with title_pending=true transitions directly from any to generated refresh', async () => {
  const h = harness();
  try {
    h.setRunning(false);
    let stage = 'empty';
    h.override('list', () => ({conversations: [
      {id: A, updated_at: '2026-10-27T00:00:00Z', state: 'ready', title: '', title_source: '', title_pending: true},
    ]}));
    h.override('select', req => {
      if (req.conversation_id !== A) return {};
      if (stage === 'fallback') {
        return {conversation: {id: A, state: 'ready', title: '回填占位标题', title_source: 'fallback', title_pending: true}};
      }
      if (stage === 'generated') {
        return {conversation: {id: A, state: 'ready', title: '最终总结标题', title_source: 'generated', title_pending: false}};
      }
      return {conversation: {id: A, state: 'ready', title: '', title_source: '', title_pending: true}};
    });
    h.override('history', () => ({
      conversation: {id: A, state: 'ready', title: '', title_source: '', title_pending: true},
      turn: null,
      page: {messages: [message(99)], cursor: 'c1', next_offset: 50, has_more: true},
    }));

    await h.open();
    assert.equal(h.elements.get('chat-conversation-name').textContent, '对话 ' + A.slice(0, 8));
    assert.equal(h.backfillTimers, 1);
    assert.equal(h.titleTimers, 0);

    stage = 'fallback';
    await h.backfillTick();
    assert.equal(h.elements.get('chat-conversation-name').textContent, '回填占位标题');
    assert.equal(h.backfillTimers, 0);
    assert.equal(h.titleTimers, 1);

    stage = 'generated';
    await h.titleTick();
    assert.equal(h.elements.get('chat-conversation-name').textContent, '最终总结标题');
    assert.equal(h.titleTimers, 0);
    assert.equal(h.backfillTimers, 0);
  } finally { h.close(); }
});
