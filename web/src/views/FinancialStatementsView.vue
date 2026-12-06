<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { formatCents, todayDateString } from '@/accounting/api'
import { companyBySlug } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import {
  ReportsApiError,
  reportsApi,
  type BalanceSheetReport,
  type ProfitAndLossReport,
  type ReportsApi,
} from '@/reports/api'

const props = defineProps<{ api?: ReportsApi }>()

const api = props.api ?? reportsApi
const { t } = useI18n()
const route = useRoute()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const me = computed(() => cachedMe('staff'))
const company = computed(() => (me.value ? companyBySlug(me.value, slug.value) : undefined))

type Tab = 'pnl' | 'balance'

const tab = ref<Tab>('pnl')

const pnlFrom = ref(`${todayDateString().slice(0, 4)}-01-01`)
const pnlTo = ref(todayDateString())
const pnl = ref<ProfitAndLossReport | null>(null)
const pnlLoading = ref(true)
const pnlError = ref('')

const balanceAsOf = ref(todayDateString())
const balance = ref<BalanceSheetReport | null>(null)
const balanceLoading = ref(false)
const balanceError = ref('')

function describe(err: unknown): string {
  if (err instanceof ReportsApiError) {
    if (err.status === 0) {
      return t('statementsNetworkError')
    }
    return err.message || t('statementsUnexpectedError')
  }
  if (err instanceof Error && err.message) {
    return err.message
  }
  return t('statementsUnexpectedError')
}

function validDate(value: string): boolean {
  return /^\d{4}-\d{2}-\d{2}$/.test(value)
}

async function loadPnl(): Promise<void> {
  pnlError.value = ''
  const from = pnlFrom.value.trim()
  const to = pnlTo.value.trim()
  if (!validDate(from) || !validDate(to) || to < from) {
    pnlError.value = t('statementsRequiredDates')
    pnl.value = null
    return
  }
  pnlLoading.value = true
  try {
    pnl.value = await api.getProfitAndLoss(slug.value, from, to)
  } catch (err) {
    pnlError.value = describe(err)
    pnl.value = null
  } finally {
    pnlLoading.value = false
  }
}

async function loadBalance(): Promise<void> {
  balanceError.value = ''
  const asOf = balanceAsOf.value.trim()
  if (!validDate(asOf)) {
    balanceError.value = t('statementsRequiredDates')
    balance.value = null
    return
  }
  balanceLoading.value = true
  try {
    balance.value = await api.getBalanceSheet(slug.value, asOf)
  } catch (err) {
    balanceError.value = describe(err)
    balance.value = null
  } finally {
    balanceLoading.value = false
  }
}

function selectTab(next: Tab): void {
  if (tab.value === next) {
    return
  }
  tab.value = next
  if (next === 'balance') {
    void loadBalance()
  }
}

const pnlHasLines = computed(() => {
  const report = pnl.value
  if (!report) {
    return false
  }
  return report.income.length + report.cost_of_goods_sold.length + report.expenses.length > 0
})

const balanceHasLines = computed(() => {
  const report = balance.value
  if (!report) {
    return false
  }
  return report.assets.length + report.liabilities.length + report.equity.length > 0
})

watch(
  () => route.params.company,
  () => {
    void loadPnl()
    if (tab.value === 'balance') {
      void loadBalance()
    }
  },
)

onMounted(loadPnl)
</script>

