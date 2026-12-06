<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { formatCents } from '@/accounting/api'

defineProps<{
  columnsBeforeTotal: number
  subtotal: number
  tax: number
  total: number
  testIdPrefix: string
}>()

const { t } = useI18n()
</script>

<template>
  <tfoot class="border-t border-border bg-muted" :data-testid="`${testIdPrefix}-totals`">
    <tr>
      <th scope="row" :colspan="columnsBeforeTotal" class="text-right">{{ t('documentSubtotal') }}</th>
      <td class="whitespace-nowrap text-right font-mono tabular-nums" :data-testid="`${testIdPrefix}-subtotal`">{{ formatCents(subtotal) }}</td>
      <td></td>
    </tr>
    <tr>
      <th scope="row" :colspan="columnsBeforeTotal" class="text-right">{{ t('documentTax') }}</th>
      <td class="whitespace-nowrap text-right font-mono tabular-nums" :data-testid="`${testIdPrefix}-tax`">{{ formatCents(tax) }}</td>
      <td></td>
    </tr>
    <tr class="text-base font-semibold">
      <th scope="row" :colspan="columnsBeforeTotal" class="text-right">{{ t('documentTotal') }}</th>
      <td class="whitespace-nowrap text-right font-mono tabular-nums" :data-testid="`${testIdPrefix}-total`">{{ formatCents(total) }}</td>
      <td></td>
    </tr>
  </tfoot>
</template>
