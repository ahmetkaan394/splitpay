import { useFocusEffect, useLocalSearchParams, useRouter } from 'expo-router';
import { useCallback, useState } from 'react';
import {
  Alert,
  Pressable,
  RefreshControl,
  ScrollView,
  StyleSheet,
  Text,
  View,
} from 'react-native';

import { getPurchase, payInstallment } from '@/api/bnpl';
import { isApiError } from '@/api/errors';
import type { PurchaseDetail } from '@/api/types';
import { useAuth } from '@/auth/auth-context';
import { InstallmentRow } from '@/components/installment-row';
import { ErrorView, LoadingView, OfflineView } from '@/components/state-views';
import { Spacing } from '@/constants/theme';
import { useTheme } from '@/hooks/use-theme';
import { formatCents } from '@/lib/money';

export default function PurchaseDetailScreen() {
  const theme = useTheme();
  const router = useRouter();
  const { id } = useLocalSearchParams<{ id: string }>();
  const { generation, isCurrentGeneration } = useAuth();
  const [purchase, setPurchase] = useState<PurchaseDetail | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [payingId, setPayingId] = useState<string | null>(null);
  const [error, setError] = useState<{ offline?: boolean; message: string } | null>(null);

  const load = useCallback(
    async (isRefresh = false) => {
      if (!id) {
        return;
      }
      const gen = generation;
      if (isRefresh) {
        setRefreshing(true);
      } else {
        setLoading(true);
      }
      setError(null);
      try {
        const response = await getPurchase(id, gen);
        if (!isCurrentGeneration(gen)) {
          return;
        }
        setPurchase(response);
      } catch (err) {
        if (!isCurrentGeneration(gen)) {
          return;
        }
        const offline = isApiError(err) && (err.kind === 'offline' || err.kind === 'timeout');
        setError({
          offline,
          message: isApiError(err) ? err.message : 'Unable to load purchase',
        });
      } finally {
        if (isCurrentGeneration(gen)) {
          setLoading(false);
          setRefreshing(false);
        }
      }
    },
    [generation, id, isCurrentGeneration],
  );

  useFocusEffect(
    useCallback(() => {
      void load(false);
    }, [load]),
  );

  function confirmPay(installmentId: string, sequence: number, amountCents: number) {
    Alert.alert(
      'Simulate payment?',
      `Mark installment ${sequence} (${formatCents(amountCents)}) as paid?\n\nThis is a simulated status change only. No real money is charged or transferred.`,
      [
        { text: 'Cancel', style: 'cancel' },
        {
          text: 'Mark paid',
          onPress: () => {
            void doPay(installmentId);
          },
        },
      ],
    );
  }

  async function doPay(installmentId: string) {
    const gen = generation;
    setPayingId(installmentId);
    try {
      const updated = await payInstallment(installmentId, gen);
      if (!isCurrentGeneration(gen)) {
        return;
      }
      setPurchase((current) => {
        if (!current) {
          return current;
        }
        return {
          ...current,
          installments: current.installments.map((item) =>
            item.id === updated.id ? updated : item,
          ),
        };
      });
    } catch (err) {
      if (!isCurrentGeneration(gen)) {
        return;
      }
      const message =
        isApiError(err) && err.code === 'already_paid'
          ? 'This installment was already marked paid.'
          : isApiError(err)
            ? err.message
            : 'Unable to update installment';
      Alert.alert('Payment not completed', message);
      if (isApiError(err) && err.code === 'already_paid') {
        void load(true);
      }
    } finally {
      if (isCurrentGeneration(gen)) {
        setPayingId(null);
      }
    }
  }

  if (loading && !purchase) {
    return <LoadingView message="Loading purchase…" />;
  }

  if (error && !purchase) {
    if (error.offline) {
      return <OfflineView message={error.message} onRetry={() => void load(false)} />;
    }
    return (
      <ErrorView
        message={error.message}
        onRetry={() => void load(false)}
      />
    );
  }

  if (!purchase) {
    return <ErrorView message="Purchase not found" onRetry={() => router.back()} />;
  }

  return (
    <ScrollView
      style={{ flex: 1, backgroundColor: theme.background }}
      contentContainerStyle={styles.content}
      refreshControl={
        <RefreshControl refreshing={refreshing} onRefresh={() => void load(true)} />
      }>
      <Text style={[styles.merchant, { color: theme.text }]}>{purchase.merchant_name}</Text>
      <Text style={[styles.amount, { color: theme.text }]}>
        {formatCents(purchase.amount_cents, purchase.currency)}
      </Text>
      <Text style={[styles.notice, { color: theme.textSecondary }]}>
        Installment amounts and due dates come from the server. Paying an installment only
        simulates a status change — no real settlement occurs.
      </Text>

      <View style={styles.list}>
        {purchase.installments.map((installment) => (
          <InstallmentRow
            key={installment.id}
            installment={installment}
            paying={payingId === installment.id}
            onPay={
              installment.status === 'pending'
                ? () => confirmPay(installment.id, installment.sequence, installment.amount_cents)
                : undefined
            }
          />
        ))}
      </View>

      <Pressable
        accessibilityRole="button"
        accessibilityLabel="Back to purchases"
        onPress={() => router.back()}
        style={styles.backLink}>
        <Text style={{ color: theme.textSecondary }}>Back</Text>
      </Pressable>
    </ScrollView>
  );
}

const styles = StyleSheet.create({
  content: {
    padding: Spacing.four,
    gap: Spacing.three,
  },
  merchant: {
    fontSize: 28,
    fontWeight: '700',
  },
  amount: {
    fontSize: 24,
    fontWeight: '600',
  },
  notice: {
    fontSize: 13,
    lineHeight: 20,
  },
  list: {
    gap: Spacing.two,
  },
  backLink: {
    paddingVertical: Spacing.two,
  },
});
