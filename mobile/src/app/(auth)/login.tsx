import { Link } from 'expo-router';
import { useState } from 'react';
import {
  KeyboardAvoidingView,
  Platform,
  Pressable,
  StyleSheet,
  Text,
  TextInput,
  View,
} from 'react-native';
import { SafeAreaView } from 'react-native-safe-area-context';

import { validateAuthForm } from '@/api/auth';
import { isApiError } from '@/api/errors';
import { useAuth } from '@/auth/auth-context';
import { Spacing } from '@/constants/theme';
import { useTheme } from '@/hooks/use-theme';

export default function LoginScreen() {
  const theme = useTheme();
  const { login } = useAuth();
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [fieldErrors, setFieldErrors] = useState<{ email?: string; password?: string }>({});
  const [formError, setFormError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  async function onSubmit() {
    const errors = validateAuthForm(email, password);
    setFieldErrors(errors);
    setFormError(null);
    if (errors.email || errors.password) {
      return;
    }

    setSubmitting(true);
    try {
      await login(email, password);
    } catch (error) {
      setFormError(isApiError(error) ? error.message : 'Unable to sign in. Please try again.');
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <SafeAreaView style={[styles.safe, { backgroundColor: theme.background }]} edges={['bottom']}>
      <KeyboardAvoidingView
        behavior={Platform.OS === 'ios' ? 'padding' : undefined}
        style={styles.container}>
        <Text style={[styles.brand, { color: theme.text }]}>SplitPay</Text>
        <Text style={[styles.subtitle, { color: theme.textSecondary }]}>
          Sign in to manage your simulated BNPL purchases.
        </Text>

        <Text style={[styles.label, { color: theme.text }]}>Email</Text>
        <TextInput
          accessibilityLabel="Email"
          autoCapitalize="none"
          autoComplete="email"
          autoCorrect={false}
          keyboardType="email-address"
          placeholder="you@example.com"
          placeholderTextColor={theme.textSecondary}
          value={email}
          onChangeText={setEmail}
          style={[
            styles.input,
            { color: theme.text, borderColor: theme.backgroundSelected, backgroundColor: theme.backgroundElement },
          ]}
        />
        {fieldErrors.email ? (
          <Text style={styles.error}>{fieldErrors.email}</Text>
        ) : null}

        <Text style={[styles.label, { color: theme.text }]}>Password</Text>
        <TextInput
          accessibilityLabel="Password"
          autoCapitalize="none"
          autoComplete="password"
          placeholder="At least 12 characters"
          placeholderTextColor={theme.textSecondary}
          secureTextEntry
          value={password}
          onChangeText={setPassword}
          style={[
            styles.input,
            { color: theme.text, borderColor: theme.backgroundSelected, backgroundColor: theme.backgroundElement },
          ]}
        />
        {fieldErrors.password ? (
          <Text style={styles.error}>{fieldErrors.password}</Text>
        ) : null}

        {formError ? <Text style={styles.error}>{formError}</Text> : null}

        <Pressable
          accessibilityRole="button"
          accessibilityLabel="Sign in"
          disabled={submitting}
          onPress={() => {
            void onSubmit();
          }}
          style={[styles.button, { backgroundColor: theme.text, opacity: submitting ? 0.6 : 1 }]}>
          <Text style={[styles.buttonText, { color: theme.background }]}>
            {submitting ? 'Signing in…' : 'Sign in'}
          </Text>
        </Pressable>

        <View style={styles.footer}>
          <Text style={{ color: theme.textSecondary }}>Need an account?</Text>
          <Link href="/(auth)/register" accessibilityRole="link">
            <Text style={[styles.link, { color: theme.text }]}>Create one</Text>
          </Link>
        </View>
      </KeyboardAvoidingView>
    </SafeAreaView>
  );
}

const styles = StyleSheet.create({
  safe: { flex: 1 },
  container: {
    flex: 1,
    padding: Spacing.four,
    gap: Spacing.two,
  },
  brand: {
    fontSize: 32,
    fontWeight: '700',
    marginBottom: Spacing.one,
  },
  subtitle: {
    fontSize: 15,
    marginBottom: Spacing.three,
    lineHeight: 22,
  },
  label: {
    fontSize: 14,
    fontWeight: '600',
    marginTop: Spacing.two,
  },
  input: {
    borderWidth: 1,
    borderRadius: 10,
    paddingHorizontal: Spacing.three,
    paddingVertical: Platform.OS === 'ios' ? 14 : 10,
    fontSize: 16,
  },
  error: {
    color: '#B42318',
    fontSize: 13,
  },
  button: {
    marginTop: Spacing.three,
    borderRadius: 10,
    paddingVertical: 14,
    alignItems: 'center',
  },
  buttonText: {
    fontSize: 16,
    fontWeight: '700',
  },
  footer: {
    marginTop: Spacing.four,
    flexDirection: 'row',
    gap: Spacing.two,
    alignItems: 'center',
  },
  link: {
    fontWeight: '600',
    textDecorationLine: 'underline',
  },
});
