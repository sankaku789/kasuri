import { spawn } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { createInterface } from 'node:readline';
import { copySelection } from './clipboard.mjs';
import { CombinedAutocompleteProvider, Editor, Key, SelectList, matchesKey, ProcessTerminal, TuiAltScreen, truncateToWidth, visibleWidth, wrapTextWithAnsi } from '@earendil-works/pi-tui';

import { connectionTargets } from './targets.mjs';
import { runStatus } from './run-status.mjs';
import { checkCommandHarness, parseInputCommand } from './commands.mjs';
import { createTheme, markdownTheme, statusRole } from './theme.mjs';
import { kasuriLogo } from './logo.mjs';
import { SIDEBAR_HEADER_ROWS, renderSidebar, sidebarWindow } from './sidebar.mjs';
import { sidebarThreadIndexAtY } from './mouse.mjs';
import { renderModalOverlay } from './modal.mjs';
import { cleanMessage as clean, mergeToolEvents, messageComponent, renderMessage } from './pi-ui/messages.mjs';

let targets;
try {
  targets = connectionTargets(process.platform, process.argv.slice(2), process.env.KASURI_BIN || 'kasuri');
} catch (error) {
  console.error(error.message);
  process.exit(2);
}

let copyFeedback = '';
const tui = new TuiAltScreen(new ProcessTerminal(), undefined, undefined, {
  copyOnSelect: false,
  async copySelection(text) {
    copyFeedback = 'Copying…';
    tui.requestRender();
    const result = await copySelection(text);
    copyFeedback = result === true ? 'Copied to clipboard' : String(result || 'Copy failed');
    tui.requestRender();
    return result;
  },
});
const paint = createTheme(process.stdout.isTTY && !Object.hasOwn(process.env, 'NO_COLOR'), { appearance: process.env.KASURI_THEME });
const ink = (role) => (value) => paint(role, value);
const selectTheme = { selectedPrefix: ink('accent'), selectedText: ink('accent'), description: ink('muted'), scrollInfo: ink('muted'), noMatch: ink('waiting') };
const input = new Editor(tui, {
  borderColor: ink('border'),
  selectList: selectTheme,
}, { autocompleteMaxVisible: 5 });
input.setAutocompleteProvider(new CombinedAutocompleteProvider([
  ['new', 'Create a thread: HARNESS /cwd'], ['split', 'Pin or unpin a transcript'],
  ['cancel', 'Cancel the running turn'], ['diff', 'View tracked Git changes'],
  ['tools', 'Toggle tool output'], ['sidebar', 'Toggle thread status sidebar'], ['models', 'Browse model choices'], ['usage', 'View usage'],
  ['settings', 'Update model, reasoning or permission'], ['review', 'Read the pending delivery request'],
  ['yes', 'Approve'], ['no', 'Decline'], ['answer', 'Respond to an input request'],
].map(([name, description]) => ({ name, description })), process.cwd()));
let hostIndex = 0, threadIndex = 0, message = '', diff, pinned, pickerIndex, dialog, composer, reviewedDelivery, toolsOnly = false, sidebarOpen = true, exiting = false;
let lastLayout = { showSidebar: false, sideWidth: 0, start: 0, count: 0 };
const logo = kasuriLogo();
const offsets = new Map();
const componentCache = new Map();
const markdown = markdownTheme(paint);
const hosts = targets.map((target) => ({ target, phase: 'connecting', diagnostic: '', adapters: [], threads: [], history: new Map(), live: new Map(), waiting: new Map(), pending: new Map(), sending: new Set(), receipts: new Map(), retryDrafts: new Map() }));
const current = () => hosts[hostIndex];
const selected = () => current().threads[threadIndex];

function request(host, method, params = {}) {
  if (!host.child?.stdin.writable) return Promise.reject(new Error('Disconnected'));
  const id = randomUUID();
  return new Promise((resolve, reject) => {
    const timeout = setTimeout(() => { host.pending.delete(id); reject(new Error(`Timeout: ${method}`)); }, 20000);
    host.pending.set(id, { resolve, reject, timeout });
    host.child.stdin.write(JSON.stringify({ jsonrpc: '2.0', id, method, params }) + '\n');
  });
}
function merge(host, thread, items) {
  const known = new Map((host.history.get(thread) ?? []).map((item) => [item.seq, item]));
  for (const item of items) known.set(item.seq, item);
  host.history.set(thread, [...known.values()].sort((a, b) => a.seq - b.seq).slice(-100));
}
async function load(host, id) {
  const { items } = await request(host, 'thread.timeline', { thread_id: id, limit: 100 });
  merge(host, id, items);
  const pending = await request(host, 'interaction.list', { thread_id: id });
  host.waiting.set(id, pending);
  tui.requestRender();
}
async function refresh(host) {
  const old = host === current() ? selected()?.id : undefined;
  host.threads = await request(host, 'thread.list');
  if (host === current()) {
    threadIndex = Math.max(0, host.threads.findIndex((t) => t.id === old));
    const id = selected()?.id;
    if (id) await load(host, id);
  }
  tui.requestRender();
}
const report = (e) => { message = e.message; tui.requestRender(); };

