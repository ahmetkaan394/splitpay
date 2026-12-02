import { createSubmitGuardState } from '@/hooks/use-submit-guard';

describe('createSubmitGuardState', () => {
  let keySeq = 0;
  const nextKey = () => `key-${++keySeq}`;

  beforeEach(() => {
    keySeq = 0;
  });

  it('prevents duplicate in-flight submissions', async () => {
    const guard = createSubmitGuardState();
    let resolveFirst!: (value: string) => void;
    const first = new Promise<string>((resolve) => {
      resolveFirst = resolve;
    });
    let calls = 0;

    const p1 = guard.runExclusive(
      'Acme',
      10001,
      async (key) => {
        calls += 1;
        await first;
        return key;
      },
      nextKey,
    );
    const p2 = guard.runExclusive(
      'Acme',
      10001,
      async (key) => {
        calls += 1;
        return key;
      },
      nextKey,
    );

    expect(guard.isInFlight()).toBe(true);
    await expect(p2).resolves.toBeUndefined();
    resolveFirst('done');
    const key = await p1;
    expect(calls).toBe(1);
    expect(key).toBe('key-1');
  });

  it('reuses the same idempotency key across retries of an unchanged payload', async () => {
    const guard = createSubmitGuardState();
    const keys: string[] = [];
    let attempts = 0;

    await expect(
      guard.runExclusive(
        'Acme',
        10001,
        async (key) => {
          keys.push(key);
          attempts += 1;
          throw new Error('network');
        },
        nextKey,
      ),
    ).rejects.toThrow('network');

    const second = await guard.runExclusive(
      'Acme',
      10001,
      async (key) => {
        keys.push(key);
        return 'ok';
      },
      nextKey,
    );

    expect(second).toBe('ok');
    expect(attempts).toBe(1);
    expect(keys).toHaveLength(2);
    expect(keys[0]).toBe(keys[1]);
    expect(keys[0]).toBe('key-1');
  });

  it('mints a new key when the payload changes', async () => {
    const guard = createSubmitGuardState();
    const keys: string[] = [];

    await expect(
      guard.runExclusive(
        'Acme',
        10001,
        async (key) => {
          keys.push(key);
          throw new Error('fail');
        },
        nextKey,
      ),
    ).rejects.toThrow('fail');

    await guard.runExclusive(
      'Acme',
      10002,
      async (key) => {
        keys.push(key);
        return 'ok';
      },
      nextKey,
    );

    expect(keys[0]).toBe('key-1');
    expect(keys[1]).toBe('key-2');
  });
});
