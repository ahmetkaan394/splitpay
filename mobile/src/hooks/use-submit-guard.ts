import { useRef, useState } from 'react';

import { createIdempotencyKey, purchasePayloadKey } from '@/lib/idempotency';

type SubmitFn<T> = (idempotencyKey: string) => Promise<T>;

/**
 * Prevents duplicate in-flight submissions and reuses the same Idempotency-Key
 * across retries of an unchanged purchase payload. Mints a new key when the
 * logical payload changes or after a successful submit.
 */
export function useSubmitGuard() {
  const inFlightRef = useRef(false);
  const keyRef = useRef<string | null>(null);
  const payloadRef = useRef<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  function reset() {
    keyRef.current = null;
    payloadRef.current = null;
    inFlightRef.current = false;
    setSubmitting(false);
  }

  async function runExclusive<T>(
    merchantName: string,
    amountCents: number,
    submit: SubmitFn<T>,
  ): Promise<T | undefined> {
    if (inFlightRef.current) {
      return undefined;
    }

    const nextPayload = purchasePayloadKey(merchantName, amountCents);
    if (payloadRef.current !== nextPayload || !keyRef.current) {
      keyRef.current = createIdempotencyKey();
      payloadRef.current = nextPayload;
    }

    const key = keyRef.current;
    inFlightRef.current = true;
    setSubmitting(true);
    try {
      const result = await submit(key);
      keyRef.current = null;
      payloadRef.current = null;
      return result;
    } finally {
      inFlightRef.current = false;
      setSubmitting(false);
    }
  }

  /** Stable key for the current logical attempt (tests / inspection). */
  function peekKey(): string | null {
    return keyRef.current;
  }

  function isInFlight(): boolean {
    return inFlightRef.current;
  }

  return { runExclusive, submitting, reset, peekKey, isInFlight };
}

/** Pure helper for unit tests without React. */
export function createSubmitGuardState() {
  let inFlight = false;
  let key: string | null = null;
  let payload: string | null = null;

  return {
    isInFlight: () => inFlight,
    peekKey: () => key,
    reset: () => {
      inFlight = false;
      key = null;
      payload = null;
    },
    async runExclusive<T>(
      merchantName: string,
      amountCents: number,
      submit: SubmitFn<T>,
      createKey: () => string = createIdempotencyKey,
    ): Promise<T | undefined> {
      if (inFlight) {
        return undefined;
      }
      const nextPayload = purchasePayloadKey(merchantName, amountCents);
      if (payload !== nextPayload || !key) {
        key = createKey();
        payload = nextPayload;
      }
      const currentKey = key;
      inFlight = true;
      try {
        const result = await submit(currentKey);
        key = null;
        payload = null;
        return result;
      } finally {
        inFlight = false;
      }
    },
  };
}
