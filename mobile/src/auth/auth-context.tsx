import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type PropsWithChildren,
} from 'react';

import * as authApi from '@/api/auth';
import { configureApiClient } from '@/api/client';
import { ApiError } from '@/api/errors';
import type { User } from '@/api/types';
import { restoreSession as runRestoreSession } from '@/auth/session-restore';
import { tokenStorage } from '@/auth/token-storage';

export type AuthStatus = 'loading' | 'authenticated' | 'unauthenticated' | 'boot_error';

type AuthContextValue = {
  status: AuthStatus;
  user: User | null;
  generation: number;
  bootErrorMessage: string | null;
  login: (email: string, password: string) => Promise<void>;
  register: (email: string, password: string) => Promise<void>;
  logout: () => Promise<{ remoteRevoked: boolean }>;
  retryBoot: () => Promise<void>;
  clearLocalSession: () => Promise<void>;
  isCurrentGeneration: (generation: number) => boolean;
};

const AuthContext = createContext<AuthContextValue | null>(null);

export function AuthProvider({ children }: PropsWithChildren) {
  const [status, setStatus] = useState<AuthStatus>('loading');
  const [user, setUser] = useState<User | null>(null);
  const [generation, setGeneration] = useState(() => tokenStorage.getGeneration());
  const [bootErrorMessage, setBootErrorMessage] = useState<string | null>(null);

  const syncGeneration = useCallback(() => {
    setGeneration(tokenStorage.getGeneration());
  }, []);

  const forceUnauthenticated = useCallback(async () => {
    await tokenStorage.clearAll();
    setUser(null);
    setBootErrorMessage(null);
    setStatus('unauthenticated');
    syncGeneration();
  }, [syncGeneration]);

  const restoreSession = useCallback(async () => {
    setStatus('loading');
    setBootErrorMessage(null);
    const generationAtStart = tokenStorage.getGeneration();

    const outcome = await runRestoreSession({
      getRefreshToken: () => tokenStorage.getRefreshToken(),
      refresh: (refreshToken) => authApi.refresh(refreshToken),
      persistTokens: async (tokens) => {
        tokenStorage.setAccessToken(tokens.access_token);
        return tokenStorage.setRefreshToken(tokens.refresh_token, generationAtStart);
      },
      getMe: () => authApi.getMe(generationAtStart),
      isGenerationCurrent: () => generationAtStart === tokenStorage.getGeneration(),
    });

    if (generationAtStart !== tokenStorage.getGeneration()) {
      return;
    }

    if (outcome.status === 'unauthenticated') {
      await forceUnauthenticated();
      return;
    }

    if (outcome.status === 'boot_error') {
      // Credentials retained (rotated refresh already persisted when refresh succeeded).
      setBootErrorMessage(outcome.message);
      setStatus('boot_error');
      syncGeneration();
      return;
    }

    setUser(outcome.user);
    setBootErrorMessage(null);
    setStatus('authenticated');
    syncGeneration();
  }, [forceUnauthenticated, syncGeneration]);

  useEffect(() => {
    configureApiClient({
      refreshHandler: async (refreshToken, gen) => {
        const response = await authApi.refresh(refreshToken);
        if (gen !== tokenStorage.getGeneration()) {
          throw new ApiError({ kind: 'unauthorized', message: 'Session ended', status: 401 });
        }
        return response.tokens;
      },
      onSessionExpired: () => {
        setUser(null);
        setBootErrorMessage(null);
        setStatus('unauthenticated');
        syncGeneration();
      },
    });

    // Defer boot restore so setState is not synchronous inside the effect body.
    const timer = setTimeout(() => {
      void restoreSession();
    }, 0);
    return () => clearTimeout(timer);
  }, [restoreSession, syncGeneration]);

  const establishSession = useCallback(
    async (nextUser: User, accessToken: string, refreshToken: string) => {
      const gen = tokenStorage.bumpGeneration();
      tokenStorage.setAccessToken(accessToken);
      const persisted = await tokenStorage.setRefreshToken(refreshToken, gen);
      if (!persisted) {
        throw new ApiError({
          kind: 'unknown',
          message: 'Unable to store session securely',
          retryable: false,
        });
      }
      setUser(nextUser);
      setBootErrorMessage(null);
      setStatus('authenticated');
      syncGeneration();
    },
    [syncGeneration],
  );

  const login = useCallback(
    async (email: string, password: string) => {
      const response = await authApi.login(email.trim().toLowerCase(), password);
      const validated = authApi.validateUser(response.user);
      if (!validated) {
        throw new ApiError({
          kind: 'invalid_response',
          message: 'Received an invalid login response',
          retryable: false,
        });
      }
      await establishSession(validated, response.tokens.access_token, response.tokens.refresh_token);
    },
    [establishSession],
  );

  const register = useCallback(
    async (email: string, password: string) => {
      const response = await authApi.register(email.trim().toLowerCase(), password);
      const validated = authApi.validateUser(response.user);
      if (!validated) {
        throw new ApiError({
          kind: 'invalid_response',
          message: 'Received an invalid registration response',
          retryable: false,
        });
      }
      await establishSession(validated, response.tokens.access_token, response.tokens.refresh_token);
    },
    [establishSession],
  );

  const logout = useCallback(async () => {
    const refreshToken = await tokenStorage.getRefreshToken();
    const gen = tokenStorage.bumpGeneration();
    tokenStorage.clearAccessToken();
    setUser(null);
    setBootErrorMessage(null);
    setStatus('unauthenticated');
    syncGeneration();

    await tokenStorage.clearRefreshToken(gen);

    let remoteRevoked = false;
    if (refreshToken) {
      try {
        await authApi.logout(refreshToken);
        remoteRevoked = true;
      } catch {
        remoteRevoked = false;
      }
    }
    return { remoteRevoked };
  }, [syncGeneration]);

  const clearLocalSession = useCallback(async () => {
    await forceUnauthenticated();
  }, [forceUnauthenticated]);

  const isCurrentGeneration = useCallback(
    (gen: number) => gen === tokenStorage.getGeneration(),
    [],
  );

  const value = useMemo<AuthContextValue>(
    () => ({
      status,
      user,
      generation,
      bootErrorMessage,
      login,
      register,
      logout,
      retryBoot: restoreSession,
      clearLocalSession,
      isCurrentGeneration,
    }),
    [
      status,
      user,
      generation,
      bootErrorMessage,
      login,
      register,
      logout,
      restoreSession,
      clearLocalSession,
      isCurrentGeneration,
    ],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthContextValue {
  const value = useContext(AuthContext);
  if (!value) {
    throw new Error('useAuth must be used within AuthProvider');
  }
  return value;
}
