import assert from 'node:assert/strict';
import test from 'node:test';
import { stripTerminalSequences, visibleWidth } from '@earendil-works/pi-tui';
import { kasuriLogo } from './logo.mjs';
import { createTheme, markdownTheme } from './theme.mjs';
import { mergeToolEvents, messageComponent, renderMessage } from './pi-ui/messages.mjs';

const paint = createTheme(true, { mode: 'truecolor' });
const markdown = markdownTheme(paint);
const render = (kind, payload, expanded) => renderMessage(messageComponent({ kind, payload }, paint, markdown, expanded), 70);

test('Pi messages use a user bubble and unboxed assistant Markdown with remote links stripped', () => {
  const user = render('user_message', { text: 'hello' });
  assert.ok(user.some((line) => line.includes('\x1b[48;2;') && line.includes('hello')));
  const assistant = render('assistant_message', { content: [{ type: 'text', text: '[link](https://example.com) **text**' }] });
  assert.ok(assistant.some((line) => { const text = stripTerminalSequences(line); return text.includes('link') && text.includes('text'); }));
  assert.ok(assistant.every((line) => !line.includes('\x1b]')));
});

test('Pi tool boxes use state colors and conceal payload until expanded', () => {
  const payload = { id: 'call', content: 'fixture output' };
  const compact = render('tool_result', payload, false).join('\n');
  const expanded = render('tool_result', payload, true).join('\n');
  assert.ok(compact.includes('\x1b[48;2;') && !compact.includes('fixture output'));
  assert.ok(expanded.includes('fixture output'));
});

test('mergeToolEvents combines matching tool_call and tool_result into one box', () => {
  const merged = mergeToolEvents([
    { seq: 1, kind: 'tool_call', payload: { toolCallId: 'c1', toolName: 'run_command', args: { command: 'go test' } } },
    { seq: 2, kind: 'tool_result', payload: { toolCallId: 'c1', toolName: 'run_command', content: 'ok' } },
  ]);
  assert.equal(merged.length, 1);
  assert.equal(merged[0].kind, 'tool_execution');
  const expanded = renderMessage(messageComponent(merged[0], paint, markdown, true), 70).map(stripTerminalSequences).join('\n');
  assert.match(expanded, /✓ run_command/);
  assert.match(expanded, /go test/);
  assert.match(expanded, /Output: ok/);
});

test('startup logo fits a normal terminal width', () => {
  assert.equal(kasuriLogo().length, 6);
  assert.ok(kasuriLogo().every((line) => visibleWidth(line) <= 44));
});