<template>
  <AppShell>
    <div>
      <p v-if="company" class="text-sm text-muted-foreground">{{ company.name }}</p>
      <h1 class="mt-1 text-2xl font-semibold">{{ t('statementsTitle') }}</h1>
      <p class="mt-2 max-w-2xl text-sm text-muted-foreground">{{ t('statementsIntro') }}</p>
    </div>

    <div class="mt-6 flex flex-wrap gap-2" role="tablist" data-testid="statements-tabs">
      <button
        type="button"
        role="tab"
        data-testid="tab-pnl"
        class="inline-flex h-10 items-center justify-center rounded-md px-4 text-sm font-medium"
        :class="tab === 'pnl' ? 'bg-primary text-primary-foreground' : 'border border-border bg-card'"
        :aria-selected="tab === 'pnl'"
        @click="selectTab('pnl')"
      >
        {{ t('statementsTabProfitLoss') }}
      </button>
      <button
        type="button"
        role="tab"
        data-testid="tab-balance-sheet"
        class="inline-flex h-10 items-center justify-center rounded-md px-4 text-sm font-medium"
        :class="tab === 'balance' ? 'bg-primary text-primary-foreground' : 'border border-border bg-card'"
        :aria-selected="tab === 'balance'"
        @click="selectTab('balance')"
      >
        {{ t('statementsTabBalanceSheet') }}
      </button>
    </div>

    <section v-if="tab === 'pnl'" class="mt-6" data-testid="pnl-section">
      <form class="flex flex-wrap items-end gap-3" @submit.prevent="loadPnl">
        <div>
          <label class="text-sm font-medium" for="pnl-from">{{ t('statementsFrom') }}</label>
          <input
            id="pnl-from"
            v-model="pnlFrom"
            data-testid="pnl-from"
            class="mt-1 rounded-md border border-border bg-card px-3 py-2"
            type="date"
          />
        </div>
        <div>
          <label class="text-sm font-medium" for="pnl-to">{{ t('statementsTo') }}</label>
          <input
            id="pnl-to"
            v-model="pnlTo"
            data-testid="pnl-to"
            class="mt-1 rounded-md border border-border bg-card px-3 py-2"
            type="date"
          />
        </div>
        <button
          type="submit"
          data-testid="pnl-refresh"
          class="inline-flex h-10 items-center justify-center rounded-md bg-primary px-4 text-sm font-medium text-primary-foreground disabled:opacity-60"
          :disabled="pnlLoading"
        >
          {{ t('statementsShow') }}
        </button>
      </form>

      <Notice v-if="pnlError" kind="error" :message="pnlError" class="mt-4" />

      <p v-if="pnlLoading" class="mt-4 text-sm text-muted-foreground">
        {{ t('statementsLoading') }}
      </p>

      <div v-else-if="pnl" class="mt-4" data-testid="pnl-report">
        <p class="text-sm text-muted-foreground">
          {{ t('statementsPeriod', { from: pnl.from, to: pnl.to }) }}
        </p>

        <p
          v-if="!pnlHasLines"
          class="mt-4 rounded-lg border border-border bg-card px-4 py-6 text-sm text-muted-foreground"
        >
          {{ t('statementsEmpty') }}
        </p>

        <div class="mt-4 overflow-x-auto rounded-lg border border-border bg-card">
          <table class="w-full text-left text-sm" data-testid="pnl-table">
            <thead class="bg-muted">
              <tr>
                <th class="px-3 py-2 font-medium">{{ t('statementsColAccount') }}</th>
                <th class="px-3 py-2 text-right font-medium">{{ t('statementsColAmount') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr class="bg-muted/60">
                <th class="px-3 py-2 text-left font-semibold" colspan="2">
                  {{ t('statementsIncome') }}
                </th>
              </tr>
              <tr
                v-for="line in pnl.income"
                :key="`income-${line.id}`"
                class="border-t border-border"
                :data-testid="`pnl-income-${line.id}`"
              >
                <td class="px-3 py-2">{{ line.code }} — {{ line.name }}</td>
                <td class="px-3 py-2 text-right font-mono tabular-nums">
                  {{ formatCents(line.balance_cents) }}
                </td>
              </tr>
              <tr class="border-t border-border font-medium">
                <td class="px-3 py-2">{{ t('statementsTotalIncome') }}</td>
                <td
                  class="px-3 py-2 text-right font-mono tabular-nums"
                  data-testid="pnl-total-income"
                >
                  {{ formatCents(pnl.total_income_cents) }}
                </td>
              </tr>

              <tr class="bg-muted/60">
                <th class="px-3 py-2 text-left font-semibold" colspan="2">
                  {{ t('statementsCostOfGoodsSold') }}
                </th>
              </tr>
              <tr
                v-for="line in pnl.cost_of_goods_sold"
                :key="`cogs-${line.id}`"
                class="border-t border-border"
                :data-testid="`pnl-cogs-${line.id}`"
              >
                <td class="px-3 py-2">{{ line.code }} — {{ line.name }}</td>
                <td class="px-3 py-2 text-right font-mono tabular-nums">
                  {{ formatCents(line.balance_cents) }}
                </td>
              </tr>
              <tr class="border-t border-border font-medium">
                <td class="px-3 py-2">{{ t('statementsTotalCogs') }}</td>
                <td class="px-3 py-2 text-right font-mono tabular-nums" data-testid="pnl-total-cogs">
                  {{ formatCents(pnl.total_cogs_cents) }}
                </td>
              </tr>

              <tr class="border-t border-border font-semibold">
                <td class="px-3 py-2">{{ t('statementsGrossProfit') }}</td>
                <td
                  class="px-3 py-2 text-right font-mono tabular-nums"
                  data-testid="pnl-gross-profit"
                >
                  {{ formatCents(pnl.gross_profit_cents) }}
                </td>
              </tr>

              <tr class="bg-muted/60">
                <th class="px-3 py-2 text-left font-semibold" colspan="2">
                  {{ t('statementsExpenses') }}
                </th>
              </tr>
              <tr
                v-for="line in pnl.expenses"
                :key="`expense-${line.id}`"
                class="border-t border-border"
                :data-testid="`pnl-expense-${line.id}`"
              >
                <td class="px-3 py-2">{{ line.code }} — {{ line.name }}</td>
                <td class="px-3 py-2 text-right font-mono tabular-nums">
                  {{ formatCents(line.balance_cents) }}
                </td>
              </tr>
              <tr class="border-t border-border font-medium">
                <td class="px-3 py-2">{{ t('statementsTotalExpenses') }}</td>
                <td
                  class="px-3 py-2 text-right font-mono tabular-nums"
                  data-testid="pnl-total-expenses"
                >
                  {{ formatCents(pnl.total_expenses_cents) }}
                </td>
              </tr>

              <tr class="border-t-2 border-border bg-muted font-semibold">
                <td class="px-3 py-2">{{ t('statementsNetIncome') }}</td>
                <td class="px-3 py-2 text-right font-mono tabular-nums" data-testid="pnl-net-income">
                  {{ formatCents(pnl.net_income_cents) }}
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </section>

    <section v-else class="mt-6" data-testid="balance-section">
      <form class="flex flex-wrap items-end gap-3" @submit.prevent="loadBalance">
        <div>
          <label class="text-sm font-medium" for="balance-as-of">{{ t('statementsAsOf') }}</label>
          <input
            id="balance-as-of"
            v-model="balanceAsOf"
            data-testid="balance-as-of"
            class="mt-1 rounded-md border border-border bg-card px-3 py-2"
            type="date"
          />
        </div>
        <button
          type="submit"
          data-testid="balance-refresh"
          class="inline-flex h-10 items-center justify-center rounded-md bg-primary px-4 text-sm font-medium text-primary-foreground disabled:opacity-60"
          :disabled="balanceLoading"
        >
          {{ t('statementsShow') }}
        </button>
      </form>

      <Notice v-if="balanceError" kind="error" :message="balanceError" class="mt-4" />

      <p v-if="balanceLoading" class="mt-4 text-sm text-muted-foreground">
        {{ t('statementsLoading') }}
      </p>

      <div v-else-if="balance" class="mt-4" data-testid="balance-report">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <p class="text-sm text-muted-foreground">
            {{ t('statementsAsOfDate', { date: balance.as_of }) }}
          </p>
          <span
            data-testid="balance-status"
            class="rounded-full px-3 py-1 text-sm font-medium"
            :class="balance.balanced ? 'bg-positive-bg text-positive' : 'bg-danger-bg text-destructive'"
          >
            {{ balance.balanced ? t('statementsBalanced') : t('statementsUnbalanced') }}
          </span>
        </div>

        <p
          v-if="!balanceHasLines"
          class="mt-4 rounded-lg border border-border bg-card px-4 py-6 text-sm text-muted-foreground"
        >
          {{ t('statementsEmpty') }}
        </p>

        <div class="mt-4 overflow-x-auto rounded-lg border border-border bg-card">
          <table class="w-full text-left text-sm" data-testid="balance-table">
            <thead class="bg-muted">
              <tr>
                <th class="px-3 py-2 font-medium">{{ t('statementsColAccount') }}</th>
                <th class="px-3 py-2 text-right font-medium">{{ t('statementsColAmount') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr class="bg-muted/60">
                <th class="px-3 py-2 text-left font-semibold" colspan="2">
                  {{ t('statementsAssets') }}
                </th>
              </tr>
              <tr
                v-for="line in balance.assets"
                :key="`asset-${line.id}`"
                class="border-t border-border"
                :data-testid="`balance-asset-${line.id}`"
              >
                <td class="px-3 py-2">{{ line.code }} — {{ line.name }}</td>
                <td class="px-3 py-2 text-right font-mono tabular-nums">
                  {{ formatCents(line.balance_cents) }}
                </td>
              </tr>
              <tr class="border-t border-border font-medium">
                <td class="px-3 py-2">{{ t('statementsTotalAssets') }}</td>
                <td
                  class="px-3 py-2 text-right font-mono tabular-nums"
                  data-testid="balance-total-assets"
                >
                  {{ formatCents(balance.total_assets_cents) }}
                </td>
              </tr>

              <tr class="bg-muted/60">
                <th class="px-3 py-2 text-left font-semibold" colspan="2">
                  {{ t('statementsLiabilities') }}
                </th>
              </tr>
              <tr
                v-for="line in balance.liabilities"
                :key="`liability-${line.id}`"
                class="border-t border-border"
                :data-testid="`balance-liability-${line.id}`"
              >
                <td class="px-3 py-2">{{ line.code }} — {{ line.name }}</td>
                <td class="px-3 py-2 text-right font-mono tabular-nums">
                  {{ formatCents(line.balance_cents) }}
                </td>
              </tr>
              <tr class="border-t border-border font-medium">
                <td class="px-3 py-2">{{ t('statementsTotalLiabilities') }}</td>
                <td
                  class="px-3 py-2 text-right font-mono tabular-nums"
                  data-testid="balance-total-liabilities"
                >
                  {{ formatCents(balance.total_liabilities_cents) }}
                </td>
              </tr>

              <tr class="bg-muted/60">
                <th class="px-3 py-2 text-left font-semibold" colspan="2">
                  {{ t('statementsEquity') }}
                </th>
              </tr>
              <tr
                v-for="line in balance.equity"
                :key="`equity-${line.id}`"
                class="border-t border-border"
                :data-testid="`balance-equity-${line.id}`"
              >
                <td class="px-3 py-2">{{ line.code }} — {{ line.name }}</td>
                <td class="px-3 py-2 text-right font-mono tabular-nums">
                  {{ formatCents(line.balance_cents) }}
                </td>
              </tr>
              <tr class="border-t border-border">
                <td class="px-3 py-2">{{ t('statementsCurrentNetIncome') }}</td>
                <td
                  class="px-3 py-2 text-right font-mono tabular-nums"
                  data-testid="balance-current-net-income"
                >
                  {{ formatCents(balance.current_net_income_cents) }}
                </td>
              </tr>
              <tr class="border-t border-border font-medium">
                <td class="px-3 py-2">{{ t('statementsTotalEquity') }}</td>
                <td
                  class="px-3 py-2 text-right font-mono tabular-nums"
                  data-testid="balance-total-equity"
                >
                  {{ formatCents(balance.total_equity_cents) }}
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </section>
  </AppShell>
</template>
