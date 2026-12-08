import { backgroundAnsi, foregroundAnsi, getTerminalColorMode, parseColor } from '@earendil-works/pi-tui';
import dark from './pi-ui/dark.json' with { type: 'json' };
import light from './pi-ui/light.json' with { type: 'json' };

const roles = {
  accent: 'accent', user: 'userMessageText', assistant: 'text', tool: 'toolTitle', muted: 'muted',
  waiting: 'warning', error: 'error', ok: 'success', border: 'border',
};
const emphases = { bold: [1, 22], italic: [3, 23], underline: [4, 24], strike: [9, 29] };

export function createTheme(enabled, { appearance = 'dark', mode = getTerminalColorMode() } = {}) {
  const theme = appearance === 'light' ? light : dark;
  const colors = new Map(Object.entries(theme.colors).map(([token, value]) => [token, parseColor(theme.vars[value] ?? value)]));
  return (role, value) => {
    if (!enabled || !value) return value;
    if (emphases[role]) {
      const [start, end] = emphases[role];
      return `\x1b[${start}m${value}\x1b[${end}m`;
    }
    const background = role.endsWith('Bg');
    const color = colors.get(roles[role] ?? role);
    return color ? `${background ? backgroundAnsi(color, mode) : foregroundAnsi(color, mode)}${value}\x1b[${background ? 49 : 39}m` : value;
  };
}

export function markdownTheme(paint) {
  return Object.fromEntries(Object.entries({ heading: 'mdHeading', link: 'mdLink', linkUrl: 'mdLinkUrl', code: 'mdCode', codeBlock: 'mdCodeBlock', codeBlockBorder: 'mdCodeBlockBorder', quote: 'mdQuote', quoteBorder: 'mdQuoteBorder', hr: 'mdHr', listBullet: 'mdListBullet', bold: 'bold', italic: 'italic', strikethrough: 'strike', underline: 'underline' }).map(([key, role]) => [key, (value) => paint(role, value)]));
}

export function statusRole(label) {
  if (label.startsWith('Failed')) return 'error';
  if (label.startsWith('Waiting') || label === 'Interrupted') return 'waiting';
  if (label === 'Completed') return 'ok';
  if (/^(Running|Sending|Accepted)/.test(label)) return 'accent';
  return 'muted';
}
