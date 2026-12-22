/** Weekdays (0 = Sunday) as the cron list an inject node stores: "*", "1-5", "0,6". */

/** The days of a cron list, or null when checkboxes cannot show it. Empty means every day. */
export function parseWeekdays(list: string): Set<number> | null {
  const days = new Set<number>();
  const text = list.trim();
  if (text === '' || text === '*') return new Set([0, 1, 2, 3, 4, 5, 6]);
  for (const part of text.split(',')) {
    const match = /^([0-7])(?:-([0-7]))?$/.exec(part.trim());
    if (!match) return null;
    const from = Number(match[1]);
    const to = match[2] === undefined ? from : Number(match[2]);
    if (to < from) return null;
    for (let day = from; day <= to; day++) days.add(day % 7);
  }
  return days;
}

export function formatWeekdays(days: Set<number>): string {
  if (days.size === 7) return '*';
  const sorted = [...days].sort((a, b) => a - b);
  const parts: string[] = [];
  for (let i = 0; i < sorted.length; ) {
    let end = i;
    while (end + 1 < sorted.length && sorted[end + 1] === sorted[end] + 1) end++;
    if (end - i >= 2) parts.push(`${sorted[i]}-${sorted[end]}`);
    else for (let k = i; k <= end; k++) parts.push(String(sorted[k]));
    i = end + 1;
  }
  return parts.join(',');
}
