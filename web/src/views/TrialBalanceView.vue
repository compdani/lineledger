<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import {
  AccountingApiError,
  accountingApi,
  formatCents,
  todayDateString,
  type AccountingApi,
  type TrialBalanceMode,
  type TrialBalanceReport,
} from '@/accounting/api'
import { accountTypeLabelKey, humanizeValue } from '@/accounting/labels'
import { companyBySlug } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'

const props = defineProps<{ api?: AccountingApi }>()

const api = props.api ?? accountingApi
const { t } = useI18n()
const route = useRoute()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const me = computed(() => cachedMe('staff'))
const company = computed(() => (me.value ? companyBySlug(me.value, slug.value) : undefined))

const asOf = ref(todayDateString())
const mode = ref<TrialBalanceMode>('fiscal')
const report = ref<TrialBalanceReport | null>(null)
const loading = ref(true)
const loadError = ref('')

const rows = computed(() =>
  (report.value?.accounts ?? []).filter(
    (account) => account.debit_cents !== 0 || account.credit_cents !== 0,
  ),
)

const balanced = computed(() => {
  const current = report.value
  return current ? current.total_debit_cents === current.total_credit_cents : false
})

function typeLabel(type: string): string {
  const key = accountTypeLabelKey(type)
  return key ? t(key) : humanizeValue(type)
}

function describe(err: unknown): string {
  if (err instanceof AccountingApiError) {
    if (err.status === 0) {
      return t('trialBalanceNetworkError')
    }
    return err.message || t('trialBalanceUnexpectedError')
  }
  if (err instanceof Error && err.message) {
    return err.message
  }
  return t('trialBalanceUnexpectedError')
}

async function load(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    report.value = await api.getTrialBalance(slug.value, asOf.value, mode.value)
  } catch (err) {
    loadError.value = describe(err)
    report.value = null
  } finally {
    loading.value = false
  }
}

function setMode(next: TrialBalanceMode): void {
  if (mode.value === next) {
    return
  }
  mode.value = next
  void load()
}

onMounted(load)
</script>

<template>
  <AppShell>
    <p v-if="company" class="text-sm text-muted-foreground">{{ company.name }}</p>
    <h1 class="mt-1 text-2xl font-semibold">{{ t('trialBalanceTitle') }}</h1>
    <p class="mt-2 max-w-2xl text-sm text-muted-foreground">{{ t('trialBalanceIntro') }}</p>

    <form class="mt-6 flex flex-wrap items-end gap-3" @submit.prevent="load">
      <div>
        <label class="text-sm font-medium" for="trial-as-of">{{ t('trialBalanceAsOf') }}</label>
        <input
          id="trial-as-of"
          v-model="asOf"
          data-testid="trial-date"
          class="mt-1 rounded-md border border-border bg-card px-3 py-2"
          type="date"
          required
        />
      </div>
      <div>
        <span class="text-sm font-medium">{{ t('trialBalanceView') }}</span>
        <div class="mt-1 flex overflow-hidden rounded-md border border-border" role="group">
          <button
            type="button"
            data-testid="mode-fiscal"
            class="px-4 py-2 text-sm font-medium"
            :class="mode === 'fiscal' ? 'bg-primary text-primary-foreground' : 'bg-card'"
            @click="setMode('fiscal')"
          >
            {{ t('trialBalanceFiscal') }}
          </button>
          <button
            type="button"
            data-testid="mode-cumulative"
            class="px-4 py-2 text-sm font-medium"
            :class="mode === 'cumulative' ? 'bg-primary text-primary-foreground' : 'bg-card'"
            @click="setMode('cumulative')"
          >
            {{ t('trialBalanceCumulative') }}
          </button>
        </div>
      </div>
      <button
        type="submit"
        data-testid="trial-refresh"
        class="inline-flex h-10 items-center justify-center rounded-md bg-primary px-4 text-sm font-medium text-primary-foreground disabled:opacity-60"
        :disabled="loading"
      >
        {{ t('trialBalanceRefresh') }}
      </button>
    </form>

    <div class="mt-4 space-y-3">
      <Notice v-if="loadError" kind="error" :message="loadError" />
    </div>

    <p v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('trialBalanceLoading') }}</p>

    <div v-else-if="report" class="mt-6">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <p class="text-sm text-muted-foreground">
          {{ t('trialBalanceAsOfDate', { date: report.as_of }) }}
        </p>
        <span
          data-testid="trial-balance-status"
          class="rounded-full px-3 py-1 text-sm font-medium"
          :class="balanced ? 'bg-positive-bg text-positive' : 'bg-danger-bg text-destructive'"
        >
          {{ balanced ? t('trialBalanceBalanced') : t('trialBalanceUnbalanced') }}
        </span>
      </div>

      <p
        v-if="!rows.length"
        class="mt-4 rounded-lg border border-border bg-card px-4 py-6 text-sm text-muted-foreground"
      >
        {{ t('trialBalanceEmpty') }}
      </p>

      <div v-else class="mt-4 overflow-x-auto rounded-lg border border-border bg-card">
        <table class="w-full text-left text-sm" data-testid="trial-table">
          <thead class="bg-muted">
            <tr>
              <th class="px-3 py-2 font-medium">{{ t('trialBalanceColCode') }}</th>
              <th class="px-3 py-2 font-medium">{{ t('trialBalanceColName') }}</th>
              <th class="px-3 py-2 font-medium">{{ t('trialBalanceColType') }}</th>
              <th class="px-3 py-2 text-right font-medium">{{ t('trialBalanceColDebit') }}</th>
              <th class="px-3 py-2 text-right font-medium">{{ t('trialBalanceColCredit') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="account in rows"
              :key="account.id"
              class="border-t border-border"
              :data-testid="`trial-row-${account.id}`"
            >
              <td class="px-3 py-2 font-mono">{{ account.code }}</td>
              <td class="px-3 py-2">{{ account.name }}</td>
              <td class="px-3 py-2">{{ typeLabel(account.type) }}</td>
              <td class="px-3 py-2 text-right font-mono tabular-nums">
                {{ account.debit_cents ? formatCents(account.debit_cents) : '—' }}
              </td>
              <td class="px-3 py-2 text-right font-mono tabular-nums">
                {{ account.credit_cents ? formatCents(account.credit_cents) : '—' }}
              </td>
            </tr>
          </tbody>
          <tfoot class="border-t-2 border-border bg-muted" data-testid="trial-totals">
            <tr>
              <th class="px-3 py-2 text-left font-semibold" colspan="3">
                {{ t('trialBalanceTotals') }}
              </th>
              <th class="px-3 py-2 text-right font-mono tabular-nums">
                {{ formatCents(report.total_debit_cents) }}
              </th>
              <th class="px-3 py-2 text-right font-mono tabular-nums">
                {{ formatCents(report.total_credit_cents) }}
              </th>
            </tr>
          </tfoot>
        </table>
      </div>
    </div>
  </AppShell>
</template>
