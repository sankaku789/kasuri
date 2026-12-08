const SGR_MOUSE = /^\x1b\[<(\d+);(\d+);(\d+)([Mm])$/;

export function parseMouseEvent(data) {
  const match = SGR_MOUSE.exec(data);
  if (!match) return null;
  const code = Number(match[1]);
  const col = Number(match[2]);
  const row = Number(match[3]);
  const pressed = match[4] === 'M';
  if (code === 64 && pressed) return { type: 'wheel_up', col, row };
  if (code === 65 && pressed) return { type: 'wheel_down', col, row };
  if (code === 0 && pressed) return { type: 'click', col, row };
  return { type: 'other', col, row };
}

export function sidebarThreadIndexAtRow(row, { start = 0, count = 0, headerRows = 3 } = {}) {
  if (row <= headerRows) return -1;
  const offset = Math.floor((row - headerRows - 1) / 2);
  if (offset < 0 || offset >= count) return -1;
  return start + offset;
}