function receive(host, packet) {
  if (packet.id && host.pending.has(packet.id)) {
    const p = host.pending.get(packet.id);
    host.pending.delete(packet.id); clearTimeout(p.timeout);
    if (packet.error) p.reject(new Error(packet.error.message)); else p.resolve(packet.result);
    return;
  }
  const p = packet.params ?? {};
  switch (packet.method) {
    case 'event.item':
      merge(host, p.thread_id, [p]);
      if (['assistant_message', 'status', 'error'].includes(p.kind)) host.live.delete(p.thread_id);
      if (p.kind === 'status' || p.kind === 'error') host.waiting.delete(p.thread_id);
      if (p.kind === 'interaction' && p.payload?.resolved) {
        host.waiting.set(p.thread_id, (host.waiting.get(p.thread_id) ?? []).filter((e) => e.id !== p.payload.id));
      }
      break;
    case 'event.interaction': {
      const pending = host.waiting.get(p.thread_id) ?? [];
      host.waiting.set(p.thread_id, [...pending.filter((e) => e.id !== p.data.id), p.data]);
      break;
    }
    case 'event.delta':
      if (p.data?.delta && p.data.type !== 'thinking_delta') {
        host.live.set(p.thread_id, ((host.live.get(p.thread_id) ?? '') + p.data.delta).slice(-16000));
      } else if (host === current() && selected()?.id === p.thread_id && p.data?.type === 'extension_ui_request' && !['setStatus', 'setWidget', 'setTitle'].includes(p.data.method)) {
        message = `Pi UI ${p.data.method}: ${p.data.message ?? p.data.text ?? JSON.stringify(p.data)}`;
      }
      break;
    case 'event.thread_state': {
      const thread = host.threads.find((t) => t.id === p.thread_id);
      if (thread) thread.state = p.state;
      else refresh(host).catch(report);
      break;
    }
    case 'resync_required': host.live.clear(); refresh(host).catch(report); break;
  }
  tui.requestRender();
}
function connect(host) {
  if (exiting || host.child) return;
  const { command, args } = host.target;
  host.phase = 'connecting';
  const child = spawn(command, args, { stdio: ['pipe', 'pipe', 'pipe'] });
  let stderr = '';
  child.stderr.setEncoding('utf8');
  child.stderr.on('data', (part) => { stderr = (stderr + part).slice(-4096); });
  tui.requestRender();
  host.child = child;
  child.stdin.on('error', () => {});
  child.on('error', (error) => { host.diagnostic = error.message; tui.requestRender(); });
  createInterface({ input: child.stdout }).on('line', (line) => {
    try { receive(host, JSON.parse(line)); } catch (e) { report(e); }
  });
  child.once('close', (code) => {
    host.phase = 'offline';
    host.diagnostic = clean(stderr).trim().split('\n').filter(Boolean).at(-1) || host.diagnostic || `Proxy exited (${code ?? 'signal'})`;
    host.child = undefined; host.live.clear(); host.waiting.clear();
    for (const p of host.pending.values()) { clearTimeout(p.timeout); p.reject(new Error('Disconnected; cached history retained')); }
    host.pending.clear(); tui.requestRender();
    if (!exiting) host.retry = setTimeout(() => connect(host), 1500);
  });
  request(host, 'daemon.hello', { client_version: '0.1.0' })
    .then(({ adapters }) => {
      host.adapters = (adapters ?? []).sort((a, b) => Number(b.name === 'pi') - Number(a.name === 'pi') || a.name.localeCompare(b.name));
      return request(host, 'stream.subscribe', { threads: 'all' });
    })
    .then(() => refresh(host))
    .then(() => { host.phase = 'online'; host.diagnostic = ''; tui.requestRender(); })
    .catch((error) => {
      if (host.child !== child) return;
      host.diagnostic = error.message;
      child.kill();
      tui.requestRender();
    });
}

