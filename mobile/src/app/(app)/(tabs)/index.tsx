import { useCallback, useState } from 'react';
import {
  Pressable,
  RefreshControl,
  ScrollView,
  StyleSheet,
  Text,
  View,
} from 'react-native';
import { SafeAreaView } from 'react-native-safe-area-context';
import { useFocusEffect, useRouter } from 'expo-router';

import { getDashboard } from '@/api/bnpl';
import { isApiError } from '@/api/errors';
import type { DashboardResponse } from '@/api/types';
import { useAuth } from '@/auth/auth-context';
import { InstallmentRow } from '@/components/installment-row';
import { EmptyView, ErrorView, LoadingView, OfflineView } from '@/components/state-views';
import { Spacing } from '@/constants/theme';
import { useTheme } from '@/hooks/use-theme';
import { formatCents } from '@/lib/money';

export default function DashboardScreen() {
  const theme = useTheme();
  const router = useRouter();
  const { logout, generation, isCurrentGeneration, user } = useAuth();
  const [data, setData] = useState<DashboardResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<{ offline?: boolean; message: string } | null>(null);

  const load = useCallback(
    async (isRefresh = false) => {
      const gen = generation;
      if (isRefresh) {
        setRefreshing(true);
      } else {
        setLoading(true);
      }
      setError(null);
      try {
        const response = await getDashboard(gen);
        if (!isCurrentGeneration(gen)) {
          return;
        }
        setData(response);
      } catch (err) {
        if (!isCurrentGeneration(gen)) {
          return;
        }
        const offline = isApiError(err) && (err.kind === 'offline' || err.kind === 'timeout');
        setError({
          offline,
          message: isApiError(err) ? err.message : 'Unable to load dashboard',
        });
      } finally {
        if (isCurrentGeneration(gen)) {
          setLoading(false);
          setRefreshing(false);
        }
      }
    },
    [generation, isCurrentGeneration],
  );

  useFocusEffect(
    useCallback(() => {
      void load(false);
    }, [load]),
  );

  async function onLogout() {
    await logout();
  }

  if (loading && !data) {
    return <LoadingView message="Loading dashboard…" />;
  }

  if (error && !data) {
    if (error.offline) {
      return <OfflineView message={error.message} onRetry={() => void load(false)} />;
    }
    return <ErrorView message={error.message} onRetry={() => void load(false)} />;
  }

  const upcoming = data?.upcoming_installments ?? [];

  return (
    <SafeAreaView style={[styles.safe, { backgroundColor: theme.background }]} edges={['top']}>
      <ScrollView
        contentContainerStyle={styles.content}
        refreshControl={
          <RefreshControl refreshing={refreshing} onRefresh={() => void load(true)} />
        }>
        <View style={styles.header}>
          <View style={{ flex: 1 }}>
            <Text style={[styles.brand, { color: theme.text }]}>SplitPay</Text>
            <Text style={[styles.email, { color: theme.textSecondary }]}>{user?.email}</Text>
          </View>
          <Pressable
            accessibilityRole="button"
            accessibilityLabel="Sign out"
            onPress={() => {
              void onLogout();
            }}>
            <Text style={[styles.logout, { color: theme.textSecondary }]}>Sign out</Text>
          </Pressable>
        </View>

        <View style={[styles.balanceCard, { backgroundColor: theme.backgroundElement }]}>
          <Text style={[styles.balanceLabel, { color: theme.textSecondary }]}>
            Outstanding balance
          </Text>
          <Text style={[styles.balanceValue, { color: theme.text }]}>
            {formatCents(data?.outstanding_balance_cents ?? 0, data?.currency)}
          </Text>
          <Text style={[styles.simNote, { color: theme.textSecondary }]}>
            Balances reflect simulated installment status only — no real money moves.
          </Text>
        </View>

        <View style={styles.sectionHeader}>
          <Text style={[styles.sectionTitle, { color: theme.text }]}>Upcoming installments</Text>
          <Pressable
            accessibilityRole="button"
            accessibilityLabel="Create purchase"
            onPress={() => router.push('/(app)/purchases/new')}>
            <Text style={[styles.link, { color: theme.text }]}>New purchase</Text>
          </Pressable>
        </View>

        {upcoming.length === 0 ? (
          <EmptyView
            title="You're all caught up"
            message="Create a purchase to see upcoming installments here."
            style={{ minHeight: 160 }}
          />
        ) : (
          <View style={styles.list}>
            {upcoming.map((item) => (
              <Pressable
                key={item.id}
                onPress={() => router.push(`/(app)/purchases/${item.purchase_id}`)}>
                <InstallmentRow installment={item} merchantName={item.merchant_name} />
              </Pressable>
            ))}
          </View>
        )}

        {error ? (
          <Text style={styles.inlineError}>{error.message}</Text>
        ) : null}
      </ScrollView>
    </SafeAreaView>
  );
}

const styles = StyleSheet.create({
  safe: { flex: 1 },
  content: {
    padding: Spacing.four,
    gap: Spacing.three,
  },
  header: {
    flexDirection: 'row',
    alignItems: 'flex-start',
    gap: Spacing.two,
  },
  brand: {
    fontSize: 28,
    fontWeight: '700',
  },
  email: {
    fontSize: 13,
    marginTop: 2,
  },
  logout: {
    fontSize: 14,
    fontWeight: '600',
    textDecorationLine: 'underline',
  },
  balanceCard: {
    borderRadius: 16,
    padding: Spacing.four,
    gap: Spacing.one,
  },
  balanceLabel: {
    fontSize: 14,
  },
  balanceValue: {
    fontSize: 36,
    fontWeight: '700',
  },
  simNote: {
    fontSize: 12,
    lineHeight: 18,
    marginTop: Spacing.one,
  },
  sectionHeader: {
    flexDirection: 'row',
    justifyContent: 'space-between',
    alignItems: 'center',
  },
  sectionTitle: {
    fontSize: 18,
    fontWeight: '600',
  },
  link: {
    fontWeight: '600',
    textDecorationLine: 'underline',
  },
  list: {
    gap: Spacing.two,
  },
  inlineError: {
    color: '#B42318',
    fontSize: 13,
  },
});
