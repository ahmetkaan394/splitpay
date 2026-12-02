import { getApiBaseUrl, REQUEST_TIMEOUT_MS } from '@/api/config';
import { ApiError, type ApiErrorKind } from '@/api/errors';
import type { ApiErrorBody, RefreshResponse, Tokens } from '@/api/types';
import { tokenStorage } from '@/auth/token-storage';

export type RequestOptions = {
  method?: string;
  body?: unknown;
  headers?: Record<string, string>;
  /** When true, attach Bearer access token and participate in refresh retry. */
  auth?: boolean;
  /** Skip the authenticated 401 refresh/retry loop (login/register/refresh/logout). */
  skipAuthRefresh?: boolean;
  signal?: AbortSignal;
  /** Captured session generation; responses with a stale generation are discarded by callers. */
  generation?: number;
};

type RefreshHandler = (refreshToken: string, generation: number) => Promise<Tokens>;

let refreshHandler: RefreshHandler | null = null;
let onSessionExpired: (() => void) | null = null;
let refreshPromise: Promise<string | null> | null = null;

export function configureApiClient(options: {
  refreshHandler: RefreshHandler;
  onSessionExpired: () => void;
}): void {
  refreshHandler = options.refreshHandler;
  onSessionExpired = options.onSessionExpired;
}

export function getSessionGeneration(): number {
  return tokenStorage.getGeneration();
}

function mapStatusToKind(status: number, code: string | null): ApiErrorKind {
  if (status === 401) return 'unauthorized';
  if (status === 409) return 'conflict';
  if (status === 400) return 'validation';
  if (status === 429) return 'rate_limited';
  if (status >= 500) return 'server';
  if (code === 'invalid_refresh_token' || code === 'invalid_credentials') return 'unauthorized';
  return 'unknown';
}

async function parseError(response: Response): Promise<ApiError> {
  let code: string | null = null;
  let message = `Request failed (${response.status})`;
  let requestId: string | null = response.headers.get('X-Request-Id');

  try {
    const body = (await response.json()) as ApiErrorBody;
    if (body?.error) {
      code = body.error.code ?? null;
      message = body.error.message ?? message;
      requestId = body.error.request_id ?? requestId;
    }
  } catch {
    // non-JSON error body
  }

  return new ApiError({
    kind: mapStatusToKind(response.status, code),
    message,
    status: response.status,
    code,
    requestId,
  });
}

async function rawFetch(
  path: string,
  options: RequestOptions,
  accessToken: string | null,
): Promise<Response> {
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), REQUEST_TIMEOUT_MS);
  const signals = [controller.signal];
  if (options.signal) {
    signals.push(options.signal);
  }

  const headers: Record<string, string> = {
    Accept: 'application/json',
    ...options.headers,
  };
  if (options.body !== undefined) {
    headers['Content-Type'] = 'application/json';
  }
  if (options.auth && accessToken) {
    headers.Authorization = `Bearer ${accessToken}`;
  }

  try {
    return await fetch(`${getApiBaseUrl()}${path}`, {
      method: options.method ?? (options.body !== undefined ? 'POST' : 'GET'),
      headers,
      body: options.body !== undefined ? JSON.stringify(options.body) : undefined,
      signal: controller.signal,
    });
  } catch (error) {
    if (error instanceof Error && error.name === 'AbortError') {
      throw new ApiError({ kind: 'timeout', message: 'Request timed out', retryable: true });
    }
    throw new ApiError({
      kind: 'offline',
      message: 'Unable to reach the server. Check your connection.',
      retryable: true,
    });
  } finally {
    clearTimeout(timeout);
  }
}

async function performRefresh(generation: number): Promise<string | null> {
  if (!refreshHandler) {
    return null;
  }
  const refreshToken = await tokenStorage.getRefreshToken();
  if (!refreshToken) {
    return null;
  }
  if (generation !== tokenStorage.getGeneration()) {
    return null;
  }

  try {
    const tokens = await refreshHandler(refreshToken, generation);
    if (generation !== tokenStorage.getGeneration()) {
      return null;
    }
    const persisted = await tokenStorage.setRefreshToken(tokens.refresh_token, generation);
    if (!persisted) {
      return null;
    }
    tokenStorage.setAccessToken(tokens.access_token);
    return tokens.access_token;
  } catch (error) {
    if (error instanceof ApiError && error.kind === 'unauthorized') {
      if (generation === tokenStorage.getGeneration()) {
        await tokenStorage.clearAll();
        onSessionExpired?.();
      }
      return null;
    }
    throw error;
  }
}

function singleFlightRefresh(generation: number): Promise<string | null> {
  if (!refreshPromise) {
    refreshPromise = performRefresh(generation).finally(() => {
      refreshPromise = null;
    });
  }
  return refreshPromise;
}

/**
 * Low-level JSON request helper.
 * Never logs access or refresh tokens.
 */
export async function apiRequest<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const generation = options.generation ?? tokenStorage.getGeneration();
  const initialAccess = options.auth ? tokenStorage.getAccessToken() : null;

  let response = await rawFetch(path, options, initialAccess);

  if (
    response.status === 401 &&
    options.auth &&
    !options.skipAuthRefresh &&
    generation === tokenStorage.getGeneration()
  ) {
    const currentAccess = tokenStorage.getAccessToken();

    // Delayed 401 after another request already refreshed: retry once with current token.
    if (currentAccess && currentAccess !== initialAccess) {
      response = await rawFetch(path, options, currentAccess);
    } else {
      const newAccess = await singleFlightRefresh(generation);
      if (!newAccess) {
        throw await parseError(response).catch(
          () =>
            new ApiError({
              kind: 'unauthorized',
              message: 'Authentication required',
              status: 401,
            }),
        );
      }
      if (generation !== tokenStorage.getGeneration()) {
        throw new ApiError({
          kind: 'unauthorized',
          message: 'Session ended',
          status: 401,
        });
      }
      response = await rawFetch(path, options, newAccess);
    }
  }

  if (response.status === 204) {
    return undefined as T;
  }

  if (!response.ok) {
    throw await parseError(response);
  }

  const text = await response.text();
  if (!text) {
    return undefined as T;
  }

  try {
    return JSON.parse(text) as T;
  } catch {
    throw new ApiError({
      kind: 'invalid_response',
      message: 'Received an invalid response from the server',
      status: response.status,
      retryable: false,
    });
  }
}

/** Unauthenticated refresh call used by the refresh handler (no nested refresh loop). */
export async function postRefresh(refreshToken: string): Promise<RefreshResponse> {
  return apiRequest<RefreshResponse>('/api/v1/auth/refresh', {
    method: 'POST',
    body: { refresh_token: refreshToken },
    skipAuthRefresh: true,
  });
}

/** Test helpers */
export function __resetApiClientForTests(): void {
  refreshPromise = null;
  refreshHandler = null;
  onSessionExpired = null;
}

export function __setRefreshPromiseForTests(promise: Promise<string | null> | null): void {
  refreshPromise = promise;
}
