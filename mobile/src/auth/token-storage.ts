import * as SecureStore from 'expo-secure-store';

const REFRESH_TOKEN_KEY = 'splitpay.refresh_token';

export type SecureStoreAdapter = {
  getItemAsync: (key: string) => Promise<string | null>;
  setItemAsync: (key: string, value: string) => Promise<void>;
  deleteItemAsync: (key: string) => Promise<void>;
};

const defaultStore: SecureStoreAdapter = {
  getItemAsync: (key) => SecureStore.getItemAsync(key),
  setItemAsync: (key, value) => SecureStore.setItemAsync(key, value),
  deleteItemAsync: (key) => SecureStore.deleteItemAsync(key),
};

/**
 * Serialized credential store.
 *
 * Access JWT stays in memory only. Refresh tokens live in SecureStore.
 * All refresh-token writes/deletes run through a single queue so a deferred
 * write cannot finish after logout and restore credentials, and a User A write
 * cannot overwrite User B after an account switch.
 */
export class TokenStorage {
  private accessToken: string | null = null;
  private generation = 0;
  private chain: Promise<void> = Promise.resolve();
  private store: SecureStoreAdapter;

  constructor(store: SecureStoreAdapter = defaultStore) {
    this.store = store;
  }

  /** Test helper: replace SecureStore implementation. */
  setStore(store: SecureStoreAdapter): void {
    this.store = store;
  }

  getGeneration(): number {
    return this.generation;
  }

  /** Invalidate in-flight credential ops and return the new generation. */
  bumpGeneration(): number {
    this.generation += 1;
    return this.generation;
  }

  getAccessToken(): string | null {
    return this.accessToken;
  }

  setAccessToken(token: string | null): void {
    this.accessToken = token;
  }

  clearAccessToken(): void {
    this.accessToken = null;
  }

  private enqueue<T>(op: () => Promise<T>): Promise<T> {
    const run = this.chain.then(op, op);
    this.chain = run.then(
      () => undefined,
      () => undefined,
    );
    return run;
  }

  async getRefreshToken(): Promise<string | null> {
    return this.enqueue(() => this.store.getItemAsync(REFRESH_TOKEN_KEY));
  }

  /**
   * Persist a refresh token for the given generation.
   * Returns false if the generation was invalidated before or after the write.
   */
  async setRefreshToken(token: string, generation: number): Promise<boolean> {
    return this.enqueue(async () => {
      if (generation !== this.generation) {
        return false;
      }
      await this.store.setItemAsync(REFRESH_TOKEN_KEY, token);
      if (generation !== this.generation) {
        // Stale write landed after invalidation; remove it before releasing the queue.
        await this.store.deleteItemAsync(REFRESH_TOKEN_KEY);
        return false;
      }
      return true;
    });
  }

  /**
   * Delete the refresh token as part of a generation-scoped clear.
   * Always runs on the queue so it follows any in-flight stale writes.
   */
  async clearRefreshToken(generation?: number): Promise<void> {
    return this.enqueue(async () => {
      if (generation !== undefined && generation !== this.generation) {
        return;
      }
      await this.store.deleteItemAsync(REFRESH_TOKEN_KEY);
    });
  }

  /** Clear memory + enqueue SecureStore delete for the current generation. */
  async clearAll(): Promise<void> {
    const generation = this.bumpGeneration();
    this.accessToken = null;
    await this.clearRefreshToken(generation);
  }

  /** Reset for tests. */
  async resetForTests(): Promise<void> {
    this.accessToken = null;
    this.generation = 0;
    this.chain = Promise.resolve();
    await this.store.deleteItemAsync(REFRESH_TOKEN_KEY);
  }
}

export const tokenStorage = new TokenStorage();
