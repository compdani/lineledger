<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { companyBySlug } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import DashboardTips from '@/components/DashboardTips.vue'
import UiChartPanel from '@/components/ui/UiChartPanel.vue'
import UiEmptyState from '@/components/ui/UiEmptyState.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiPageHeader from '@/components/ui/UiPageHeader.vue'
import { insightsApi, type InsightsApi, type TodayInsight } from '@/insights/api'
import {
  workspaceApi,
  workspaceMessage,
  type Dashboard,
  type OnboardingAction,
  type WorkspaceApi,
} from '@/workspace/api'

const props = defineProps<{ api?: WorkspaceApi; insights?: InsightsApi }>()
const api = props.api ?? workspaceApi
const insightApi = props.insights ?? insightsApi

const { t } = useI18n()
const route = useRoute()
const me = computed(() => cachedMe('staff'))
const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const company = computed(() => (me.value ? companyBySlug(me.value, slug.value) : undefined))

const dashboard = ref<Dashboard | null>(null)
const todayInsight = ref<TodayInsight | null>(null)
const insightDismissed = ref(false)
const loading = ref(true)
const loadError = ref('')
const bannerDismissing = ref(false)
const bannerError = ref('')
let loadGeneration = 0

const visibleInsight = computed(() => {
  if (insightDismissed.value) return null
  const insight = todayInsight.value?.insight
  if (!insight || todayInsight.value?.enabled === false) return null
  return insight
})

function insightDismissKey(): string {
  const insight = todayInsight.value?.insight
  const companyID = company.value?.id ?? ''
  if (!insight || !companyID) return ''
  return `insight-dismissed-${companyID}-${insight.date}`
}

function syncInsightDismissal(): void {
  const key = insightDismissKey()
  insightDismissed.value = key !== '' && globalThis.localStorage?.getItem(key) === '1'
}

function dismissInsight(): void {
  const key = insightDismissKey()
  if (!key) return
  globalThis.localStorage?.setItem(key, '1')
  insightDismissed.value = true
}

function describe(error: unknown): string {
  return workspaceMessage(error)
}

async function load(): Promise<void> {
  const companySlug = slug.value
  if (!companySlug) return
  const generation = ++loadGeneration
  loading.value = true
  loadError.value = ''
  dashboard.value = null
  todayInsight.value = null
  const insight = insightApi.today(companySlug).then((result) => {
    if (generation !== loadGeneration) return
    todayInsight.value = result
    syncInsightDismissal()
  }).catch(() => {
    // An unavailable insight does not affect the books.
  })
  try {
    const result = await api.dashboard(companySlug)
    if (generation === loadGeneration) dashboard.value = result
  } catch (error) {
    if (generation === loadGeneration) loadError.value = describe(error)
  } finally {
    if (generation === loadGeneration) loading.value = false
  }
  await insight
}

async function dismissBanner(): Promise<void> {
  if (!slug.value || bannerDismissing.value) return
  const companySlug = slug.value
  if (!window.confirm('Hide this reminder for good? You can still finish the import from company settings.')) return
  bannerDismissing.value = true
  bannerError.value = ''
  try {
    await api.dismissImportBanner(companySlug)
    if (dashboard.value && slug.value === companySlug) {
      dashboard.value = { ...dashboard.value, quickbooks_import: undefined }
    }
  } catch (error) {
    bannerError.value = describe(error)
  } finally {
    bannerDismissing.value = false
  }
}

async function updateOnboarding(action: OnboardingAction): Promise<void> {
  const companySlug = slug.value
  const onboarding = await api.updateOnboarding(companySlug, action)
  if (dashboard.value && slug.value === companySlug) {
    dashboard.value = { ...dashboard.value, onboarding }
  }
}

