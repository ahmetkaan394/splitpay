/**
 * Format a calendar YYYY-MM-DD date for display without timezone day-shifts.
 * Never use `new Date("YYYY-MM-DD")`, which parses as UTC midnight.
 */
export function formatCalendarDate(isoDate: string): string {
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(isoDate.trim());
  if (!match) {
    return isoDate;
  }
  const [, year, month, day] = match;
  const months = [
    'Jan',
    'Feb',
    'Mar',
    'Apr',
    'May',
    'Jun',
    'Jul',
    'Aug',
    'Sep',
    'Oct',
    'Nov',
    'Dec',
  ];
  const monthIndex = Number.parseInt(month, 10) - 1;
  if (monthIndex < 0 || monthIndex > 11) {
    return isoDate;
  }
  return `${months[monthIndex]} ${Number.parseInt(day, 10)}, ${year}`;
}
