export const MIN_AMOUNT_CENTS = 100;
export const MAX_AMOUNT_CENTS = 10_000_000;

export type MoneyParseError =
  | 'empty'
  | 'invalid_format'
  | 'too_many_decimals'
  | 'below_minimum'
  | 'above_maximum';

export type MoneyParseResult =
  | { ok: true; cents: number }
  | { ok: false; error: MoneyParseError };

/**
 * Parse a currency display string into integer USD cents without floating-point math.
 * Accepts "100", "100.0", "100.01". Rejects more than two decimal places.
 */
export function parseDollarsToCents(input: string): MoneyParseResult {
  const trimmed = input.trim();
  if (!trimmed) {
    return { ok: false, error: 'empty' };
  }

  if (!/^\d+(\.\d{0,2})?$/.test(trimmed)) {
    if (/^\d+\.\d{3,}$/.test(trimmed)) {
      return { ok: false, error: 'too_many_decimals' };
    }
    return { ok: false, error: 'invalid_format' };
  }

  const [wholePart, fractionPart = ''] = trimmed.split('.');
  const dollars = Number.parseInt(wholePart, 10);
  if (!Number.isFinite(dollars)) {
    return { ok: false, error: 'invalid_format' };
  }

  const fraction = (fractionPart + '00').slice(0, 2);
  const centsPart = Number.parseInt(fraction, 10);
  const cents = dollars * 100 + centsPart;

  if (cents < MIN_AMOUNT_CENTS) {
    return { ok: false, error: 'below_minimum' };
  }
  if (cents > MAX_AMOUNT_CENTS) {
    return { ok: false, error: 'above_maximum' };
  }

  return { ok: true, cents };
}

/** Format integer cents as a USD display string, e.g. 10001 -> "$100.01". */
export function formatCents(cents: number, currency = 'USD'): string {
  const sign = cents < 0 ? '-' : '';
  const absolute = Math.abs(Math.trunc(cents));
  const dollars = Math.floor(absolute / 100);
  const remainder = absolute % 100;
  const formatted = `${dollars}.${remainder.toString().padStart(2, '0')}`;
  if (currency === 'USD') {
    return `${sign}$${formatted}`;
  }
  return `${sign}${formatted} ${currency}`;
}
