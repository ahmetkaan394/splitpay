import { apiRequest, postRefresh } from '@/api/client';
import type { AuthResponse, RefreshResponse, User } from '@/api/types';

export async function register(email: string, password: string): Promise<AuthResponse> {
  return apiRequest<AuthResponse>('/api/v1/auth/register', {
    method: 'POST',
    body: { email, password },
    skipAuthRefresh: true,
  });
}

export async function login(email: string, password: string): Promise<AuthResponse> {
  return apiRequest<AuthResponse>('/api/v1/auth/login', {
    method: 'POST',
    body: { email, password },
    skipAuthRefresh: true,
  });
}

export async function refresh(refreshToken: string): Promise<RefreshResponse> {
  return postRefresh(refreshToken);
}

export async function logout(refreshToken: string): Promise<void> {
  await apiRequest<void>('/api/v1/auth/logout', {
    method: 'POST',
    body: { refresh_token: refreshToken },
    skipAuthRefresh: true,
  });
}

export async function getMe(generation?: number): Promise<User> {
  return apiRequest<User>('/api/v1/auth/me', {
    method: 'GET',
    auth: true,
    generation,
  });
}

export function validateUser(data: unknown): User | null {
  if (!data || typeof data !== 'object') {
    return null;
  }
  const record = data as Record<string, unknown>;
  if (
    typeof record.id !== 'string' ||
    !record.id ||
    typeof record.email !== 'string' ||
    !record.email ||
    typeof record.created_at !== 'string' ||
    !record.created_at
  ) {
    return null;
  }
  return {
    id: record.id,
    email: record.email,
    created_at: record.created_at,
  };
}

export type AuthFormErrors = {
  email?: string;
  password?: string;
};

export function validateAuthForm(email: string, password: string): AuthFormErrors {
  const errors: AuthFormErrors = {};
  const trimmed = email.trim();
  if (!trimmed) {
    errors.email = 'Email is required';
  } else if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(trimmed)) {
    errors.email = 'Enter a valid email address';
  } else if (trimmed.length < 3 || trimmed.length > 254) {
    errors.email = 'Email must be between 3 and 254 characters';
  }

  const passwordLength = [...password].length;
  if (!password) {
    errors.password = 'Password is required';
  } else if (passwordLength < 12) {
    errors.password = 'Password must be at least 12 characters';
  } else if (passwordLength > 128) {
    errors.password = 'Password must be at most 128 characters';
  }

  return errors;
}
