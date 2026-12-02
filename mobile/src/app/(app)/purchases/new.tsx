import { useRouter } from 'expo-router';
import { useState } from 'react';
import {
  Alert,
  KeyboardAvoidingView,
  Platform,
  Pressable,
  StyleSheet,
  Text,
  TextInput,
} from 'react-native';
import { SafeAreaView } from 'react-native-safe-area-context';

import { createPurchase } from '@/api/bnpl';
import { isApiError } from '@/api/errors';
import { useAuth } from '@/auth/auth-context';
import { Spacing } from '@/constants/theme';
import { useSubmitGuard } from '@/hooks/use-submit-guard';
import { useTheme } from '@/hooks/use-theme';
import { parseDollarsToCents } from '@/lib/money';

export default function NewPurchaseScreen() {
  const theme = useTheme();
  const router = useRouter();
  const { generation, isCurrentGeneration } = useAuth();
  const { runExclusive, submitting } = useSubmitGuard();
  const [merchantName, setMerchantName] = useState('');
  const [amount, setAmount] = useState('');
  const [error, setError] = useState<string | null>(null);

  async function onSubmit() {
    setError(null);
    const trimmedMerchant = merchantName.trim();
    if (!trimmedMerchant || trimmedMerchant.length > 100) {
      setError('Merchant name must be between 1 and 100 characters.');
      return;
    }

    const parsed = parseDollarsToCents(amount);
    if (!parsed.ok) {
      const messages: Record<string, string> = {
        empty: 'Enter an amount.',
        invalid_format: 'Enter a valid dollar amount like 100.01.',
        too_many_decimals: 'Use at most two decimal places.',
        below_minimum: 'Minimum purchase is $1.00.',
        above_maximum: 'Maximum purchase is $100,000.00.',
      };
      setError(messages[parsed.error] ?? 'Invalid amount.');
      return;
    }

    const gen = generation;
    try {
      const result = await runExclusive(trimmedMerchant, parsed.cents, async (idempotencyKey) => {
        return createPurchase(
          { merchant_name: trimmedMerchant, amount_cents: parsed.cents },
          idempotencyKey,
          gen,
        );
      });

      if (!result) {
        return;
      }
      if (!isCurrentGeneration(gen)) {
        return;
      }

      router.replace(`/(app)/purchases/${result.id}`);
    } catch (err) {
      if (!isCurrentGeneration(gen)) {
        return;
      }
      if (isApiError(err) && err.code === 'idempotency_conflict') {
        setError('This idempotency key was reused with a different purchase. Change the amount or merchant and try again.');
        return;
      }
      setError(isApiError(err) ? err.message : 'Unable to create purchase.');
    }
  }

  function onCancel() {
    if (submitting) {
      Alert.alert('Please wait', 'Your purchase request is still in progress.');
      return;
    }
    router.back();
  }

  return (
    <SafeAreaView style={[styles.safe, { backgroundColor: theme.background }]} edges={['bottom']}>
      <KeyboardAvoidingView
        behavior={Platform.OS === 'ios' ? 'padding' : undefined}
        style={styles.container}>
        <Text style={[styles.notice, { color: theme.textSecondary }]}>
          This creates a simulated BNPL purchase only. No real payment is collected and no bank
          or card details are stored.
        </Text>

        <Text style={[styles.label, { color: theme.text }]}>Merchant</Text>
        <TextInput
          accessibilityLabel="Merchant name"
          value={merchantName}
          onChangeText={setMerchantName}
          placeholder="Acme Store"
          placeholderTextColor={theme.textSecondary}
          style={[
            styles.input,
            {
              color: theme.text,
              backgroundColor: theme.backgroundElement,
              borderColor: theme.backgroundSelected,
            },
          ]}
        />

        <Text style={[styles.label, { color: theme.text }]}>Amount (USD)</Text>
        <TextInput
          accessibilityLabel="Purchase amount in dollars"
          value={amount}
          onChangeText={setAmount}
          keyboardType="decimal-pad"
          placeholder="100.01"
          placeholderTextColor={theme.textSecondary}
          style={[
            styles.input,
            {
              color: theme.text,
              backgroundColor: theme.backgroundElement,
              borderColor: theme.backgroundSelected,
            },
          ]}
        />

        {error ? <Text style={styles.error}>{error}</Text> : null}

        <Pressable
          accessibilityRole="button"
          accessibilityLabel="Create purchase"
          disabled={submitting}
          onPress={() => {
            void onSubmit();
          }}
          style={[styles.button, { backgroundColor: theme.text, opacity: submitting ? 0.6 : 1 }]}>
          <Text style={[styles.buttonText, { color: theme.background }]}>
            {submitting ? 'Creating…' : 'Create purchase'}
          </Text>
        </Pressable>

        <Pressable accessibilityRole="button" accessibilityLabel="Cancel" onPress={onCancel}>
          <Text style={[styles.cancel, { color: theme.textSecondary }]}>Cancel</Text>
        </Pressable>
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
  notice: {
    fontSize: 13,
    lineHeight: 20,
    marginBottom: Spacing.two,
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
  cancel: {
    textAlign: 'center',
    marginTop: Spacing.three,
    textDecorationLine: 'underline',
  },
});
