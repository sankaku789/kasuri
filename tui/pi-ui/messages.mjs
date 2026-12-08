// Adapted from Pi coding-agent 1.7.0 interactive user-message,
// assistant-message, and tool-execution components (MIT; see LICENSE).
import { Box, Container, Markdown, Spacer, Text } from '@earendil-works/pi-tui';

export const cleanMessage = (value) => String(value ?? '').replace(/[\x00-\x09\x0b-\x1f\x7f-\x9f]/g, '');
const textOf = (value) => typeof value === 'string' ? value : JSON.stringify(value, null, 2);

export function mergeToolEvents(items) {
  const out = [];
  const byId = new Map();
  for (const item of items) {
    if (item.kind === 'tool_call') {
      const data = item.payload ?? {};
      const callId = data.toolCallId ?? data.id ?? '';
      const entry = {
        ...item,
        kind: 'tool_execution',
        payload: {
          toolCallId: callId,
          toolName: data.toolName ?? data.id ?? data.toolCallId ?? 'tool',
          input: data.args ?? data.input,
          status: 'pending',
        },
      };
      out.push(entry);
      if (callId) byId.set(callId, entry);
    } else if (item.kind === 'tool_result') {
      const data = item.payload ?? {};
      const callId = data.toolCallId ?? data.id ?? '';
      const failed = data.isError === true || data.error !== undefined;
      const output = data.result ?? data.content ?? data.error ?? data;
      const existing = (callId && byId.get(callId))
        || out.findLast((e) => e.kind === 'tool_execution' && e.payload.status === 'pending' && (!data.toolName || e.payload.toolName === data.toolName));
      if (existing) {
        existing.seq = `${existing.seq}-${item.seq}`;
        existing.payload = { ...existing.payload, status: failed ? 'error' : 'done', isError: failed, output };
      } else {
        out.push({
          ...item,
          kind: 'tool_execution',
          payload: {
            toolCallId: callId,
            toolName: data.toolName ?? data.id ?? data.toolCallId ?? 'tool',
            status: failed ? 'error' : 'done',
            isError: failed,
            output,
          },
        });
      }
    } else {
      out.push(item);
    }
  }
  return out;
}

export function messageComponent(item, paint, markdown, expanded = false) {
  const data = item.payload ?? {};
  if (item.kind === 'user_message') {
    return new Markdown(cleanMessage(data.text), 1, 1, markdown, {
      color: (s) => paint('userMessageText', s), bgColor: (s) => paint('userMessageBg', s),
    }, { preserveOrderedListMarkers: true, preserveBackslashEscapes: true });
  }
  if (item.kind === 'assistant_message') {
    const body = new Container();
    const blocks = Array.isArray(data.content) ? data.content : [{ type: 'text', text: data.text }];
    let needsSpacer = true;
    for (const block of blocks) {
      if (block.type === 'thinking' && block.thinking?.trim()) {
        if (needsSpacer) body.addChild(new Spacer(1));
        body.addChild(new Text(paint('thinkingText', 'Thinking…'), 1, 0));
        needsSpacer = true;
      } else if (block.type === 'text' && block.text?.trim()) {
        if (needsSpacer) body.addChild(new Spacer(1));
        body.addChild(new Markdown(cleanMessage(block.text).trim(), 1, 0, markdown));
        needsSpacer = false;
      }
    }
    return body;
  }
  if (['tool_execution', 'tool_call', 'tool_result'].includes(item.kind)) {
    const pending = item.kind === 'tool_call' || data.status === 'pending';
    const failed = data.status === 'error' || data.isError === true || data.error !== undefined;
    const bg = pending ? 'toolPendingBg' : failed ? 'toolErrorBg' : 'toolSuccessBg';
    const box = new Box(1, 1, (s) => paint(bg, s));
    const name = cleanMessage(data.toolName ?? data.id ?? data.toolCallId ?? 'tool');
    const icon = pending ? '●' : failed ? '✕' : '✓';
    const suffix = pending ? 'running…' : expanded ? (failed ? 'error' : 'done') : 'F6 details';
    box.addChild(new Text(paint('toolTitle', `${icon} ${name} (${suffix})`), 0, 0));
    if (expanded) {
      const inputVal = data.input ?? data.args;
      const outputVal = data.output ?? data.result ?? data.content ?? (item.kind === 'tool_result' ? data : undefined);
      if (inputVal !== undefined) box.addChild(new Text(paint('toolOutput', `Input: ${cleanMessage(textOf(inputVal))}`), 0, 0));
      if (outputVal !== undefined) box.addChild(new Text(paint('toolOutput', `${failed ? 'Error' : 'Output'}: ${cleanMessage(textOf(outputVal))}`), 0, 0));
    }
    return box;
  }
  return null;
}

// The original uses terminal shell-integration zones and clickable links.
// Kasuri strips OSC sequences at the view boundary for remote transcripts.
export function renderMessage(component, width) {
  return component.render(width).map((line) => line.replace(/\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)/g, ''));
}
