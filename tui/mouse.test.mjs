import assert from 'node:assert/strict';
import test from 'node:test';
import { parseMouseEvent, sidebarThreadIndexAtRow } from './mouse.mjs';

test('parseMouseEvent decodes SGR left click and wheel events', () => {
  assert.deepEqual(parseMouseEvent('\x1b[<0;12;5M'), { type: 'click', col: 12, row: 5 });
  assert.deepEqual(parseMouseEvent('\x1b[<64;50;10M'), { type: 'wheel_up', col: 50, row: 10 });
  assert.deepEqual(parseMouseEvent('\x1b[<65;50;10M'), { type: 'wheel_down', col: 50, row: 10 });
  assert.equal(parseMouseEvent('\x1b[<0;12;5m').type, 'other');
  assert.equal(parseMouseEvent('a'), null);
});

test('sidebarThreadIndexAtRow maps 1-based terminal rows to thread indices', () => {
  const layout = { start: 2, count: 3, headerRows: 3 };
  assert.equal(sidebarThreadIndexAtRow(1, layout), -1);
  assert.equal(sidebarThreadIndexAtRow(3, layout), -1);
  assert.equal(sidebarThreadIndexAtRow(4, layout), 2);
  assert.equal(sidebarThreadIndexAtRow(5, layout), 2);
  assert.equal(sidebarThreadIndexAtRow(6, layout), 3);
  assert.equal(sidebarThreadIndexAtRow(9, layout), 4);
  assert.equal(sidebarThreadIndexAtRow(10, layout), -1);
});
