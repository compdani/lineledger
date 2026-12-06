<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { formatCents } from '../accounting/api'
import UiPagination from '../components/ui/UiPagination.vue'
import type { QuickBooksBackupTrialBalance } from './api'
import { quickBooksNativeTypeLabel } from './nativeType'

const props = defineProps<{ trial: QuickBooksBackupTrialBalance }>()
const { t } = useI18n()
const pageSize = 25
const page = ref(1)

const diagnostics = computed(() => [
  ['quickbooksBackupTrialNonposting', props.trial.excluded_nonposting_groups],
  ['quickbooksBackupTrialZeroOnly', props.trial.zero_only_groups],
  ['quickbooksBackupTrialAmbiguous', props.trial.ambiguous_groups],
  ['quickbooksBackupTrialUnresolvedAccounts', props.trial.unresolved_accounts],
  ['quickbooksBackupTrialUnresolvedAmounts', props.trial.unresolved_amounts],
  ['quickbooksBackupTrialUnresolvedSupplemental', props.trial.unresolved_supplemental],
  ['quickbooksBackupTrialOpaque', props.trial.opaque_records],
  ['quickbooksBackupTrialInvalid', props.trial.invalid_records],
].filter((entry) => Number(entry[1]) > 0))

const amount = formatCents
const trialRows = computed(() => props.trial.rows ?? [])
const pages = computed(() => Math.max(1, Math.ceil(trialRows.value.length / pageSize)))
const visibleRows = computed(() => trialRows.value.slice((page.value - 1) * pageSize, page.value * pageSize))

function nativeType(code?: string): string {
  return quickBooksNativeTypeLabel((key) => String(t(key)), code)
}

function rowAmount(row: { debit_cents: string; credit_cents: string }, side: 'debit' | 'credit'): string {
  const value = side === 'debit' ? row.debit_cents : row.credit_cents
  return value === '0' ? '' : amount(value)
}
</script>

<template>
  <details class="min-w-0 rounded-md border border-border p-3 text-sm">
    <summary class="cursor-pointer font-medium">
      {{ t('quickbooksBackupTrialTitle') }}
      <span v-if="!trial.totals_withheld" class="font-normal text-muted-foreground"> · {{ t('quickbooksBackupTrialTotals', {
        accounts: trial.account_count, debit: amount(trial.debit_cents), credit: amount(trial.credit_cents),
      }) }}</span>
    </summary>
    <div class="mt-2 space-y-3">
      <p>{{ t('quickbooksBackupTrialNotice') }}</p>
      <div class="text-muted-foreground">
        <p v-if="trial.totals_withheld">{{ t('quickbooksBackupTrialWithheld') }}</p>
        <template v-else>
          <p>{{ t('quickbooksBackupTrialTotals', {
            accounts: trial.account_count,
            debit: amount(trial.debit_cents),
            credit: amount(trial.credit_cents),
          }) }}</p>
          <p>{{ t('quickbooksBackupTrialGroups', {
            included: trial.included_groups,
            splits: trial.included_splits,
            supplemental: trial.supplemental_pairs,
          }) }}</p>
        </template>
        <p v-if="trial.earliest_date && trial.latest_date">{{ t('quickbooksBackupTrialDates', {
          earliest: trial.earliest_date, latest: trial.latest_date,
        }) }}</p>
        <p v-if="!trial.totals_withheld && trial.balanced">{{ t('quickbooksBackupTrialComplete') }}</p>
        <p v-if="!trial.projection_complete">{{ t('quickbooksBackupTrialIncomplete') }}</p>
        <p v-if="trial.limited">{{ t('quickbooksBackupTrialLimited') }}</p>
        <p v-if="trial.inventory_limited">{{ t('quickbooksBackupTrialInventoryLimited') }}</p>
        <p v-if="trial.supplemental_unverified">{{ t('quickbooksBackupTrialSupplementalUnverified') }}</p>
        <p v-if="trial.samples_omitted">{{ t('quickbooksBackupTrialSamplesOmitted') }}</p>
        <p v-for="[key, count] in diagnostics" :key="key">{{ t(String(key), { count }) }}</p>
      </div>
      <template v-if="trial.rows?.length">
        <p>{{ t('quickbooksBackupTrialRowsShown', { shown: trial.rows.length, total: trial.account_count }) }}</p>
        <div class="min-w-0 overflow-x-auto">
          <table class="ui-table">
            <thead>
              <tr>
                <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupTrialAccount') }}</th>
                <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupChartNativeType') }}</th>
                <th scope="col" class="px-3 py-2 text-right">{{ t('quickbooksBackupTrialDebit') }}</th>
                <th scope="col" class="px-3 py-2 text-right">{{ t('quickbooksBackupTrialCredit') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="row in visibleRows" :key="row.account_id" class="border-t border-border">
                <th scope="row" class="break-words px-3 py-2 text-left font-normal">
                  {{ row.full_name || row.name || row.account_id }}
                  <span v-if="row.number" class="block whitespace-nowrap text-xs text-muted-foreground">{{ row.number }}</span>
                </th>
                <td class="whitespace-nowrap px-3 py-2">{{ nativeType(row.native_type) }}</td>
                <td class="whitespace-nowrap px-3 py-2 text-right tabular-nums">{{ rowAmount(row, 'debit') }}</td>
                <td class="whitespace-nowrap px-3 py-2 text-right tabular-nums">{{ rowAmount(row, 'credit') }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <UiPagination v-if="pages > 1" class="justify-end" :page="page" :pages="pages" :label="t('quickbooksBackupTrialTitle')" @change="page = $event" />
      </template>
    </div>
  </details>
</template>
