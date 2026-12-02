import { Platform } from 'react-native';

/**
 * Central API base URL.
 * - EXPO_PUBLIC_API_BASE_URL overrides everything (physical devices / LAN).
 * - __DEV__ defaults: iOS Simulator localhost, Android Emulator 10.0.2.2.
 * - Non-dev builds require an explicit base URL (no silent cleartext localhost).
 * Never place secrets in EXPO_PUBLIC_* variables.
 */
export function getApiBaseUrl(): string {
  const fromEnv = process.env.EXPO_PUBLIC_API_BASE_URL?.trim();
  if (fromEnv) {
    return fromEnv.replace(/\/$/, '');
  }

  if (__DEV__) {
    if (Platform.OS === 'android') {
      return 'http://10.0.2.2:8080';
    }
    return 'http://localhost:8080';
  }

  throw new Error(
    'EXPO_PUBLIC_API_BASE_URL must be set for non-development builds. Do not default to cleartext localhost in production.',
  );
}

export const REQUEST_TIMEOUT_MS = 10_000;
