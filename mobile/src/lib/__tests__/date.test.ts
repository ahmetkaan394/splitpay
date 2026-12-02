import { formatCalendarDate } from '@/lib/date';

describe('formatCalendarDate', () => {
  it('formats YYYY-MM-DD without timezone shifting the day', () => {
    expect(formatCalendarDate('2026-12-01')).toBe('Dec 1, 2026');
    expect(formatCalendarDate('2026-01-15')).toBe('Jan 15, 2026');
  });

  it('returns the original string when invalid', () => {
    expect(formatCalendarDate('not-a-date')).toBe('not-a-date');
  });
});
