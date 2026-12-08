import { truncateToWidth, visibleWidth } from '@earendil-works/pi-tui';

export function renderModalOverlay(baseRows, { title, lines, footer = '↑/↓ select · Enter confirm · Esc close', width, paint }) {
  const height = baseRows.length;
  if (width < 24 || height < 7) return baseRows;

  const contentLines = lines.length ? lines : [paint('muted', '(empty)')];
  const innerWidth = Math.min(
    width - 6,
    Math.max(32, Math.min(60, Math.max(visibleWidth(title) + 4, visibleWidth(footer), ...contentLines.map((line) => visibleWidth(line))))),
  );
  const boxWidth = innerWidth + 4;
  const maxBody = Math.max(1, height - 6);
  const body = contentLines.slice(0, maxBody);

  const titleText = ` ${truncateToWidth(title, innerWidth - 2)} `;
  const topDashes = Math.max(0, boxWidth - 3 - visibleWidth(titleText));
  const box = [
    `${paint('accent', '╭─')}${paint('bold', paint('accent', titleText))}${paint('accent', `${'─'.repeat(topDashes)}╮`)}`,
    ...body.map((line) => {
      const clipped = truncateToWidth(line, innerWidth);
      const pad = ' '.repeat(Math.max(0, innerWidth - visibleWidth(clipped)));
      return `${paint('accent', '│')} ${clipped}${pad} ${paint('accent', '│')}`;
    }),
    `${paint('accent', '├')}${paint('border', '─'.repeat(boxWidth - 2))}${paint('accent', '┤')}`,
    (() => {
      const clipped = truncateToWidth(paint('muted', footer), innerWidth);
      const pad = ' '.repeat(Math.max(0, innerWidth - visibleWidth(clipped)));
      return `${paint('accent', '│')} ${clipped}${pad} ${paint('accent', '│')}`;
    })(),
    paint('accent', `╰${'─'.repeat(boxWidth - 2)}╯`),
  ];

  const startRow = Math.max(0, Math.floor((height - box.length) / 2));
  const startCol = Math.max(0, Math.floor((width - boxWidth) / 2));
  const out = [...baseRows];
  for (let i = 0; i < box.length && startRow + i < height; i++) {
    const bg = out[startRow + i] ?? '';
    const left = truncateToWidth(bg, startCol, '');
    const leftPad = ' '.repeat(Math.max(0, startCol - visibleWidth(left)));
    out[startRow + i] = truncateToWidth(`${left}\x1b[0m${leftPad}${box[i]}`, width);
  }
  return out;
}
