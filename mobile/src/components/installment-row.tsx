import { Pressable, StyleSheet, Text, View } from 'react-native';

import type { Installment, UpcomingInstallment } from '@/api/types';
import { Spacing } from '@/constants/theme';
import { useTheme } from '@/hooks/use-theme';
import { formatCalendarDate } from '@/lib/date';
import { formatCents } from '@/lib/money';

type Props = {
  installment: Installment | UpcomingInstallment;
  merchantName?: string;
  onPay?: () => void;
  paying?: boolean;
};

export function InstallmentRow({ installment, merchantName, onPay, paying }: Props) {
  const theme = useTheme();
  const pending = installment.status === 'pending';

  return (
    <View
      style={[styles.row, { backgroundColor: theme.backgroundElement }]}
      accessibilityLabel={`Installment ${installment.sequence}, ${formatCents(installment.amount_cents)}, due ${formatCalendarDate(installment.due_date)}, ${installment.status}`}>
      <View style={styles.meta}>
        <Text style={[styles.title, { color: theme.text }]}>
          {merchantName
            ? `${merchantName} · #${installment.sequence}`
            : `Installment ${installment.sequence}`}
        </Text>
        <Text style={[styles.subtitle, { color: theme.textSecondary }]}>
          Due {formatCalendarDate(installment.due_date)} · {installment.status}
        </Text>
      </View>
      <View style={styles.right}>
        <Text style={[styles.amount, { color: theme.text }]}>
          {formatCents(installment.amount_cents)}
        </Text>
        {pending && onPay ? (
          <Pressable
            accessibilityRole="button"
            accessibilityLabel={`Pay installment ${installment.sequence}`}
            disabled={paying}
            onPress={onPay}
            style={[styles.payButton, { opacity: paying ? 0.5 : 1, borderColor: theme.text }]}>
            <Text style={[styles.payText, { color: theme.text }]}>
              {paying ? 'Paying…' : 'Pay (simulated)'}
            </Text>
          </Pressable>
        ) : null}
      </View>
    </View>
  );
}

const styles = StyleSheet.create({
  row: {
    flexDirection: 'row',
    justifyContent: 'space-between',
    gap: Spacing.two,
    padding: Spacing.three,
    borderRadius: 12,
  },
  meta: {
    flex: 1,
    gap: 4,
  },
  title: {
    fontSize: 16,
    fontWeight: '600',
  },
  subtitle: {
    fontSize: 13,
  },
  right: {
    alignItems: 'flex-end',
    gap: Spacing.two,
  },
  amount: {
    fontSize: 16,
    fontWeight: '600',
  },
  payButton: {
    borderWidth: 1,
    borderRadius: 8,
    paddingHorizontal: Spacing.two,
    paddingVertical: 6,
  },
  payText: {
    fontSize: 13,
    fontWeight: '600',
  },
});
