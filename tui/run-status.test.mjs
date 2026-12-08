import assert from 'node:assert/strict';
import test from 'node:test';
import { runStatus } from './run-status.mjs';

const receipt = { run_id: 'new', seq: 4 };
const previous = [
  { kind: 'user_message', run_id: 'old', seq: 1 },
  { kind: 'status', run_id: 'old', seq: 3, payload: { status: 'turn_completed' } },
];
const show = (state, opts) => runStatus({ thread: { state }, ...opts });

test('shows sending, accepted, running and completion without reusing older completion', () => {
  assert.match(show('idle', { sending: true, history: previous }), /Sending/);
  assert.match(show('starting', { receipt, history: previous }), /Accepted/);
  assert.match(show('running', { receipt, history: previous }), /Running/);
  const final = { kind: 'status', run_id: 'new', seq: 6, payload: { status: 'turn_completed' } };
  assert.equal(show('idle', { receipt, history: [...previous, final] }), 'Completed');
});

test('restores failure and approval status from authoritative events on reconnect', () => {
  const history = [...previous, { kind: 'user_message', run_id: 'new', seq: 4 },
    { kind: 'error', run_id: 'new', seq: 5, payload: { error: 'pi not found' } }];
  assert.equal(show('failed', { history }), 'Failed: pi not found');
  assert.match(show('waiting', { waiting: 1 }), /your response/);
  assert.match(show('waiting', {}), /background/);
});
