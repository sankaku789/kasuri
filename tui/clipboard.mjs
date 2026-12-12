import { spawn } from 'node:child_process';
import { release } from 'node:os';

const windowsScript = '[Console]::InputEncoding=[Text.Encoding]::ASCII; $ErrorActionPreference="Stop"; $value=[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String([Console]::In.ReadToEnd())); Set-Clipboard -Value $value';

export function clipboardCommand(platform, env, kernel = release()) {
  if (platform === 'win32' || (platform === 'linux' && /microsoft/i.test(kernel))) {
    return ['powershell.exe', ['-NoProfile', '-NonInteractive', '-Command', windowsScript], 'base64'];
  }
  if (platform === 'darwin') return ['pbcopy', [], 'utf8'];
  if (env.WAYLAND_DISPLAY) return ['wl-copy', ['-t', 'text/plain'], 'utf8'];
  if (env.DISPLAY) return ['xclip', ['-selection', 'clipboard'], 'utf8'];
  return undefined;
}

export async function copySelection(text, { platform = process.platform, env = process.env, kernel, launch = spawn } = {}) {
  const target = clipboardCommand(platform, env, kernel);
  if (!target) return 'Clipboard unavailable: use terminal selection (Shift + drag)';
  const [command, args, encoding] = target;
  return new Promise((resolve) => {
    const child = launch(command, args, { stdio: ['pipe', 'ignore', 'ignore'], windowsHide: true });
    const timeout = setTimeout(() => { child.kill(); resolve(`Clipboard timed out (${command})`); }, 5000);
    const finish = (value) => { clearTimeout(timeout); resolve(value); };
    child.on('error', () => finish(`Clipboard unavailable (${command})`));
    child.on('exit', (code) => finish(code === 0 ? true : `Clipboard failed (${command})`));
    child.stdin.on('error', () => finish(`Clipboard failed (${command})`));
    child.stdin.end(encoding === 'base64' ? Buffer.from(text, 'utf8').toString('base64') : text);
  });
}
