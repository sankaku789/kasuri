export default function (pi) {
  const token = process.env.KASURI_MCP_TOKEN;
  delete process.env.KASURI_MCP_TOKEN;
  const active = new Set();
  let ui;
  const publish = () => ui?.setStatus('kasuri-background', String(active.size));
  pi.on('session_start', (_event, ctx) => {
    ui = ctx.ui;
    publish();
  });
  pi.events.on('subagent:async-started', ({ id } = {}) => {
    if (typeof id === 'string' && id) { active.add(id); publish(); }
  });
  pi.events.on('subagent:async-complete', ({ id } = {}) => {
    if (typeof id === 'string' && active.delete(id)) publish();
  });
  if (!token || !process.env.KASURI_MCP_BIN || typeof pi.registerMcpServer !== 'function') return;
  pi.registerMcpServer('kasuri', {
    command: process.env.KASURI_MCP_BIN,
    args: ['mcp-bridge'],
    env: { KASURI_HOME: process.env.KASURI_HOME, KASURI_MCP_TOKEN: token },
    exposure: 'direct',
    timeout: 130,
  });
}
