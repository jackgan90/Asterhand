import {createHash} from 'node:crypto';
import path from 'node:path';
import {failure} from './gateway.mjs';
import {summarizeToolCall} from './tool-display.mjs';
import {fileBody} from './files.mjs';

const validID = value => typeof value === 'string' && /^[A-Za-z0-9_-]{16,128}$/.test(value);
const toolCall = block => block?.type === 'toolCall' && typeof block.id === 'string' &&
  typeof block.name === 'string' && /^[A-Za-z0-9_.:-]{1,80}$/.test(block.name);

// A native message can be returned as adjacent commentary and tool rows with
// the same transcript ID. message.get combines those rows in this same order.
export function combineDisplayRows(messages) {
  const combined = [];
  const blocks = row => typeof row.content === 'string' ? [{type: 'text', text: row.content}] : row.content ?? [];
  for (const row of messages) {
    const previous = combined.at(-1);
    if (row.__openclaw?.id && previous?.__openclaw?.id === row.__openclaw.id && previous.role === row.role) {
      const merged = {...row, content: [...blocks(previous), ...blocks(row)],
        __openclaw: {...row.__openclaw, truncated: previous.__openclaw.truncated === true || row.__openclaw.truncated === true}};
      delete merged.openclawStreamFallback;
      combined[combined.length - 1] = merged;
    } else combined.push(row);
  }
  return combined;
}

// Keep the runtime's content order. Hidden reasoning and raw tool arguments stay
// absent from this display projection; only allowlisted tool display summaries are kept.
export function contentSections(native) {
  if (typeof native?.content === 'string') return [{type: 'text', index: 0, text: native.content}];
  const sections = [];
  for (const [index, block] of (native?.content ?? []).entries()) {
    if (toolCall(block)) sections.push({type: 'tool', index, call: block});
    else if (native.role === 'assistant' && block?.type === 'attachment_error' && block.attachment?.kind === 'image') {
      sections.push({type: 'image', index});
    } else if (native.role === 'assistant' && block?.type === 'image' &&
      /^artifact_managed_image_[a-f0-9-]{36}$/.test(block.artifactId)) {
      sections.push({type: 'image', index, image: {
        id: 'remote_' + block.artifactId.slice('artifact_managed_image_'.length),
        name: String(block.alt || 'image').split(/[\\/]/).pop().slice(0,64),
        width: Number(block.width)||0, height: Number(block.height)||0, size: Number(block.sizeBytes)||0,
        format: String(block.mimeType ?? '').split('/').pop().slice(0,12),
      }});
    } else if (block?.type === 'text' && typeof block.text === 'string') {
      const previous = sections.at(-1);
      if (previous?.type === 'text') previous.text += block.text;
      else sections.push({type: 'text', index, text: block.text});
    }
  }
  return sections;
}

export function textSegmentID(nativeID, index) {
  const id = `${nativeID}_text_${index}`;
  if (!validID(id)) throw failure('message_unavailable', 'err.chatbridge.invalid_message', 'Invalid message ID.');
  return id;
}

export function messageSelection(id) {
  const match = /^(.*)_text_(\d+)$/.exec(id);
  if (!match) return {nativeID: id};
  const index = Number(match[2]);
  if (!validID(match[1]) || !Number.isSafeInteger(index)) {
    throw failure('invalid_request', 'err.chatbridge.invalid_message', 'Invalid message ID.');
  }
  return {nativeID: match[1], index};
}

export function selectedMessageText(native, selection) {
  if (!['user', 'assistant'].includes(native?.role)) {
    throw failure('message_unavailable', 'err.chatbridge.message_oversized', 'Message text is unavailable.');
  }
  const sections = contentSections(native);
  if (selection.index === undefined) {
    const text = sections.filter(section => section.type === 'text').map(section => section.text).join('');
    return fileBody(native, text) ?? text;
  }
  const section = sections.find(item => item.type === 'text' && item.index === selection.index);
  if (!section || !sections.some(item => item.type === 'tool' || item.type === 'image')) {
    throw failure('message_unavailable', 'err.chatbridge.invalid_message', 'Message text segment is unavailable.');
  }
  return section.text;
}

export function toolResults(history) {
  const results = new Map();
  for (const native of history.messages ?? []) {
    if (!['toolResult', 'tool'].includes(native?.role) || typeof native.toolCallId !== 'string') continue;
    const key = `${native.__openclaw?.runId ?? ''}:${native.toolCallId}`;
    results.set(key, native.isError === true ? 'failed' : 'completed');
  }
  return results;
}

export function toolBlock(section, turn, results, workspaceRoot = path.join(process.cwd(), 'workspace')) {
  const call = section.call;
  const id = createHash('sha256').update(`${turn}:${call.id}`).digest('hex');
  const summary = summarizeToolCall(call.name, call.arguments, workspaceRoot);
  return {type: 'tool', tool: {id, turn_id: turn, tool: call.name, ...(summary ? {summary} : {}),
    state: results.get(`${turn}:${call.id}`) ?? 'unknown', sequence: 0}};
}
