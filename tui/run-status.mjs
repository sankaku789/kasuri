export function runStatus({ thread, history = [], sending = false, receipt, waiting = 0 }) {
  if (sending) return 'Sending… waiting for daemon receipt';
  if (!thread) return '';
  if (waiting) return `Waiting for your response (${waiting})`;
  const newest = history.findLast((item) => item.kind === 'user_message');
  const known = receipt && (!newest || receipt.seq >= newest.seq) ? receipt : newest;
  const result = known && history.findLast((item) => item.run_id === known.run_id && ['status', 'error'].includes(item.kind));
  if (thread.state === 'waiting') return 'Waiting for background work or another thread';
  if (result?.payload.status === 'interrupted' || result?.payload.reason === 'aborted') return 'Interrupted';
  if (result?.kind === 'error' || result?.payload.status === 'turn_failed') {
    const reason = result.payload.error || result.payload.reason;
    return `Failed${reason ? `: ${typeof reason === 'string' ? reason : JSON.stringify(reason)}` : ''}`;
  }
  if (result?.payload.status === 'turn_completed') return 'Completed';
  if (thread.state === 'running') return 'Running…';
  if (thread.state === 'starting') return 'Accepted · starting harness…';
  if (thread.state === 'quiescing') return 'Closing the current harness…';
  if (thread.state === 'failed') return 'Failed · see the thread history';
  if (known && receipt?.run_id === known.run_id) return 'Accepted · waiting for execution status';
  return thread.state === 'dormant' ? 'Ready · harness starts on send' : 'Ready';
}