function itemText(item) {
  const p = item.payload;
  const text = p.text ?? p.status ?? p.error ?? (Array.isArray(p.content) ? p.content.map((c) => c.text ?? '').join('') : undefined);
  const labels = { user_message: 'You', assistant_message: 'Assistant', error: 'Error', interaction: 'Interaction', handoff: 'Handoff' };
  return `${labels[item.kind] ?? item.kind}: ${typeof text === 'string' ? text : JSON.stringify(text ?? p)}`;
}
function transcript(host, id, width, capacity, diffText) {
  const key = `${hosts.indexOf(host)}:${id}`;
  const history = host.history.get(id) ?? [];
  const rawItems = toolsOnly ? history.filter((item) => item.kind === 'tool_call' || item.kind === 'tool_result') : history.filter((item) => item.kind !== 'status');
  const items = mergeToolEvents(rawItems);
  const rows = diffText === undefined ? items.flatMap((item) => {
    const cacheKey = `${key}:${item.seq}:${toolsOnly}`;
    let component = componentCache.get(cacheKey);
    if (!component) {
      component = messageComponent(item, paint, markdown, toolsOnly);
      if (component) componentCache.set(cacheKey, component);
      if (componentCache.size > 200) componentCache.delete(componentCache.keys().next().value);
    }
    if (component) return renderMessage(component, width);
    const lines = clean(itemText(item)).split('\n');
    const role = { error: 'error', interaction: 'waiting', handoff: 'accent' }[item.kind];
    if (role) lines[0] = paint(role, lines[0]);
    return lines;
  }) : clean(diffText).split('\n').flatMap((line) => wrapTextWithAnsi(line, width));
  const live = host.live.get(id);
  if (diffText === undefined && live && !toolsOnly) {
    const liveComponent = messageComponent({ kind: 'assistant_message', payload: { text: live } }, paint, markdown, false);
    if (liveComponent) rows.push(...renderMessage(liveComponent, width));
  }
  const offset = Math.min(offsets.get(key) ?? 0, Math.max(0, rows.length - capacity));
  if (offsets.has(key)) offsets.set(key, offset);
  const end = rows.length - offset;
  return rows.slice(Math.max(0, end - capacity), end).map((line) => truncateToWidth(line, width));
}
function changeSelection(delta) {
  const host = current();
  threadIndex = (threadIndex + delta + host.threads.length) % (host.threads.length || 1);
  diff = undefined;
  if (selected() && host.child) load(host, selected().id).catch(report);
}
async function cancelRun(host, id) {
  const run = host.history.get(id)?.findLast((item) => item.kind === 'user_message')?.run_id ?? host.receipts.get(id)?.run_id;
  if (!run) throw new Error('No active run to cancel.');
  await request(host, 'run.cancel', { thread_id: id, run_id: run });
  message = 'Cancellation accepted';
  tui.requestRender();
}
async function createThread(host, harness, cwd, title) {
  if (!cwd.trim()) throw new Error('Enter a project path on the selected host.');
  const params = { harness, cwd: cwd.trim() };
  if (title?.trim()) params.title = title.trim();
  const created = await request(host, 'thread.create', params);
  await refresh(host);
  if (host === current()) {
    threadIndex = Math.max(0, host.threads.findIndex((thread) => thread.id === created.id));
    await load(host, created.id);
  }
}
async function sendExplicitCommand(host, thread, command, value) {
  const id = thread.id;
  checkCommandHarness(command, thread.harness);
  if (host.sending.has(id)) throw new Error('A message is already being sent to this thread.');
  const previous = host.retryDrafts.get(id);
  const key = previous?.prompt === value ? previous.key : randomUUID();
  host.sending.add(id);
  host.retryDrafts.set(id, { prompt: value, key });
  message = '';
  tui.requestRender();
  try {
    const params = { thread_id: id, client_msg_id: key, command: command.command, input: value };
    if (command.kind === 'skill') {
      params.name = command.name;
      params.args = command.args;
    }
    if (command.kind === 'compact' && command.args) params.args = command.args;
    const receipt = await request(host, 'run.command', params);
    host.receipts.set(id, receipt);
    host.retryDrafts.delete(id);
  } catch (error) {
    const failure = /unknown method.*run\.command/i.test(error.message)
      ? new Error('Explicit commands require a newer Kasuri daemon (run.command is unavailable).')
      : error;
    if (host === current() && selected()?.id === id && !input.getText()) input.setText(value);
    throw failure;
  } finally {
    host.sending.delete(id);
    tui.requestRender();
  }
}
function choose(title, items, accept) {
  const list = new SelectList(items.map(({ value, label }) => ({ value, label: clean(label) })), 5, selectTheme);
  dialog = { title, list };
  list.onCancel = () => { dialog = undefined; tui.requestRender(); };
  list.onSelect = ({ value }) => {
    dialog = undefined;
    Promise.resolve().then(() => accept(value)).catch(report).finally(() => tui.requestRender());
  };
}
function reviewRequest(host, id, e) {
  reviewedDelivery = { host, id, interaction: e.id };
  diff = e.target_thread_id
    ? `Delivery to ${e.target_title}\n${e.target_harness} · ${e.target_permission}\n${e.target_cwd} · ${e.target_thread_id}\n\n${e.message}`
    : [e.title ?? 'Permission request', e.action, e.message, ...(e.resources ?? []).map((resource) => `Resource: ${resource}`)].filter(Boolean).join('\n\n');
  offsets.set(`${hostIndex}:${id}`, Number.MAX_SAFE_INTEGER);
}
async function sendInteraction(host, id, event, answer) {
  if (!host.waiting.get(id)?.some((pending) => pending.id === event.id)) throw new Error('This request is no longer pending.');
  if (answer.confirmed && event.isSafetyCritical && (reviewedDelivery?.host !== host || reviewedDelivery.id !== id || reviewedDelivery.interaction !== event.id)) {
    throw new Error('Review the full request before approving it.');
  }
  await request(host, 'interaction.respond', { thread_id: id, interaction_id: event.id, input: answer });
  if (reviewedDelivery?.host === host && reviewedDelivery.id === id && reviewedDelivery.interaction === event.id) {
    reviewedDelivery = undefined;
    if (host === current() && selected()?.id === id) { diff = undefined; offsets.delete(`${hostIndex}:${id}`); }
  }
  message = 'Response accepted';
}
function openSettings(host, thread) {
  if (!thread) throw new Error('Select a thread first.');
  const update = async (field, value) => {
    await request(host, 'thread.update', { thread_id: thread.id, [field]: value });
    await refresh(host);
    message = 'Thread setting saved';
  };
  choose('Thread settings', [
    { value: 'model', label: 'Model' }, { value: 'reasoning', label: 'Reasoning level' }, { value: 'permission_mode', label: 'Permission mode' },
  ], async (field) => {
    if (field === 'permission_mode') {
      const options = host.adapters.find((adapter) => adapter.name === thread.harness)?.permission_modes ?? [];
      if (!options.length) throw new Error('No permission modes reported for this harness.');
      choose('Permission mode', options.map((value) => ({ value, label: value })), (value) => update(field, value));
      return;
    }
    message = 'Loading model choices…'; tui.requestRender();
    const result = await request(host, 'models.list', { thread_id: thread.id });
    if (host !== current() || thread.id !== selected()?.id) return;
    message = '';
    if (field === 'model') {
      if (!result.models.length) throw new Error('No configured models were reported by the harness.');
      choose('Model', result.models.map((model) => ({ value: model.id, label: model.id })), (value) => update(field, value));
      return;
    }
    const model = result.models.find(({ id }) => id === result.selected_model);
    const levels = model?.reasoning?.length ? model.reasoning : result.current_reasoning_levels
      ?? (thread.harness === 'pi' ? (model?.supports_reasoning ? ['off', 'minimal', 'low', 'medium', 'high'] : ['off']) : []);
    if (!levels.length) throw new Error('Choose a model with available reasoning levels first.');
    choose('Reasoning level', levels.map((value) => ({ value, label: value })), (value) => update(field, value));
  });
}
function openInteraction(host, id, event) {
  if (!event) throw new Error('No pending interaction');
  const title = event.title ?? event.action ?? 'Question from the harness';
  const respond = (answer) => sendInteraction(host, id, event, answer);
  if (event.method === 'confirm') {
    const reviewed = reviewedDelivery?.host === host && reviewedDelivery.id === id && reviewedDelivery.interaction === event.id;
    const options = [{ value: 'no', label: 'Decline' }];
    if (event.isSafetyCritical && !reviewed) options.push({ value: 'review', label: 'Review full request' });
    else options.push({ value: 'yes', label: 'Approve once' });
    choose(title, options, (value) => value === 'review' ? reviewRequest(host, id, event) : respond({ confirmed: value === 'yes' }));
  } else if (event.method === 'select' && Array.isArray(event.options)) {
    choose(title, [{ value: '-1', label: 'Cancel' }, ...event.options.map((label, index) => ({ value: String(index), label: String(label) }))],
      (value) => value === '-1' ? respond({ cancelled: true }) : respond({ value: event.options[Number(value)] }));
  } else {
    if (input.getText()) throw new Error('Finish or clear the current draft before opening an input request.');
    composer = { title: event.method === 'form' ? `${title} (JSON answer)` : title, submit: (value) => respond(event.method === 'form' ? { answer: JSON.parse(value) } : { value }) };
  }
}
const screen = {
  get focused() { return input.focused; },
  set focused(value) { input.focused = value; },
  invalidate() { input.invalidate(); },
  render(width) {
    const host = current(), t = selected(), id = t?.id;
    const totalRows = Math.max(10, process.stdout.rows || 24);
    const bodyHeight = Math.max(6, totalRows - 2);
    const showSidebar = sidebarOpen && !pinned && width >= 76;
    const sideWidth = showSidebar ? Math.min(28, Math.max(22, Math.floor(width * 0.28))) : 0;
    const mainWidth = showSidebar ? width - sideWidth - 3 : width;

    const statusText = t && host.phase === 'online'
      ? runStatus({ thread: t, history: host.history.get(id), sending: host.sending.has(id), receipt: host.receipts.get(id), waiting: host.waiting.get(id)?.length })
      : '';
    const leftTitle = t
      ? `${paint('bold', clean(t.title))} ${paint('muted', `· ${clean(t.harness)} · ${clean(t.model || 'default model')}`)}`
      : paint('muted', 'No thread selected · Press F2 to create a thread');
    const rightStatus = statusText ? paint(statusRole(statusText), clean(statusText)) : '';
    const headGap = Math.max(1, mainWidth - visibleWidth(leftTitle) - visibleWidth(rightStatus));
    const mainHeader = [
      truncateToWidth(rightStatus ? `${leftTitle}${' '.repeat(headGap)}${rightStatus}` : leftTitle, mainWidth),
      paint('border', '─'.repeat(mainWidth)),
    ];

    const alerts = [];
    const pushAlert = (role, text, maxLines = 3) => {
      for (const line of clean(text).split('\n').slice(0, maxLines)) alerts.push(paint(role, line));
    };
    if (host.diagnostic) pushAlert('error', `${host.target.name}: ${host.diagnostic}`, 2);
    const e = host.waiting.get(id)?.[0];
    if (e?.isSafetyCritical && e.target_thread_id) {
      pushAlert('waiting', `Approve delivery to ${e.target_title} (${e.target_harness}, ${e.target_permission}) — F4 to review or respond`, 1);
      pushAlert('waiting', `Target: ${e.target_cwd} · ${e.target_thread_id}`, 1);
      for (const line of clean(e.message).split('\n').slice(0, 3)) alerts.push(paint('waiting', `Message: ${line}`));
    } else if (e) {
      pushAlert('waiting', `Action: ${e.title ?? e.action ?? e.method} ${e.message ?? ''} ${JSON.stringify(e.options ?? e.resources ?? e.fields ?? '')} — F4 to respond`, 2);
    }
    if (message) pushAlert('muted', message, 2);

    const editorRows = input.render(mainWidth);
    const capacity = Math.max(1, bodyHeight - mainHeader.length - alerts.length - editorRows.length);

    let content = [];
    if (pinned && mainWidth >= 64) {
      const left = Math.floor((mainWidth - 3) / 2), right = mainWidth - 3 - left;
      const primary = [truncateToWidth(clean(t?.title ?? 'No thread'), left), ...transcript(host, id, left, capacity - 1, diff)];
      const secondary = [truncateToWidth(clean(`${pinned.host.target.name}: ${pinned.title}`), right), ...transcript(pinned.host, pinned.id, right, capacity - 1)];
      for (let i = 0; i < Math.max(primary.length, secondary.length); i++) {
        const line = primary[i] ?? '';
        content.push(line + ' '.repeat(Math.max(0, left - visibleWidth(line))) + paint('border', ' │ ') + (secondary[i] ?? ''));
      }
    } else if (!t || (diff === undefined && !(host.history.get(id)?.length) && !host.live.get(id))) {
      const hint = !t
        ? 'No thread selected. Press F2 to choose a harness and project.'
        : 'New thread ready. Type a prompt below, or run ! <command>.';
      content = mainWidth >= 44 && capacity >= 8
        ? ['', ...logo.map((line) => paint('accent', line)), '', paint('muted', hint)]
        : [paint('muted', hint)];
    } else {
      content = transcript(host, id, mainWidth, capacity, diff);
    }

    const paddedContent = content.slice(0, capacity).map((line) => truncateToWidth(line, mainWidth));
    while (paddedContent.length < capacity) paddedContent.push('');
    const rightPane = [
      ...mainHeader,
      ...paddedContent,
      ...alerts.map((line) => truncateToWidth(line, mainWidth)),
      ...editorRows.map((line) => truncateToWidth(line, mainWidth)),
    ].slice(0, bodyHeight);
    while (rightPane.length < bodyHeight) rightPane.push('');

    const bodyRows = [];
    if (showSidebar) {
      const selectedIdx = Math.max(0, host.threads.findIndex((thread) => thread.id === id));
      lastLayout = { showSidebar: true, sideWidth, headerRows: SIDEBAR_HEADER_ROWS, ...sidebarWindow(host.threads.length, selectedIdx, bodyHeight, SIDEBAR_HEADER_ROWS) };
      const side = renderSidebar({ host, selectedId: id, width: sideWidth, height: bodyHeight, paint });
      const divider = paint('border', ' │ ');
      for (let i = 0; i < bodyHeight; i++) {
        const left = side[i] ?? '';
        bodyRows.push(left + ' '.repeat(Math.max(0, sideWidth - visibleWidth(left))) + divider + rightPane[i]);
      }
    } else {
      lastLayout = { showSidebar: false, sideWidth: 0, start: 0, count: 0 };
      bodyRows.push(...rightPane);
    }

    const phaseRole = host.phase === 'online' ? 'ok' : host.phase === 'offline' ? 'error' : 'waiting';
    const barLeft = `${paint('bold', paint('accent', '◆ Kasuri'))} ${paint('muted', '·')} ${paint(phaseRole, clean(`${host.target.name} ${host.phase}`))}`;
    const selection = tui.hasActiveSelection();
    const copyStatus = selection ? `${copyFeedback ? `${copyFeedback} · ` : ''}Text selected · Ctrl+C copy` : '';
    const barRight = copyStatus ? paint('accent', copyStatus) : paint('muted', 'F2 new · F3 threads · F4 respond · F5 settings · F6 tools · F7 sidebar · Tab host');
    const barGap = Math.max(2, width - visibleWidth(barLeft) - visibleWidth(barRight));
    const statusBar = truncateToWidth(
      visibleWidth(barLeft) + 2 + visibleWidth(barRight) <= width ? `${barLeft}${' '.repeat(barGap)}${barRight}` : (copyStatus ? barRight : barLeft),
      width,
    );

    let frame = [...bodyRows, paint('border', '─'.repeat(width)), statusBar];
    if (dialog) {
      const modalWidth = Math.max(24, Math.min(56, width - 10));
      frame = renderModalOverlay(frame, {
        title: clean(dialog.title),
        lines: dialog.list.render(modalWidth),
        width,
        paint,
      });
    } else if (composer) {
      const modalWidth = Math.max(28, Math.min(58, width - 10));
      const lines = [
        ...(composer.hint ? [paint('muted', clean(composer.hint)), ''] : []),
        ...input.render(modalWidth),
      ];
      frame = renderModalOverlay(frame, {
        title: clean(composer.title),
        lines,
        footer: composer.busy ? 'Submitting…' : 'Enter submit · Esc cancel',
        width,
        paint,
      });
    } else if (pickerIndex !== undefined) {
      const maxVisible = Math.max(3, Math.min(10, bodyHeight - 6));
      const start = Math.max(0, pickerIndex - Math.floor(maxVisible / 2));
      const lines = host.threads.slice(start, start + maxVisible).map((thread, index) => {
        const active = start + index === pickerIndex;
        const label = clean(`${active ? '›' : ' '} ${thread.title} · ${thread.harness} · ${thread.state}`);
        return active ? paint('accent', paint('bold', label)) : label;
      });
      frame = renderModalOverlay(frame, {
        title: 'Threads',
        lines,
        footer: '↑/↓ select · Enter open · Esc close',
        width,
        paint,
      });
    }
    return frame;
  },
  handleMouse(event) {
    if (event.type === 'press' && event.button === 'left') copyFeedback = '';
    if (event.type === 'wheel' && event.wheelDelta) {
      const up = event.wheelDelta < 0;
      if (lastLayout.showSidebar && event.x < lastLayout.sideWidth) {
        if (current().threads.length) changeSelection(up ? -1 : 1);
      } else {
        const keyId = `${hostIndex}:${selected()?.id}`;
        offsets.set(keyId, Math.max(0, (offsets.get(keyId) ?? 0) + (up ? 3 : -3)));
      }
      return { handled: true, render: true };
    }
    if (event.button === 'left' && (event.type === 'press' || event.type === 'click')) {
      if (lastLayout.showSidebar && event.x < lastLayout.sideWidth) {
        const idx = sidebarThreadIndexAtY(event.y, lastLayout);
        if (idx >= 0 && idx < current().threads.length) {
          dialog = undefined;
          pickerIndex = undefined;
          changeSelection(idx - threadIndex);
          return { handled: true, render: true };
        }
      }
    }
    return undefined;
  },
  handleInput(key) {
    if (matchesKey(key, Key.ctrl('c'))) {
      if (tui.hasActiveSelection()) { void tui.copyActiveSelectionToClipboard(); return; }
      return shutdown();
    }
    if (dialog) {
      dialog.list.handleInput(key);
    } else if (composer) {
      if (composer.busy) return;
      if (matchesKey(key, Key.escape)) { composer = undefined; input.setText(''); }
      else input.handleInput(key);
    } else if (matchesKey(key, Key.f7)) {
      sidebarOpen = !sidebarOpen;
    } else if (matchesKey(key, Key.f6)) {
      toolsOnly = !toolsOnly; diff = undefined;
      message = toolsOnly ? 'Tool details · F6 to return to conversation' : '';
    } else if (matchesKey(key, Key.f5)) {
      try { openSettings(current(), selected()); } catch (error) { report(error); }
    } else if (matchesKey(key, Key.f4)) {
      try { openInteraction(current(), selected()?.id, current().waiting.get(selected()?.id)?.[0]); } catch (error) { report(error); }
    } else if (matchesKey(key, Key.f3)) {
      if (pickerIndex !== undefined) pickerIndex = undefined;
      else if (current().threads.length) pickerIndex = threadIndex;
      else message = 'No threads yet. Use F2 to create one.';
    } else if (pickerIndex !== undefined) {
      const last = current().threads.length - 1;
      if (matchesKey(key, Key.escape)) pickerIndex = undefined;
      else if (matchesKey(key, Key.up)) pickerIndex = Math.max(0, pickerIndex - 1);
      else if (matchesKey(key, Key.down)) pickerIndex = Math.max(0, Math.min(last, pickerIndex + 1));
      else if (matchesKey(key, Key.enter)) {
        if (last >= 0) changeSelection(Math.min(last, pickerIndex) - threadIndex);
        pickerIndex = undefined;
      }
    } else if (matchesKey(key, Key.f2) && !input.getText()) {
      if (current().phase !== 'online') message = 'Connect to a host before creating a thread.';
      else {
        const host = current();
        if (!host.adapters.length) message = 'This host reports no available harness adapters.';
        else choose('New thread · choose a harness', host.adapters.map(({ name }) => ({ value: name, label: name })), (harness) => {
          composer = {
            title: `Project directory on ${host.target.name} · ${harness}`,
            hint: 'Enter a project path (e.g. ~/projects/kasuri)',
            submit: async (cwd) => {
              if (!cwd.trim()) throw new Error('Enter a project path on the selected host.');
              composer = {
                title: `Project name · ${harness}`,
                hint: 'Optional — leave empty to use the folder name',
                submit: (title) => createThread(host, harness, cwd, title),
              };
            },
          };
        });
      }
    } else if (input.capturesViewportInput) {
      input.handleInput(key);
    } else if (matchesKey(key, Key.escape) && !input.getText()) {
      if (diff !== undefined) diff = undefined;
      else {
        const host = current(), thread = selected();
        if (host.phase === 'online' && ['starting', 'running'].includes(thread?.state)) cancelRun(host, thread.id).catch(report);
      }
    } else if (matchesKey(key, Key.tab) && !input.getText()) {
      hostIndex = (hostIndex + 1) % hosts.length; threadIndex = 0; diff = undefined;
      if (current().child) refresh(current()).catch(report);
    } else if (matchesKey(key, Key.ctrl('up'))) changeSelection(-1);
    else if (matchesKey(key, Key.ctrl('down'))) changeSelection(1);
    else if (matchesKey(key, Key.pageUp) || matchesKey(key, Key.pageDown)) {
      const keyId = `${hostIndex}:${selected()?.id}`;
      const delta = matchesKey(key, Key.pageUp) ? 8 : -8;
      offsets.set(keyId, Math.max(0, (offsets.get(keyId) ?? 0) + delta));
    } else input.handleInput(key);
    tui.requestRender();
  },
};
input.onSubmit = (value) => {
  const host = current(), t = selected(), id = t?.id;
  const promise = (async () => {
    if (composer) {
      const active = composer;
      if (active.busy) return;
      active.busy = true;
      tui.requestRender();
      try { await active.submit(value); }
      catch (error) { if (composer === active) input.setText(value); throw error; }
      finally { active.busy = false; }
      if (composer === active) composer = undefined;
      message = ''; tui.requestRender(); return;
    }
    if (!value.trim()) return;
    if (host.phase !== 'online') throw new Error(`${host.target.name} is ${host.phase}; see the connection status above.`);
    const explicit = parseInputCommand(value);
    if (value.startsWith('/new ')) {
      const [, harness, cwd] = value.match(/^\/new\s+(\S+)\s+(.+)$/) ?? [];
      if (!cwd) throw new Error('Usage: /new HARNESS /path');
      await createThread(host, harness, cwd);
    } else if (value.startsWith('!')) {
      const command = value.slice(1).trim();
      if (!command) throw new Error('Usage: ! <command>');
      message = `Running: ! ${command}`;
      tui.requestRender();
      const result = await request(host, 'shell.exec', { thread_id: id ?? '', command });
      if (host === current() && selected()?.id === id) {
        const header = `$ ${result.command}  (${result.cwd}, exit ${result.exit_code}${result.timed_out ? ', timed out' : ''})`;
        const body = result.output?.trimEnd() || '(no output)';
        diff = `${header}\n\n${body}${result.truncated ? '\n… (output truncated)' : ''}`;
        message = `! ${result.command} exited ${result.exit_code} · Esc to return`;
      }
    } else if (explicit) {
      if (!id) throw new Error('Create a thread first');
      await sendExplicitCommand(host, t, explicit, value);
    } else if (value === '/sidebar') {
      sidebarOpen = !sidebarOpen;
    } else {
      if (!id) throw new Error('Create a thread first');
      if (value === '/split') {
        pinned = pinned?.host === host && pinned.id === id ? undefined : { host, id, title: t.title };
        if (pinned && host.child) await load(host, id);
      } else if (value.startsWith('/settings ')) {
        const [field, ...rest] = value.slice(10).trim().split(/\s+/);
        const names = { model: 'model', reasoning: 'reasoning', permission: 'permission_mode' };
        if (!Object.hasOwn(names, field) || rest.length !== 1) throw new Error('Usage: /settings model|reasoning|permission VALUE');
        await request(host, 'thread.update', { thread_id: id, [names[field]]: rest[0] });
        await refresh(host);
      } else if (value === '/tools') {
        toolsOnly = !toolsOnly;
        diff = undefined;
      } else if (value === '/models') {
        const result = await request(host, 'models.list', { thread_id: id });
        const rows = result.models.map((model) => `${model.id}${model.reasoning?.length ? ' (' + model.reasoning.join(', ') + ')' : ''}`);
        const levels = result.current_reasoning_levels?.join(', ');
        if (host === current() && selected()?.id === id) diff = ['Use /settings model <ID> with the exact ID shown below', levels && `Current model reasoning levels: ${levels}`, ...rows].filter(Boolean).join('\n');
      } else if (value === '/usage') {
        const result = await request(host, 'usage.get', { thread_id: id });
        if (host === current() && selected()?.id === id) diff = `${result.source} (${result.scope})\n${JSON.stringify(result.stats, null, 2)}`;
      } else if (value === '/diff') {
        const { diff: result } = await request(host, 'diff.get', { thread_id: id });
        if (host === current() && selected()?.id === id) diff = result || '(no tracked changes)';
      } else if (value === '/cancel') {
        await cancelRun(host, id);
      } else if (value === '/review') {
        const e = host.waiting.get(id)?.[0];
        if (!e?.isSafetyCritical) throw new Error('No safety-critical approval pending');
        reviewRequest(host, id, e);
      } else if (value === '/yes' || value === '/no' || value.startsWith('/answer ')) {
        const e = host.waiting.get(id)?.[0];
        if (!e) throw new Error('No pending interaction');
        const answer = value === '/yes' ? { confirmed: true } : value === '/no' ? { cancelled: true } : e.method === 'form' ? { answer: JSON.parse(value.slice(8)) } : { value: value.slice(8) };
        await sendInteraction(host, id, e, answer);
      } else {
        diff = undefined;
        if (host.sending.has(id)) throw new Error('A message is already being sent to this thread.');
        const previous = host.retryDrafts.get(id);
        const key = previous?.prompt === value ? previous.key : randomUUID();
        host.sending.add(id);
        host.retryDrafts.set(id, { prompt: value, key });
        message = '';
        tui.requestRender();
        try {
          const receipt = await request(host, 'run.send', { thread_id: id, client_msg_id: key, prompt: value });
          host.receipts.set(id, receipt);
          host.retryDrafts.delete(id);
        } catch (error) {
          if (host === current() && selected()?.id === id && !input.getText()) input.setText(value);
          throw error;
        } finally {
          host.sending.delete(id);
          tui.requestRender();
        }
      }
    }
    message = ''; tui.requestRender();
  })();
  input.setText(''); promise.catch(report);
};
function shutdown() {
  if (exiting) return;
  exiting = true; tui.stop();
  for (const h of hosts) { clearTimeout(h.retry); h.child?.kill(); }
}
process.on('SIGTERM', shutdown);
process.on('SIGINT', shutdown);
tui.addChild(screen); tui.setFocus(screen); tui.start();
for (const host of hosts) connect(host);
