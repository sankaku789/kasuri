import assert from 'node:assert/strict';
import test from 'node:test';
import { sidebarThreadIndexAtY } from './mouse.mjs';

test('sidebarThreadIndexAtY maps 0-based terminal rows to thread indices', () => {
  const layout = { start: 2, count: 3, headerRows: 3 };
  assert.equal(sidebarThreadIndexAtY(0, layout), -1);
  assert.equal(sidebarThreadIndexAtY(2, layout), -1);
  assert.equal(sidebarThreadIndexAtY(3, layout), 2);
  assert.equal(sidebarThreadIndexAtY(4, layout), 2);
  assert.equal(sidebarThreadIndexAtY(5, layout), 3);
  assert.equal(sidebarThreadIndexAtY(8, layout), 4);
  assert.equal(sidebarThreadIndexAtY(9, layout), -1);
});
