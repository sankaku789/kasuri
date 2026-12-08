import assert from 'node:assert/strict';
import test from 'node:test';
import { stripTerminalSequences, visibleWidth } from '@earendil-works/pi-tui';
import { renderModalOverlay } from './modal.mjs';
import { createTheme } from './theme.mjs';

test('renderModalOverlay centers a framed dialog within screen bounds', () => {
  const paint = createTheme(true, { mode: 'truecolor' });
  const base = Array.from({ length: 16 }, () => ' '.repeat(80));
  const out = renderModalOverlay(base, {
    title: 'New thread · choose a harness',
    lines: ['› pi', '  opencode'],
    width: 80,
    paint,
  });
  assert.equal(out.length, 16);
  assert.ok(out.every((line) => visibleWidth(line) <= 80));
  const plain = out.map(stripTerminalSequences);
  const topIndex = plain.findIndex((line) => line.includes('╭─'));
  assert.ok(topIndex >= 4 && topIndex <= 6, `expected centered row, got ${topIndex}`);
  assert.match(plain[topIndex], /New thread · choose a harness/);
  assert.ok(plain.some((line) => line.includes('› pi')));
  assert.ok(plain.some((line) => line.includes('╰─')));
});
