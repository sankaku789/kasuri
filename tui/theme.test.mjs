import assert from 'node:assert/strict';
import test from 'node:test';
import { visibleWidth } from '@earendil-works/pi-tui';
import { createTheme, statusRole } from './theme.mjs';

test('role colors distinguish transcript sources without changing terminal width', () => {
  const paint = createTheme(true);
  assert.notEqual(paint('userMessageBg', '会話'), paint('assistant', '会話'));
  assert.equal(visibleWidth(paint('userMessageBg', '会話')), visibleWidth('会話'));
  assert.equal(createTheme(false)('user', '会話'), '会話');
});

test('critical states have distinct semantic colors and retain readable labels', () => {
  assert.equal(statusRole('Waiting for your response'), 'waiting');
  assert.equal(statusRole('Failed: pi not found'), 'error');
  assert.equal(statusRole('Completed'), 'ok');
});
