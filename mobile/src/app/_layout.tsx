import { DarkTheme, DefaultTheme, Stack, ThemeProvider } from 'expo-router';
import * as SplashScreen from 'expo-splash-screen';
import { useEffect } from 'react';
import { useColorScheme } from 'react-native';

import { BootErrorView } from '@/components/state-views';
import { AuthProvider, useAuth } from '@/auth/auth-context';

SplashScreen.preventAutoHideAsync().catch(() => undefined);

function SplashController() {
  const { status } = useAuth();

  useEffect(() => {
    if (status !== 'loading') {
      SplashScreen.hideAsync().catch(() => undefined);
    }
  }, [status]);

  return null;
}

function RootNavigator() {
  const { status, bootErrorMessage, retryBoot, clearLocalSession } = useAuth();
  const isAuthenticated = status === 'authenticated';

  if (status === 'loading') {
    return null;
  }

  if (status === 'boot_error') {
    return (
      <BootErrorView
        message={bootErrorMessage}
        onRetry={() => {
          void retryBoot();
        }}
        onClearSession={() => {
          void clearLocalSession();
        }}
      />
    );
  }

  return (
    <Stack screenOptions={{ headerShown: false }}>
      <Stack.Protected guard={isAuthenticated}>
        <Stack.Screen name="(app)" />
      </Stack.Protected>
      <Stack.Protected guard={!isAuthenticated}>
        <Stack.Screen name="(auth)" />
      </Stack.Protected>
    </Stack>
  );
}

export default function RootLayout() {
  const colorScheme = useColorScheme();

  return (
    <AuthProvider>
      <ThemeProvider value={colorScheme === 'dark' ? DarkTheme : DefaultTheme}>
        <SplashController />
        <RootNavigator />
      </ThemeProvider>
    </AuthProvider>
  );
}
