<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { formatCents } from '@/accounting/api'
import DocumentPrintButton from '@/components/DocumentPrintButton.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import { documentStatusLabel } from '@/format'
import type { PayrollChequeSummary } from './api'

defineProps<{ checks: PayrollChequeSummary[]; slug: string; busy?: boolean }>()
const emit = defineEmits<{ void: [check: PayrollChequeSummary] }>()
const { t } = useI18n()
</script>

<template>
  <h2 class="mt-8 text-lg font-semibold">{{ t('payrollChequesHeading') }}</h2>
  <p
    v-if="!checks.length"
    class="mt-3 rounded-lg border border-border bg-card px-4 py-6 text-sm text-muted-foreground"
    data-testid="payroll-cheques-empty"
  >
    {{ t('payrollChequesEmpty') }}
  </p>
  <div v-else class="mt-3 ui-card overflow-x-auto">
    <table class="ui-table" data-testid="payroll-cheque-table">
      <thead class="bg-muted">
        <tr>
          <th class="px-3 py-2 font-medium">{{ t('payrollChequeNo') }}</th>
          <th class="px-3 py-2 font-medium">{{ t('payrollChequeDate') }}</th>
          <th class="px-3 py-2 font-medium">{{ t('payrollChequePayee') }}</th>
          <th class="px-3 py-2 text-right font-medium">{{ t('payrollChequeAmount') }}</th>
          <th class="px-3 py-2 font-medium">{{ t('payrollChequeStatus') }}</th>
          <th class="px-3 py-2 font-medium">{{ t('payrollColActions') }}</th>
        </tr>
      </thead>
      <tbody>
        <tr
          v-for="cheque in checks"
          :key="cheque.id"
          class="border-t border-border"
          :data-testid="`payroll-cheque-row-${cheque.id}`"
        >
          <td class="px-3 py-2 font-medium">{{ cheque.cheque_no }}</td>
          <td class="px-3 py-2 whitespace-nowrap">{{ cheque.cheque_date }}</td>
          <td class="px-3 py-2">{{ cheque.payee_name }}</td>
          <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">
            {{ formatCents(cheque.amount_cents) }}
          </td>
          <td class="px-3 py-2"><UiBadge :tone="cheque.status === 'posted' ? 'positive' : 'neutral'">{{ documentStatusLabel(cheque.status) }}</UiBadge></td>
          <td class="px-3 py-2">
            <DocumentPrintButton
              :company="slug"
              :path="`payroll-cheques/${cheque.id}/print`"
              :label="t('payrollPrintCheque')"
              :data-testid="`print-cheque-${cheque.id}`"
            />
            <button
              v-if="cheque.status !== 'voided'"
              type="button"
              :data-testid="`void-cheque-${cheque.id}`"
              class="ui-button ui-button-ghost ui-button-sm text-destructive"
              :disabled="busy"
              @click="emit('void', cheque)"
            >
              {{ t('payrollVoidCheque') }}
            </button>
          </td>
        </tr>
      </tbody>
    </table>
  </div>
</template>