const currency = computed(() => dashboard.value?.currency_code || 'USD')
const wholeFormat = computed(() => new Intl.NumberFormat('en-US', {
  style: 'currency', currency: currency.value, maximumFractionDigits: 0, minimumFractionDigits: 0,
}))
const trendFormat = new Intl.NumberFormat('en-US', { minimumFractionDigits: 1, maximumFractionDigits: 1 })
const shortDate = new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric', timeZone: 'UTC' })

function whole(cents: number): string {
  return wholeFormat.value.format(cents / 100)
}

function trend(value: number): string {
  return `${trendFormat.format(Math.abs(value))}%`
}

const position = computed(() => [
  { label: 'Cash', cents: dashboard.value?.cash?.cents, color: '#1D9E75' },
  { label: 'Receivable', cents: dashboard.value?.accounts_receivable?.cents, color: '#2563EB' },
  { label: 'Payable', cents: dashboard.value?.accounts_payable?.cents, color: '#F59E0B' },
].filter((item): item is { label: string; cents: number; color: string } => item.cents !== undefined))
const hasPosition = computed(() => position.value.some(({ cents }) => cents !== 0))
const hasProfit = computed(() => !!dashboard.value?.profit &&
  (dashboard.value.profit.ytd_income_cents !== 0 || dashboard.value.profit.ytd_expense_cents !== 0))
const cashFlow = computed(() => dashboard.value?.cash_flow ?? [])
const cashSeries = computed(() => cashFlow.value.length ? [
  { label: 'Inflow', cents: cashFlow.value.map((month) => month.inflow_cents), color: '#1D9E75' },
  { label: 'Outflow', cents: cashFlow.value.map((month) => month.outflow_cents), color: '#A1A1AA' },
] : [])
const kpis = computed(() => {
  const result = dashboard.value
  if (!result) return []
  const reports = result.sections.reports
  return [
    ...(result.cash ? [{
      key: 'cash', title: t('dashboardCash'), cents: result.cash.cents, pct: result.cash.change_pct,
      detail: t('dashboardNoPriorData'), danger: false,
      to: reports ? `/${slug.value}/reports/cash-on-hand` : `/${slug.value}/banking/register`,
    }] : []),
    ...(result.accounts_receivable ? [{
      key: 'receivable', title: t('dashboardReceivable'), cents: result.accounts_receivable.cents, pct: null,
      detail: t('dashboardOpenInvoices', { count: result.accounts_receivable.count ?? 0 }, result.accounts_receivable.count ?? 0), danger: false,
      to: reports ? `/${slug.value}/reports/open-invoices` : `/${slug.value}/sales/invoices`,
    }] : []),
    ...(result.accounts_payable ? [{
      key: 'payable', title: t('dashboardPayable'), cents: result.accounts_payable.cents, pct: null,
      detail: result.accounts_payable.due_this_week
        ? t('dashboardDueThisWeek', { count: result.accounts_payable.due_this_week }) : t('dashboardNoneDue'),
      danger: Boolean(result.accounts_payable.due_this_week),
      to: reports ? `/${slug.value}/reports/ap-aging` : `/${slug.value}/purchases/bills`,
    }] : []),
    ...(result.profit ? [{
      key: 'profit', title: t('dashboardNetIncomeMtd'), cents: result.profit.mtd_net_cents, pct: result.profit.mtd_change_pct,
      detail: t('dashboardNoPriorData'), danger: false, to: `/${slug.value}/reports/income-statement`,
    }] : []),
  ]
})

const importPath = computed(() => (slug.value ? `/${slug.value}/import-from-quickbooks` : '/companies'))

watch(
  () => route.params.company,
  () => {
    void load()
  },
)

onMounted(load)
</script>

