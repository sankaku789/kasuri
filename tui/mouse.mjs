export function sidebarThreadIndexAtY(y, { start = 0, count = 0, headerRows = 3 } = {}) {
  if (y < headerRows) return -1;
  const offset = Math.floor((y - headerRows) / 2);
  if (offset < 0 || offset >= count) return -1;
  return start + offset;
}
