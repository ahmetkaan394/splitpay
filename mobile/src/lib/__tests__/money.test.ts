import { formatCents, parseDollarsToCents } from '@/lib/money';

describe('parseDollarsToCents', () => {
  it('parses 100.01 to 10001 without float drift', () => {
    expect(parseDollarsToCents('100.01')).toEqual({ ok: true, cents: 10001 });
  });

  it('parses whole dollars', () => {
    expect(parseDollarsToCents('100')).toEqual({ ok: true, cents: 10000 });
  });

  it('rejects amounts below one dollar', () => {
    expect(parseDollarsToCents('0.99')).toEqual({ ok: false, error: 'below_minimum' });
  });

  it('rejects more than two decimal places', () => {
    expect(parseDollarsToCents('10.123')).toEqual({ ok: false, error: 'too_many_decimals' });
  });

  it('rejects empty and invalid formats', () => {
    expect(parseDollarsToCents('')).toEqual({ ok: false, error: 'empty' });
    expect(parseDollarsToCents('abc')).toEqual({ ok: false, error: 'invalid_format' });
    expect(parseDollarsToCents('19.99.1')).toEqual({ ok: false, error: 'invalid_format' });
  });

  it('rejects above maximum', () => {
    expect(parseDollarsToCents('100000.01')).toEqual({ ok: false, error: 'above_maximum' });
  });
});

describe('formatCents', () => {
  it('formats cents as USD', () => {
    expect(formatCents(10001)).toBe('$100.01');
    expect(formatCents(7500)).toBe('$75.00');
    expect(formatCents(1)).toBe('$0.01');
  });
});
