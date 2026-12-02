import { Stack } from 'expo-router';

export default function AppLayout() {
  return (
    <Stack>
      <Stack.Screen name="(tabs)" options={{ headerShown: false }} />
      <Stack.Screen
        name="purchases/[id]"
        options={{ title: 'Purchase', headerBackTitle: 'Back' }}
      />
      <Stack.Screen
        name="purchases/new"
        options={{
          title: 'New purchase',
          presentation: 'modal',
          headerBackTitle: 'Close',
        }}
      />
    </Stack>
  );
}
