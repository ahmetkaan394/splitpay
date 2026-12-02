import { TokenStorage, type SecureStoreAdapter } from '@/auth/token-storage';

function createDeferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (error: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

function createMemoryStore(options?: {
  onSet?: (key: string, value: string) => Promise<void> | void;
}): { store: SecureStoreAdapter; map: Map<string, string> } {
  const map = new Map<string, string>();
  const store: SecureStoreAdapter = {
    async getItemAsync(key) {
      return map.has(key) ? map.get(key)! : null;
    },
    async setItemAsync(key, value) {
      if (options?.onSet) {
        await options.onSet(key, value);
      }
      map.set(key, value);
    },
    async deleteItemAsync(key) {
      map.delete(key);
    },
  };
  return { store, map };
}

describe('TokenStorage serialization', () => {
  it('keeps access tokens in memory only', async () => {
    const { store, map } = createMemoryStore();
    const storage = new TokenStorage(store);
    storage.setAccessToken('access-1');
    expect(storage.getAccessToken()).toBe('access-1');
    expect(map.size).toBe(0);
    await storage.setRefreshToken('refresh-1', storage.getGeneration());
    expect([...map.values()]).toEqual(['refresh-1']);
  });

  it('drops a deferred refresh write that finishes after logout', async () => {
    const writeGate = createDeferred<void>();
    const { store, map } = createMemoryStore({
      onSet: async () => {
        await writeGate.promise;
      },
    });
    const storage = new TokenStorage(store);
    const gen = storage.getGeneration();

    const writePromise = storage.setRefreshToken('stale-refresh', gen);
    // Logout bumps generation and enqueues delete before the write finishes.
    const logoutGen = storage.bumpGeneration();
    storage.clearAccessToken();
    const clearPromise = storage.clearRefreshToken(logoutGen);

    writeGate.resolve();
    await expect(writePromise).resolves.toBe(false);
    await clearPromise;
    expect(await storage.getRefreshToken()).toBeNull();
    expect(map.size).toBe(0);
  });

  it('prevents User A write from overwriting User B after account switch', async () => {
    const writeAGate = createDeferred<void>();
    let setCount = 0;
    const { store, map } = createMemoryStore({
      onSet: async () => {
        setCount += 1;
        if (setCount === 1) {
          await writeAGate.promise;
        }
      },
    });
    const storage = new TokenStorage(store);
    const genA = storage.getGeneration();

    const writeA = storage.setRefreshToken('user-a-refresh', genA);
    const genB = storage.bumpGeneration();
    const writeB = storage.setRefreshToken('user-b-refresh', genB);

    writeAGate.resolve();
    await expect(writeA).resolves.toBe(false);
    await expect(writeB).resolves.toBe(true);
    expect(map.get('splitpay.refresh_token')).toBe('user-b-refresh');
  });

  it('ignores stale refresh mutations after generation invalidation', async () => {
    const { store } = createMemoryStore();
    const storage = new TokenStorage(store);
    const staleGen = storage.getGeneration();
    storage.bumpGeneration();
    await expect(storage.setRefreshToken('nope', staleGen)).resolves.toBe(false);
    expect(await storage.getRefreshToken()).toBeNull();
  });
});
