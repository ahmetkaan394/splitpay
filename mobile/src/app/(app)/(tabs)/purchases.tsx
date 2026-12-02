import { useCallback, useState } from 'react';
import {
  FlatList,
  Pressable,
  RefreshControl,
  StyleSheet,
  Text,
  View,
} from 'react-native';
import { SafeAreaView } from 'react-native-safe-area-context';
import { useFocusEffect, useRouter } from 'expo-router';

import { listPurchases } from '@/api/bnpl';
import { isApiError } from '@/api/errors';
import type { PurchaseListItem } from '@/api/types';
import { useAuth } from '@/auth/auth-context';
import { PurchaseCard } from '@/components/purchase-card';
import { EmptyView, ErrorView, LoadingView, OfflineView } from '@/components/state-views';
import { Spacing } from '@/constants/theme';
import { useTheme } from '@/hooks/use-theme';

export default function PurchasesScreen() {
  const theme = useTheme();
  const router = useRouter();
  const { generation, isCurrentGeneration } = useAuth();
  const [purchases, setPurchases] = useState<PurchaseListItem[]>([]);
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
        const response = await listPurchases(gen);
        if (!isCurrentGeneration(gen)) {
          return;
        }
        setPurchases(response.purchases);
      } catch (err) {
        if (!isCurrentGeneration(gen)) {
          return;
        }
        const offline = isApiError(err) && (err.kind === 'offline' || err.kind === 'timeout');
        setError({
          offline,
          message: isApiError(err) ? err.message : 'Unable to load purchases',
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

  if (loading && purchases.length === 0 && !error) {
    return <LoadingView message="Loading purchases…" />;
  }

  if (error && purchases.length === 0) {
    if (error.offline) {
      return <OfflineView message={error.message} onRetry={() => void load(false)} />;
    }
    return <ErrorView message={error.message} onRetry={() => void load(false)} />;
  }

  return (
    <SafeAreaView style={[styles.safe, { backgroundColor: theme.background }]} edges={['top']}>
      <View style={styles.header}>
        <Text style={[styles.title, { color: theme.text }]}>Purchases</Text>
        <Pressable
          accessibilityRole="button"
          accessibilityLabel="Create purchase"
          onPress={() => router.push('/(app)/purchases/new')}
          style={[styles.newButton, { backgroundColor: theme.text }]}>
          <Text style={[styles.newButtonText, { color: theme.background }]}>New</Text>
        </Pressable>
      </View>

      <FlatList
        data={purchases}
        keyExtractor={(item) => item.id}
        contentContainerStyle={styles.list}
        refreshControl={
          <RefreshControl refreshing={refreshing} onRefresh={() => void load(true)} />
        }
        ListEmptyComponent={
          <EmptyView
            title="No purchases yet"
            message="Create a simulated purchase to split it into four installments."
          />
        }
        renderItem={({ item }) => (
          <PurchaseCard
            purchase={item}
            onPress={() => router.push(`/(app)/purchases/${item.id}`)}
          />
        )}
      />
    </SafeAreaView>
  );
}

const styles = StyleSheet.create({
  safe: { flex: 1 },
  header: {
    paddingHorizontal: Spacing.four,
    paddingTop: Spacing.three,
    paddingBottom: Spacing.two,
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
  },
  title: {
    fontSize: 28,
    fontWeight: '700',
  },
  newButton: {
    paddingHorizontal: Spacing.three,
    paddingVertical: Spacing.two,
    borderRadius: 10,
  },
  newButtonText: {
    fontWeight: '700',
  },
  list: {
    padding: Spacing.four,
    gap: Spacing.two,
    flexGrow: 1,
  },
});
