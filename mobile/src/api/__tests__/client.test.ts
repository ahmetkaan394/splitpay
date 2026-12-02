import {
  __resetApiClientForTests,
  apiRequest,
  configureApiClient,
} from '@/api/client';
import { ApiError } from '@/api/errors';
import { tokenStorage, type SecureStoreAdapter } from '@/auth/token-storage';

function jsonResponse(status: number, body?: unknown): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    headers: {
      get: (name: string) => (name === 'X-Request-Id' ? 'req-1' : null),
    },
    async text() {
      if (body === undefined) return '';
      return JSON.stringify(body);
    },
    async json() {
      return body;
    },
  } as unknown as Response;
}

function createMemoryStore(): SecureStoreAdapter {
  const map = new Map<string, string>();
  return {
    async getItemAsync(key) {
      return map.has(key) ? map.get(key)! : null;
    },
    async setItemAsync(key, value) {
      map.set(key, value);
    },
    async deleteItemAsync(key) {
      map.delete(key);
    },
  };
}

describe('api client refresh behavior', () => {
  const originalFetch = globalThis.fetch;
  let fetchMock: jest.Mock;

  beforeEach(async () => {
    __resetApiClientForTests();
    tokenStorage.setStore(createMemoryStore());
    await tokenStorage.resetForTests();
    tokenStorage.setAccessToken('access-old');
    await tokenStorage.setRefreshToken('refresh-old', tokenStorage.getGeneration());

    fetchMock = jest.fn();
    globalThis.fetch = fetchMock as unknown as typeof fetch;
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
    __resetApiClientForTests();
  });

  it('coalesces concurrent 401s into a single refresh', async () => {
    let refreshCalls = 0;
    configureApiClient({
      refreshHandler: async () => {
        refreshCalls += 1;
        await new Promise((r) => setTimeout(r, 30));
        return {
          access_token: 'access-new',
          token_type: 'Bearer',
          expires_in: 900,
          refresh_token: 'refresh-new',
        };
      },
      onSessionExpired: jest.fn(),
    });

    fetchMock.mockImplementation(async (_url: string, init?: RequestInit) => {
      const auth = (init?.headers as Record<string, string>)?.Authorization;
      if (auth === 'Bearer access-old') {
        return jsonResponse(401, {
          error: { code: 'unauthorized', message: 'no', request_id: '1' },
        });
      }
      return jsonResponse(200, { ok: true });
    });

    const results = await Promise.all([
      apiRequest<{ ok: boolean }>('/api/v1/dashboard', { auth: true }),
      apiRequest<{ ok: boolean }>('/api/v1/purchases', { auth: true }),
      apiRequest<{ ok: boolean }>('/api/v1/dashboard', { auth: true }),
      apiRequest<{ ok: boolean }>('/api/v1/purchases', { auth: true }),
      apiRequest<{ ok: boolean }>('/api/v1/dashboard', { auth: true }),
    ]);

    expect(refreshCalls).toBe(1);
    expect(results.every((r) => r.ok)).toBe(true);
    expect(tokenStorage.getAccessToken()).toBe('access-new');
    expect(await tokenStorage.getRefreshToken()).toBe('refresh-new');
  });

  it('retries a delayed 401 with the current token without starting another refresh', async () => {
    let refreshCalls = 0;
    configureApiClient({
      refreshHandler: async () => {
        refreshCalls += 1;
        return {
          access_token: 'access-new',
          token_type: 'Bearer',
          expires_in: 900,
          refresh_token: 'refresh-new',
        };
      },
      onSessionExpired: jest.fn(),
    });

    let stage = 0;
    fetchMock.mockImplementation(async (_url: string, init?: RequestInit) => {
      stage += 1;
      const auth = (init?.headers as Record<string, string>)?.Authorization;
      if (stage === 1) {
        expect(auth).toBe('Bearer access-old');
        // Another request already refreshed before this delayed 401 is handled.
        tokenStorage.setAccessToken('access-new');
        return jsonResponse(401, {
          error: { code: 'unauthorized', message: 'no', request_id: '1' },
        });
      }
      expect(auth).toBe('Bearer access-new');
      return jsonResponse(200, { ok: true });
    });

    const result = await apiRequest<{ ok: boolean }>('/api/v1/purchases', { auth: true });
    expect(result.ok).toBe(true);
    expect(refreshCalls).toBe(0);
  });

  it('clears credentials and notifies on definitive refresh failure', async () => {
    const onSessionExpired = jest.fn();
    configureApiClient({
      refreshHandler: async () => {
        throw new ApiError({
          kind: 'unauthorized',
          message: 'invalid_refresh_token',
          status: 401,
          code: 'invalid_refresh_token',
        });
      },
      onSessionExpired,
    });

    fetchMock.mockResolvedValue(
      jsonResponse(401, { error: { code: 'unauthorized', message: 'no', request_id: '1' } }),
    );

    await expect(apiRequest('/api/v1/dashboard', { auth: true })).rejects.toBeInstanceOf(ApiError);
    expect(onSessionExpired).toHaveBeenCalled();
    expect(tokenStorage.getAccessToken()).toBeNull();
    expect(await tokenStorage.getRefreshToken()).toBeNull();
  });
});
