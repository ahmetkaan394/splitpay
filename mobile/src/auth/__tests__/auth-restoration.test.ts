import { ApiError } from '@/api/errors';
import { validateAuthForm, validateUser } from '@/api/auth';
import { restoreSession } from '@/auth/session-restore';
import type { Tokens, User } from '@/api/types';

const tokens: Tokens = {
  access_token: 'access',
  token_type: 'Bearer',
  expires_in: 900,
  refresh_token: 'refresh-2',
};

const user: User = {
  id: 'user-1',
  email: 'a@example.com',
  created_at: '2026-01-01T00:00:00Z',
};

describe('validateAuthForm', () => {
  it('rejects empty/invalid email and short/long passwords', () => {
    expect(validateAuthForm('', 'password12345').email).toBeTruthy();
    expect(validateAuthForm('bad', 'password12345').email).toBeTruthy();
    expect(validateAuthForm('a@b.com', 'short').password).toBeTruthy();
    expect(validateAuthForm('a@b.com', 'x'.repeat(129)).password).toBeTruthy();
    expect(validateAuthForm('a@b.com', 'password12345')).toEqual({});
  });
});

describe('validateUser', () => {
  it('accepts valid user payloads and rejects malformed ones', () => {
    expect(validateUser(user)).toEqual(user);
    expect(validateUser({ id: '', email: 'a@b.com', created_at: 'x' })).toBeNull();
    expect(validateUser({ id: '1', email: 1, created_at: 'x' })).toBeNull();
  });
});

describe('restoreSession state transitions', () => {
  it('returns unauthenticated when no refresh token is stored', async () => {
    const outcome = await restoreSession({
      getRefreshToken: async () => null,
      refresh: async () => ({ tokens }),
      getMe: async () => user,
      isGenerationCurrent: () => true,
    });
    expect(outcome).toEqual({ status: 'unauthenticated', reason: 'missing_refresh' });
  });

  it('returns authenticated when refresh and /me succeed', async () => {
    const outcome = await restoreSession({
      getRefreshToken: async () => 'refresh-1',
      refresh: async () => ({ tokens }),
      getMe: async () => user,
      isGenerationCurrent: () => true,
    });
    expect(outcome).toEqual({ status: 'authenticated', user, tokens });
  });

  it('clears to unauthenticated on definitive refresh 401', async () => {
    const outcome = await restoreSession({
      getRefreshToken: async () => 'refresh-1',
      refresh: async () => {
        throw new ApiError({ kind: 'unauthorized', message: 'invalid', status: 401, code: 'invalid_refresh_token' });
      },
      getMe: async () => user,
      isGenerationCurrent: () => true,
    });
    expect(outcome).toEqual({ status: 'unauthenticated', reason: 'definitive_401' });
  });

  it('keeps credentials on offline refresh failure (boot_error)', async () => {
    const outcome = await restoreSession({
      getRefreshToken: async () => 'refresh-1',
      refresh: async () => {
        throw new ApiError({ kind: 'offline', message: 'offline', retryable: true });
      },
      getMe: async () => user,
      isGenerationCurrent: () => true,
    });
    expect(outcome.status).toBe('boot_error');
    if (outcome.status === 'boot_error') {
      expect(outcome.retainCredentials).toBe(true);
    }
  });

  it('keeps credentials when /me fails with network/5xx after refresh', async () => {
    const outcome = await restoreSession({
      getRefreshToken: async () => 'refresh-1',
      refresh: async () => ({ tokens }),
      getMe: async () => {
        throw new ApiError({ kind: 'timeout', message: 'timeout', retryable: true });
      },
      isGenerationCurrent: () => true,
    });
    expect(outcome.status).toBe('boot_error');
    if (outcome.status === 'boot_error') {
      expect(outcome.retainCredentials).toBe(true);
    }
  });

  it('returns unauthenticated when /me returns definitive 401', async () => {
    const outcome = await restoreSession({
      getRefreshToken: async () => 'refresh-1',
      refresh: async () => ({ tokens }),
      getMe: async () => {
        throw new ApiError({ kind: 'unauthorized', message: 'auth', status: 401 });
      },
      isGenerationCurrent: () => true,
    });
    expect(outcome).toEqual({ status: 'unauthenticated', reason: 'definitive_401' });
  });

  it('does not authenticate on malformed /me 200 payloads', async () => {
    const outcome = await restoreSession({
      getRefreshToken: async () => 'refresh-1',
      refresh: async () => ({ tokens }),
      getMe: async () => ({ id: 123, email: null }),
      isGenerationCurrent: () => true,
    });
    expect(outcome.status).toBe('boot_error');
  });

  it('Retry after connectivity returns transitions to authenticated', async () => {
    let online = false;
    const deps = {
      getRefreshToken: async () => 'refresh-1',
      refresh: async () => {
        if (!online) {
          throw new ApiError({ kind: 'offline', message: 'offline', retryable: true });
        }
        return { tokens };
      },
      getMe: async () => {
        if (!online) {
          throw new ApiError({ kind: 'offline', message: 'offline', retryable: true });
        }
        return user;
      },
      isGenerationCurrent: () => true,
    };

    const first = await restoreSession(deps);
    expect(first.status).toBe('boot_error');

    online = true;
    const second = await restoreSession(deps);
    expect(second).toEqual({ status: 'authenticated', user, tokens });
  });
});