<template>
  <AppShell>
    <UiPageHeader :title="t('dashboard')" :subtitle="company ? `${company.name} · ${t('dashboardOverview')}` : undefined" />
    <Notice v-if="route.query.quickbooks === 'imported'" class="mb-5" kind="status" :message="t('dashboardQuickBooksImported')" data-testid="dashboard-import-done" />
    <div v-if="dashboard?.quickbooks_import" class="mb-5 flex items-start gap-3 rounded-lg border border-amber-300 bg-amber-50 p-4 dark:border-amber-500/40 dark:bg-amber-500/10" data-testid="dashboard-import-banner">
      <UiIcon name="arrow-down-tray" class="mt-0.5 size-5 text-amber-600 dark:text-amber-400" />
      <div class="flex-1">
        <p class="font-medium text-amber-900 dark:text-amber-200">{{ t('dashboardFinishSetup') }}</p>
        <p class="mt-1 text-sm text-amber-800 dark:text-amber-200/80">{{ t('dashboardImportNote') }}</p>
        <RouterLink :to="importPath" class="ui-button ui-button-sm ui-button-primary mt-3" data-testid="dashboard-continue-import">{{ t('dashboardContinueImport') }}</RouterLink>
        <Notice v-if="bannerError" class="mt-3" kind="error" :message="bannerError" />
      </div>
      <button type="button" class="ui-button ui-button-ghost ui-button-icon size-8 min-h-0" :aria-label="t('dashboardDismiss')" :disabled="bannerDismissing" data-testid="dashboard-dismiss-import" @click="dismissBanner">
        <UiIcon name="x-mark" />
      </button>
    </div>
    <DashboardTips v-if="dashboard?.onboarding" :key="slug" :onboarding="dashboard.onboarding" :update="updateOnboarding" />

    <div
      v-if="visibleInsight"
      class="mb-5 rounded-lg border border-indigo-300 bg-indigo-50 p-4 dark:border-indigo-500/40 dark:bg-indigo-500/10"
      data-testid="daily-insight-card"
    >
      <div class="flex items-start gap-3">
        <UiIcon name="sparkles" class="mt-0.5 size-5 text-indigo-600 dark:text-indigo-400" />
        <div class="flex-1">
          <div class="flex flex-wrap items-center gap-2">
            <p class="text-xs font-medium uppercase text-indigo-700 dark:text-indigo-300">{{ t('insightsDailyLabel') }}</p>
            <span
              v-if="visibleInsight.source === 'ai'"
              class="rounded bg-indigo-600 px-1.5 py-0.5 text-[10px] font-semibold uppercase text-white"
              :title="t('insightsAiBadgeTitle')"
              data-testid="daily-insight-ai-badge"
            >
              {{ t('insightsAiBadge') }}
            </span>
          </div>
          <p class="mt-1 font-medium text-indigo-900 dark:text-indigo-100" data-testid="daily-insight-headline">{{ visibleInsight.headline }}</p>
          <p class="mt-1 text-sm text-indigo-800/80 dark:text-indigo-200/80">{{ visibleInsight.body }}</p>
          <div class="mt-3 flex flex-wrap items-center gap-2">
            <RouterLink
              v-if="visibleInsight.cta"
              :to="visibleInsight.cta.route"
              class="ui-button ui-button-sm ui-button-primary"
              data-testid="daily-insight-cta"
            >
              {{ visibleInsight.cta.label }}
            </RouterLink>
            <RouterLink
              :to="`/${slug}/insights`"
              class="ui-button ui-button-sm ui-button-ghost"
              data-testid="daily-insight-history"
            >
              {{ t('insightsPast') }}
            </RouterLink>
          </div>
        </div>
        <button
          type="button"
          class="ui-button ui-button-icon ui-button-ghost size-8 min-h-0"
          :aria-label="t('insightsDismiss')"
          data-testid="daily-insight-dismiss"
          @click="dismissInsight"
        >
          <UiIcon name="x-mark" />
        </button>
      </div>
    </div>

    <Notice v-if="loadError" class="mt-5" kind="error" :message="loadError" />
    <p v-else-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('dashboardLoading') }}</p>

    <template v-else-if="dashboard">
      <div v-if="kpis.length" class="mb-3 grid grid-cols-2 gap-3 xl:grid-cols-4">
        <RouterLink v-for="item in kpis" :key="item.key" :to="item.to" class="min-w-0 rounded-lg bg-muted p-4 transition-colors hover:bg-secondary" :data-testid="`dashboard-${item.key}`">
          <p class="text-sm text-muted-foreground">{{ item.title }}</p>
          <p class="mt-1.5 text-xl font-semibold tabular-nums sm:text-2xl">{{ whole(item.cents) }}</p>
          <p v-if="item.pct != null" class="mt-1 flex items-center gap-1 text-xs tabular-nums" :class="item.pct >= 0 ? 'text-emerald-600 dark:text-emerald-500' : 'text-red-600 dark:text-red-500'">
            <UiIcon :name="item.pct >= 0 ? 'arrow-up-right' : 'arrow-down-right'" class="size-3" />
            {{ trend(item.pct) }}
          </p>
          <p v-else class="mt-1 text-xs" :class="item.danger ? 'text-red-600 dark:text-red-500' : 'text-muted-foreground'">{{ item.detail }}</p>
        </RouterLink>
      </div>

      <UiChartPanel
        v-if="dashboard.sections.banking"
        class="mb-3" data-testid="dashboard-cash-flow" title="Cash flow" period="Last 6 months"
        :labels="cashFlow.map((month) => month.label)" :series="cashSeries" :currency="currency"
      />
      <div v-if="hasProfit || hasPosition" class="mb-3 grid grid-cols-1 gap-3" :class="{ 'xl:grid-cols-2': hasProfit && hasPosition }">
        <UiChartPanel
          v-if="hasProfit && dashboard.profit"
          data-testid="dashboard-profit-summary" title="Income & expenses" period="Fiscal year to date"
          :labels="['Income', 'Expenses', dashboard.nonprofit ? 'Change in net assets' : 'Net income']"
          :series="[{
            label: 'Year to date',
            cents: [dashboard.profit.ytd_income_cents, dashboard.profit.ytd_expense_cents, dashboard.profit.ytd_net_cents],
            color: ['#1D9E75', '#EF4444', dashboard.profit.ytd_net_cents < 0 ? '#EF4444' : '#2563EB'],
          }]"
          :currency="currency"
        />
        <UiChartPanel
          v-if="hasPosition"
          data-testid="dashboard-position" title="Cash, receivables & payables" period="As of today"
          :labels="position.map((item) => item.label)"
          :series="[{ label: 'As of today', cents: position.map((item) => item.cents), color: position.map((item) => item.color) }]"
          :currency="currency"
        />
      </div>

      <section class="ui-card p-5" data-testid="dashboard-recent">
        <h2 class="mb-3 font-medium">Recent transactions</h2>
        <UiEmptyState v-if="!dashboard.recent.length">{{ t('dashboardNoTransactions') }}</UiEmptyState>
        <ul v-else class="divide-y divide-border text-sm">
          <li v-for="row in dashboard.recent" :key="`${row.kind}-${row.id}`">
            <RouterLink :to="row.url" class="-mx-2 flex items-center gap-3 rounded-md px-2 py-2.5 transition-colors hover:bg-muted">
              <UiIcon :name="row.direction === 'in' ? 'arrow-down-left' : 'arrow-up-right'" class="size-3.5" :class="row.direction === 'in' ? 'text-emerald-600 dark:text-emerald-500' : 'text-muted-foreground'" />
              <span class="flex-1 truncate">{{ row.label }}</span>
              <span class="shrink-0 text-muted-foreground">{{ shortDate.format(new Date(row.date.slice(0, 10) + 'T00:00:00Z')) }}</span>
              <span class="w-20 shrink-0 text-right tabular-nums sm:w-24">{{ row.direction === 'out' ? '−' : '' }}{{ whole(row.cents) }}</span>
            </RouterLink>
          </li>
        </ul>
      </section>
      <footer class="mt-8 text-center text-xs text-muted-foreground">{{ t('appName') }}</footer>
    </template>
  </AppShell>
</template>
