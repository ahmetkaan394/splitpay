import { Pressable, StyleSheet, Text, View } from 'react-native';

import type { PurchaseListItem } from '@/api/types';
import { Spacing } from '@/constants/theme';
import { useTheme } from '@/hooks/use-theme';
import { formatCents } from '@/lib/money';

type Props = {
  purchase: PurchaseListItem;
  onPress: () => void;
};

export function PurchaseCard({ purchase, onPress }: Props) {
  const theme = useTheme();

  return (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={`${purchase.merchant_name}, ${formatCents(purchase.amount_cents)}, ${purchase.paid_installments_count} of ${purchase.total_installments_count} paid`}
      onPress={onPress}
      style={[styles.card, { backgroundColor: theme.backgroundElement }]}>
      <View style={styles.row}>
        <Text style={[styles.title, { color: theme.text }]}>{purchase.merchant_name}</Text>
        <Text style={[styles.amount, { color: theme.text }]}>
          {formatCents(purchase.amount_cents)}
        </Text>
      </View>
      <Text style={[styles.meta, { color: theme.textSecondary }]}>
        {purchase.paid_installments_count}/{purchase.total_installments_count} paid · Remaining{' '}
        {formatCents(purchase.remaining_cents)}
      </Text>
    </Pressable>
  );
}

const styles = StyleSheet.create({
  card: {
    padding: Spacing.three,
    borderRadius: 12,
    gap: Spacing.one,
  },
  row: {
    flexDirection: 'row',
    justifyContent: 'space-between',
    gap: Spacing.two,
  },
  title: {
    flex: 1,
    fontSize: 17,
    fontWeight: '600',
  },
  amount: {
    fontSize: 17,
    fontWeight: '600',
  },
  meta: {
    fontSize: 13,
  },
});
