import {
  ActivityIndicator,
  Pressable,
  StyleSheet,
  Text,
  View,
  type ViewStyle,
} from 'react-native';

import { Colors, Spacing } from '@/constants/theme';
import { useTheme } from '@/hooks/use-theme';

type BaseProps = {
  style?: ViewStyle;
};

export function LoadingView({ message = 'Loading…', style }: BaseProps & { message?: string }) {
  const theme = useTheme();
  return (
    <View style={[styles.center, style]} accessibilityRole="progressbar" accessibilityLabel={message}>
      <ActivityIndicator color={theme.text} />
      <Text style={[styles.message, { color: theme.textSecondary }]}>{message}</Text>
    </View>
  );
}

export function EmptyView({
  title,
  message,
  style,
}: BaseProps & { title: string; message?: string }) {
  const theme = useTheme();
  return (
    <View style={[styles.center, style]}>
      <Text style={[styles.title, { color: theme.text }]}>{title}</Text>
      {message ? (
        <Text style={[styles.message, { color: theme.textSecondary }]}>{message}</Text>
      ) : null}
    </View>
  );
}

export function ErrorView({
  title = 'Something went wrong',
  message,
  onRetry,
  style,
}: BaseProps & {
  title?: string;
  message?: string | null;
  onRetry?: () => void;
}) {
  const theme = useTheme();
  return (
    <View style={[styles.center, style]}>
      <Text style={[styles.title, { color: theme.text }]}>{title}</Text>
      {message ? (
        <Text style={[styles.message, { color: theme.textSecondary }]}>{message}</Text>
      ) : null}
      {onRetry ? (
        <Pressable
          accessibilityRole="button"
          accessibilityLabel="Retry"
          onPress={onRetry}
          style={[styles.button, { backgroundColor: theme.text }]}>
          <Text style={[styles.buttonText, { color: theme.background }]}>Retry</Text>
        </Pressable>
      ) : null}
    </View>
  );
}

export function OfflineView({
  message = 'You appear to be offline. Check your connection and try again.',
  onRetry,
  style,
}: BaseProps & { message?: string; onRetry?: () => void }) {
  return <ErrorView title="No connection" message={message} onRetry={onRetry} style={style} />;
}

export function BootErrorView({
  message,
  onRetry,
  onClearSession,
}: {
  message: string | null;
  onRetry: () => void;
  onClearSession: () => void;
}) {
  const theme = useTheme();
  return (
    <View style={[styles.center, styles.padded]}>
      <Text style={[styles.title, { color: theme.text }]}>Cannot reach server</Text>
      <Text style={[styles.message, { color: theme.textSecondary }]}>
        {message ?? 'Your saved session is still on this device. Retry when you are back online.'}
      </Text>
      <Pressable
        accessibilityRole="button"
        accessibilityLabel="Retry connection"
        onPress={onRetry}
        style={[styles.button, { backgroundColor: theme.text }]}>
        <Text style={[styles.buttonText, { color: theme.background }]}>Retry</Text>
      </Pressable>
      <Pressable
        accessibilityRole="button"
        accessibilityLabel="Sign in with a different account"
        onPress={onClearSession}
        style={styles.linkButton}>
        <Text style={[styles.linkText, { color: theme.textSecondary }]}>
          Sign in with a different account
        </Text>
      </Pressable>
    </View>
  );
}

const styles = StyleSheet.create({
  center: {
    flex: 1,
    alignItems: 'center',
    justifyContent: 'center',
    gap: Spacing.two,
    padding: Spacing.four,
  },
  padded: {
    backgroundColor: Colors.light.background,
  },
  title: {
    fontSize: 20,
    fontWeight: '600',
    textAlign: 'center',
  },
  message: {
    fontSize: 15,
    textAlign: 'center',
    lineHeight: 22,
  },
  button: {
    marginTop: Spacing.two,
    paddingHorizontal: Spacing.four,
    paddingVertical: Spacing.two + 2,
    borderRadius: 10,
    minWidth: 140,
    alignItems: 'center',
  },
  buttonText: {
    fontSize: 16,
    fontWeight: '600',
  },
  linkButton: {
    marginTop: Spacing.three,
    padding: Spacing.two,
  },
  linkText: {
    fontSize: 14,
    textDecorationLine: 'underline',
  },
});
