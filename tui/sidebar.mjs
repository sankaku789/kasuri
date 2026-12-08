import { truncateToWidth, visibleWidth } from '@earendil-works/pi-tui';
import { runStatus } from './run-status.mjs';
import { statusRole } from './theme.mjs';
import { cleanMessage as clean } from './pi-ui/messages.mjs';

export function agentState(label) {
  if (label.startsWith('Failed')) return { key: 'failed', icon: '✕', text: 'failed', role: 'error' };
  if (label.startsWith('Waiting') || label === 'Interrupted') return { key: 'blocked', icon: '▲', text: 'blocked', role: 'waiting' };
  if (label === 'Completed') return { key: 'done', icon: '✓', text: 'done', role: 'ok' };
  if (/^(Running|Sending|Accepted)/.test(label)) return { key: 'working', icon: '●', text: 'working', role: 'accent' };
  return { key: 'idle', icon: '○', text: 'idle', role: statusRole(label) };
}

export const SIDEBAR_LOGO = [
  '█ ▄▀ ▄▀█ █▀▀ █ █ █▀█ █',
  '█▀▄  █▀█ ▀▀█ █ █ █▀▄ █',
  '▀  ▀ ▀ ▀ ▀▀▀ ▀▀▀ ▀ ▀ ▀',
];

export const SIDEBAR_HEADER_ROWS = 8;

export function sidebarWindow(total, selectedIndex, height, headerRows = SIDEBAR_HEADER_ROWS) {
  if (!total || height <= headerRows) return { start: 0, count: 0 };
  const maxItems = Math.max(1, Math.floor((height - headerRows) / 2));
  const clamped = Math.max(0, Math.min(total - 1, selectedIndex));
  const start = Math.max(0, Math.min(total - maxItems, clamped - Math.floor(maxItems / 2)));
  return { start, count: Math.min(total - start, maxItems) };
}

export function renderSidebar({ host, selectedId, width, height, paint }) {
  const threads = host.threads ?? [];
  const hostName = clean(host.target?.name ?? 'local');
  const entries = threads.map((thread) => {
    const status = runStatus({
      thread,
      history: host.history?.get(thread.id),
      sending: host.sending?.has(thread.id),
      receipt: host.receipts?.get(thread.id),
      waiting: host.waiting?.get(thread.id)?.length,
    });
    return { thread, state: agentState(status) };
  });

  const counts = { working: 0, blocked: 0, done: 0, failed: 0 };
  for (const { state } of entries) if (state.key in counts) counts[state.key] += 1;

  const inner = Math.max(22, width - 2);
  const logoBox = [
    paint('border', `╭${'─'.repeat(inner)}╮`),
    ...SIDEBAR_LOGO.map((line) => {
      const text = truncateToWidth(line, inner);
      const padLeft = Math.max(0, Math.floor((inner - visibleWidth(text)) / 2));
      const padRight = Math.max(0, inner - padLeft - visibleWidth(text));
      return truncateToWidth(`${paint('border', '│')}${' '.repeat(padLeft)}${paint('accent', text)}${' '.repeat(padRight)}${paint('border', '│')}`, width);
    }),
    paint('border', `╰${'─'.repeat(inner)}╯`),
  ];

  const titleLeft = paint('bold', paint('muted', 'AGENTS'));
  const countRight = paint('muted', String(threads.length));
  const gap = Math.max(1, width - visibleWidth(titleLeft) - visibleWidth(countRight));
  const rows = [
    ...logoBox,
    truncateToWidth(`${titleLeft}${' '.repeat(gap)}${countRight}`, width),
  ];

  const badges = [
    counts.working ? paint('accent', `●${counts.working}`) : '',
    counts.blocked ? paint('waiting', `▲${counts.blocked}`) : '',
    counts.done ? paint('ok', `✓${counts.done}`) : '',
    counts.failed ? paint('error', `✕${counts.failed}`) : '',
  ].filter(Boolean);
  if (height >= 7) rows.push(truncateToWidth(badges.length ? badges.join('  ') : paint('muted', '○ all idle'), width));
  if (height >= 8) rows.push(paint('border', '─'.repeat(width)));

  if (!entries.length) {
    if (height >= 9) rows.push(truncateToWidth(paint('muted', 'No threads yet'), width));
    if (height >= 10) rows.push(truncateToWidth(paint('muted', 'Press F2 to create'), width));
    return rows.slice(0, height);
  }

  const selectedIndex = Math.max(0, entries.findIndex(({ thread }) => thread.id === selectedId));
  const { start, count } = sidebarWindow(entries.length, selectedIndex, height, rows.length);
  for (const { thread, state } of entries.slice(start, start + count)) {
    const selected = thread.id === selectedId;
    const bar = selected ? paint('accent', '▎') : ' ';
    const icon = paint(state.role, state.icon);
    const title = clean(thread.title || thread.id);
    rows.push(truncateToWidth(`${bar}${icon} ${selected ? paint('bold', title) : title}`, width));
    if (rows.length < height) {
      const meta = `${paint('muted', `${hostName} · ${clean(thread.harness)} ·`)} ${paint(state.role, state.text)}`;
      rows.push(truncateToWidth(`  ${meta}`, width));
    }
  }
  return rows.slice(0, height);
}
