import { validateUser } from '@/api/auth';
import { ApiError, isApiError, isDefinitiveUnauthorized, isRetryableNetworkError } from '@/api/errors';
import type { Tokens, User } from '@/api/types';

export type RestoreOutcome =
  | { status: 'authenticated'; user: User; tokens: Tokens }
  | { status: 'unauthenticated'; reason: 'missing_refresh' | 'definitive_401' }
  | {
      status: 'boot_error';
      message: string;
      retainCredentials: true;
      /** Present when refresh succeeded but a later step failed retryably. */
      tokens?: Tokens;
    };

export type SessionRestoreDeps = {
  getRefreshToken: () => Promise<string | null>;
  refresh: (refreshToken: string) => Promise<{ tokens: Tokens }>;
  /** Called after refresh succeeds; should persist rotated tokens before /me. */
  persistTokens?: (tokens: Tokens) => Promise<boolean>;
  getMe: () => Promise<unknown>;
  isGenerationCurrent: () => boolean;
};

/**
 * Pure boot restore state machine (refresh → persist → /auth/me).
 * Callers update UI based on the outcome. Valid refresh credentials are never
 * cleared because a subsequent profile request temporarily fails.
 */
export async function restoreSession(deps: SessionRestoreDeps): Promise<RestoreOutcome> {
  const refreshToken = await deps.getRefreshToken();
  if (!refreshToken) {
    return { status: 'unauthenticated', reason: 'missing_refresh' };
  }

  let tokens: Tokens;
  try {
    const refreshResponse = await deps.refresh(refreshToken);
    if (!deps.isGenerationCurrent()) {
      return { status: 'boot_error', message: 'Session changed', retainCredentials: true };
    }
    tokens = refreshResponse.tokens;
    if (deps.persistTokens) {
      const ok = await deps.persistTokens(tokens);
      if (!ok || !deps.isGenerationCurrent()) {
        return { status: 'boot_error', message: 'Session changed', retainCredentials: true };
      }
    }
  } catch (error) {
    if (!deps.isGenerationCurrent()) {
      return { status: 'boot_error', message: 'Session changed', retainCredentials: true };
    }
    if (isDefinitiveUnauthorized(error)) {
      return { status: 'unauthenticated', reason: 'definitive_401' };
    }
    if (isRetryableNetworkError(error) || (isApiError(error) && error.kind === 'server')) {
      return {
        status: 'boot_error',
        message: isApiError(error) ? error.message : 'Unable to reach the server. Check your connection.',
        retainCredentials: true,
      };
    }
    return {
      status: 'boot_error',
      message: 'Unable to restore your session. Please try again.',
      retainCredentials: true,
    };
  }

  try {
    const meRaw = await deps.getMe();
    if (!deps.isGenerationCurrent()) {
      return { status: 'boot_error', message: 'Session changed', retainCredentials: true, tokens };
    }
    const user = validateUser(meRaw);
    if (!user) {
      return {
        status: 'boot_error',
        message: 'Received an invalid profile response. Please try again.',
        retainCredentials: true,
        tokens,
      };
    }
    return { status: 'authenticated', user, tokens };
  } catch (error) {
    if (!deps.isGenerationCurrent()) {
      return { status: 'boot_error', message: 'Session changed', retainCredentials: true, tokens };
    }
    if (isDefinitiveUnauthorized(error)) {
      return { status: 'unauthenticated', reason: 'definitive_401' };
    }
    if (isRetryableNetworkError(error) || (isApiError(error) && error.kind === 'server')) {
      return {
        status: 'boot_error',
        message: isApiError(error) ? error.message : 'Unable to reach the server. Check your connection.',
        retainCredentials: true,
        tokens,
      };
    }
    return {
      status: 'boot_error',
      message: error instanceof ApiError ? error.message : 'Unable to restore your session. Please try again.',
      retainCredentials: true,
      tokens,
    };
  }
}
