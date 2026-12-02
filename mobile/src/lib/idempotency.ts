import * as Crypto from 'expo-crypto';

/** Cryptographically secure printable ASCII idempotency key (UUID v4). */
export function createIdempotencyKey(): string {
  return Crypto.randomUUID();
}

export function purchasePayloadKey(merchantName: string, amountCents: number): string {
  return `${merchantName.trim()}\0${amountCents}`;
}
