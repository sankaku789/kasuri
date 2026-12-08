import assert from 'node:assert/strict';
import test from 'node:test';
import { stripTerminalSequences, visibleWidth } from '@earendil-works/pi-tui';
import { agentState, renderSidebar } from './sidebar.mjs';
import { createTheme } from './theme.mjs';

test('sidebar shows Herdr-style agent summary, active bar, and states within width', () => {
  const paint = createTheme(true, { mode: 'truecolor' });
  const host = {
    target: { name: 'local' },
    threads: [
      { id: 't1', title: 'api-refactor', harness: 'pi', state: 'running' },
      { id: 't2', title: 'ui-fix', harness: 'opencode', state: 'idle' },
    ],
    history: new Map(),
    sending: new Set(),
    receipts: new Map(),
    waiting: new Map([['t2', [{ id: 'w1' }]]]),
  };
  const lines = renderSidebar({ host, selectedId: 't1', width: 28, height: 18, paint });
  assert.ok(lines.every((line) => visibleWidth(line) <= 28));
  const plain = lines.map(stripTerminalSequences).join('\n');
  assert.match(plain, /█╗█╗ ▄█▄╗ ███╗ █╗█╗ ██╗  █╗/);
  assert.match(plain, /╚╝╚╝ ╚╝╚╝ ╚══╝ ╚══╝ ╚╝╚╝ ╚╝/);
  assert.match(plain, /AGENTS\s+2/);
  assert.match(plain, /●1\s+▲1/);
  assert.match(plain, /▎● api-refactor/);
  assert.match(plain, /local · pi · working/);
  assert.match(plain, /▲ ui-fix/);
  assert.match(plain, /local · opencode · blocked/);
  assert.equal(agentState('Failed: boom').key, 'failed');
  assert.equal(agentState('Completed').key, 'done');
});
