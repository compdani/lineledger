<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { RouterLink, useRoute } from 'vue-router'
import { formatCents } from '@/accounting/api'
import { cachedMe } from '@/auth/session'
import type { CompanyMembership } from '@/auth/types'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import ReportDownloadMenu from '@/reports/ReportDownloadMenu.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import {
  reportGroupMessage,
  reportGroupsApi,
  type CombinedReportApi,
  type CombinedReport,
  type ReportGroup,
} from '@/reports/groups'
import type { ReportCell, ReportQuery, ReportTable } from '@/reports/staff'

const props = defineProps<{
  report: 'income-statement' | 'balance-sheet' | 'cash-flow' | 'trial-balance'
  api?: CombinedReportApi
  companies?: CompanyMembership[]
}>()
const api = props.api ?? reportGroupsApi
const route = useRoute()
const company = computed(() => String(route.params.company ?? ''))
const groupId = computed(() => String(route.params.group ?? ''))
const companyOptions = computed<CompanyMembership[]>(() => props.companies ?? cachedMe('staff')?.companies ?? [])

const group = ref<ReportGroup>()
const result = ref<CombinedReport>()
const displayedTables = computed(() => result.value?.tables.filter((table) => table.rows.length > 0 || table.key === 'summary') ?? [])
const loading = ref(true)
const busy = ref(false)
const error = ref('')
const fileError = ref('')
const status = ref('')
const byCompany = ref(false)
const start = ref('')
const end = ref('')
const asOf = ref('')

const periodQuery = computed<ReportQuery>(() => {
  if (props.report === 'balance-sheet' || props.report === 'trial-balance') {
    return asOf.value ? { as_of: asOf.value } : {}
  }
  const query: ReportQuery = {}
  if (start.value) query.start = start.value
  if (end.value) query.end = end.value
  return query
})

const sectionReport = computed(() => props.report !== 'trial-balance')
const rangeReport = computed(() => props.report === 'income-statement' || props.report === 'cash-flow')
const tableLabels: Record<string, string> = {
  income: 'Income',
  cogs: 'Cost of Goods Sold',
  expense: 'Expenses',
  assets: 'Assets',
  liabilities: 'Liabilities',
  equity: 'Equity',
  operating: 'Operating Activities',
  investing: 'Investing Activities',
  financing: 'Financing Activities',
  summary: 'Summary',
}
const metricLabels: Record<string, string> = {
  total_income: 'Total Income',
  total_cogs: 'Total Cost of Goods Sold',
  total_expense: 'Total Expenses',
  gross_profit: 'Gross Profit',
  net_income: 'Net Income',
  prior_total_income: 'Prior Income',
  prior_total_cogs: 'Prior Cost of Goods Sold',
  prior_total_expense: 'Prior Expenses',
  prior_gross_profit: 'Prior Gross Profit',
  prior_net_income: 'Prior Net Income',
  total_assets: 'Total Assets',
  total_liabilities: 'Total Liabilities',
  total_equity: 'Total Equity',
  net_income_ytd: 'Net Income (YTD)',
  retained_earnings_prior: 'Retained Earnings (prior years)',
  total_le: 'Total Liabilities and Equity',
  total_operating: 'Total Operating Activities',
  total_investing: 'Total Investing Activities',
  total_financing: 'Total Financing Activities',
  net_change: 'Net Change in Cash',
  cash_beginning: 'Cash at Beginning',
  cash_ending: 'Cash at End',
}

const nonprofitLabels: Record<string, string> = {
  gross_profit: 'Gross surplus',
  net_income: 'Excess (deficiency) of revenue over expenses',
  prior_gross_profit: 'Prior gross surplus',
  prior_net_income: 'Prior excess (deficiency) of revenue over expenses',
  total_equity: 'Total Net Assets',
  net_income_ytd: 'Excess (deficiency) of revenue over expenses',
  retained_earnings_prior: 'Net assets (prior years)',
  total_le: 'Total Liabilities & Net Assets',
}

const title = computed(() => {
  switch (props.report) {
    case 'income-statement': return 'Combined Income Statement'
    case 'balance-sheet': return 'Combined Balance Sheet'
    case 'cash-flow': return 'Combined Cash Flow Statement'
    default: return 'Combined Trial Balance'
  }
})

function columnLabel(key: string, label: string): string {
  if (key.startsWith('company_')) {
    const id = key.slice('company_'.length)
    return companyOptions.value.find((entry) => entry.id === id)?.name ?? label
  }
  if (key === 'total') return 'Combined'
  return label
}

function visibleColumns(table: ReportTable) {
  return table.columns.filter((column) => byCompany.value || !column.key.startsWith('company_'))
}

function tableTitle(table: ReportTable): string {
  if (result.value?.nonprofit && table.key === 'equity') return 'Net Assets'
  return table.label || tableLabels[table.key] || table.key.replace(/_/g, ' ')
}

function cellText(value: ReportCell | undefined, type?: string): string {
  if (value === null || value === undefined) return '—'
  if (type === 'cents' && typeof value === 'number') return formatCents(value)
  if (typeof value === 'boolean') return value ? 'Yes' : 'No'
  if (Array.isArray(value)) return value.join(', ')
  return String(value)
}

function rowLabel(table: ReportTable, value: ReportCell | undefined): string {
  if (typeof value !== 'string') return cellText(value)
  if (table.key === 'summary') {
    return (result.value?.nonprofit ? nonprofitLabels[value] : undefined) ?? metricLabels[value] ?? value.replace(/_/g, ' ')
  }
  return value
}

function isHighlightRow(table: ReportTable, value: ReportCell | undefined): boolean {
  return table.key === 'summary' && typeof value === 'string' && ['gross_profit', 'net_income', 'total_le', 'net_change', 'cash_ending'].includes(value)
}

function totalsFor(table: ReportTable, key: string): ReportCell | undefined {
  return table.totals?.[key]
}

async function run(): Promise<void> {
  const slug = company.value
  if (!slug || !groupId.value) return
  busy.value = true
  error.value = ''
  status.value = ''
  try {
    const response = await api.report(groupId.value, props.report, periodQuery.value)
    result.value = response
    if (!start.value && response.parameters.start) start.value = response.parameters.start
    if (!end.value && response.parameters.end) end.value = response.parameters.end
    if (!asOf.value && response.parameters.as_of) asOf.value = response.parameters.as_of
  } catch (err) {
    error.value = reportGroupMessage(err)
  } finally {
    loading.value = false
    busy.value = false
  }
}

async function load(signal: AbortSignal): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    group.value = await api.get(groupId.value, signal)
    if (signal.aborted) return
    await run()
  } catch (err) {
    if (!signal.aborted) {
      loading.value = false
      error.value = reportGroupMessage(err)
    }
  }
}

async function download(format: 'csv' | 'xlsx' | 'pdf'): Promise<void> {
  busy.value = true
  fileError.value = ''
  status.value = ''
  try {
    const file = await api.export(groupId.value, props.report, periodQuery.value, format)
    const url = URL.createObjectURL(file.blob)
    const anchor = document.createElement('a')
    anchor.href = url
    anchor.download = file.name
    anchor.click()
    window.setTimeout(() => URL.revokeObjectURL(url), 1000)
    status.value = `Downloaded ${file.name}.`
  } catch (err) {
    fileError.value = reportGroupMessage(err)
  } finally {
    busy.value = false
  }
}

watch([company, groupId], ([, id], _, onCleanup) => {
  if (!id) return
  const request = new AbortController()
  onCleanup(() => request.abort())
  void load(request.signal)
}, { immediate: true })
</script>

<template>
  <AppShell>
    <div class="flex flex-wrap items-end justify-between gap-4">
      <div>
        <h1 class="text-2xl font-semibold">{{ title }}</h1>
        <p class="mt-1 text-sm text-muted-foreground">
          {{ group?.name }} · {{ group?.currency_code }} ·
          <template v-if="props.report === 'balance-sheet' || props.report === 'trial-balance'">as of {{ asOf }}</template>
          <template v-else>{{ start }} to {{ end }}</template>
        </p>
      </div>
      <div class="flex flex-wrap items-end gap-2">
        <label v-if="rangeReport" class="grid gap-1 text-sm font-medium">
          Start
          <input v-model="start" type="date" class="ui-field max-w-[180px]" data-testid="combined-start" @change="run" />
        </label>
        <label v-if="rangeReport" class="grid gap-1 text-sm font-medium">
          End
          <input v-model="end" type="date" class="ui-field max-w-[180px]" data-testid="combined-end" @change="run" />
        </label>
        <label v-if="props.report === 'balance-sheet' || props.report === 'trial-balance'" class="grid gap-1 text-sm font-medium">
          As of
          <input v-model="asOf" type="date" class="ui-field max-w-[180px]" data-testid="combined-as-of" @change="run" />
        </label>
        <label v-if="props.report !== 'trial-balance'" class="flex items-center gap-2 pb-2 text-sm font-medium">
          <input v-model="byCompany" type="checkbox" data-testid="combined-by-company" />
          By company
        </label>
        <button type="button" :disabled="busy" class="ui-button ui-button-ghost" data-testid="combined-run" @click="run">
          Run
        </button>
        <RouterLink
          v-if="group?.can_edit && sectionReport"
          :to="`/${company}/report-groups/${groupId}/${props.report}/sections`"
          class="ui-button ui-button-ghost"
          data-testid="combined-sections-link"
        ><UiIcon name="cog" /> Sections</RouterLink>
        <ReportDownloadMenu id-prefix="combined" :busy="busy" include-pdf @download="download" />
      </div>
    </div>

    <nav class="mt-4 flex flex-wrap items-center gap-1 border-b border-border pb-3 text-sm" aria-label="Combined reports">
      <RouterLink v-for="entry in ['balance-sheet', 'income-statement', 'cash-flow', 'trial-balance']" :key="entry"
        :to="`/${company}/report-groups/${groupId}/${entry}`"
        class="ui-tab"
        :aria-current="entry === props.report ? 'page' : undefined">
        {{ entry === 'balance-sheet' ? 'Balance Sheet' : entry === 'income-statement' ? 'Income Statement' : entry === 'cash-flow' ? 'Cash Flow' : 'Trial Balance' }}
      </RouterLink>
      <RouterLink v-if="group?.can_edit" :to="{ name: 'report-groups-edit', params: { group: groupId } }"
        class="ui-button ui-button-ghost ui-button-sm ml-auto">
        <UiIcon name="pencil" /> Edit mapping
      </RouterLink>
    </nav>

    <Notice v-if="error" class="mt-4" kind="error" :message="error" />
    <Notice v-else-if="fileError" class="mt-4" kind="error" :message="fileError" />
    <Notice v-else-if="status" class="mt-4" kind="status" :message="status" />
    <p v-if="loading" class="mt-4 text-sm text-muted-foreground" role="status">Loading combined report…</p>

    <template v-else-if="result">
      <p v-if="result.currency_mismatches?.length" role="status"
        class="mt-4 rounded-md border border-warning bg-warning-bg px-4 py-3 text-sm text-warning-foreground" data-testid="combined-currency-warning">
        These companies use a currency other than {{ result.currency }}:
        {{ result.currency_mismatches.map((item) => `${item.company} (${item.currency})`).join(', ') }}.
      </p>
      <p v-if="result.tables.every((table) => table.rows.length === 0)" class="mt-6 text-sm text-muted-foreground" data-testid="combined-empty">
        No activity in this period.
      </p>
      <section v-for="table in displayedTables" :key="table.key" class="mt-6" :data-testid="`combined-table-${table.key}`">
        <h2 v-if="result.tables.length > 1 && table.key !== 'summary'" class="mb-2 text-lg font-semibold">{{ tableTitle(table) }}</h2>
        <div class="overflow-x-auto rounded-lg border border-border bg-card">
          <table class="ui-table min-w-full text-sm">
            <thead class="bg-muted text-left">
              <tr>
                <th v-for="column in visibleColumns(table)" :key="column.key" scope="col" class="whitespace-nowrap px-4 py-2 font-medium"
                  :class="{ 'text-right': column.type === 'cents' }">
                  {{ columnLabel(column.key, column.label) }}
                </th>
              </tr>
            </thead>
            <tbody class="divide-y divide-border">
              <tr v-for="(row, index) in table.rows" :key="index"
                :class="{ 'bg-muted font-semibold': isHighlightRow(table, row.values[visibleColumns(table)[0]?.key]) }"
                :data-testid="`combined-row-${table.key}-${index}`">
                <td v-for="(column, columnIndex) in visibleColumns(table)" :key="column.key" class="px-4 py-1.5"
                  :class="{
                    'whitespace-nowrap text-right font-mono tabular-nums': column.type === 'cents',
                    'text-muted-foreground': column.key.startsWith('company_'),
                    'pl-8': columnIndex === 0 && table.key !== 'summary',
                    'text-red-600': column.type === 'cents' && isHighlightRow(table, row.values[visibleColumns(table)[0]?.key]) && typeof row.values[column.key] === 'number' && Number(row.values[column.key]) < 0,
                  }">
                  <template v-if="columnIndex === 0">{{ rowLabel(table, row.values[column.key]) }}</template>
                  <template v-else>{{ cellText(row.values[column.key], column.type) }}</template>
                </td>
              </tr>
            </tbody>
            <tfoot v-if="visibleColumns(table).some((column) => totalsFor(table, column.key) !== undefined)" class="border-t border-border bg-muted font-medium">
              <tr>
                <td v-for="(column, index) in visibleColumns(table)" :key="column.key" class="whitespace-nowrap px-4 py-2"
                  :class="{ 'text-right font-mono tabular-nums': column.type === 'cents' }">
                  {{ totalsFor(table, column.key) !== undefined ? cellText(totalsFor(table, column.key), column.type) : index === 0 ? 'Total' : '' }}
                </td>
              </tr>
            </tfoot>
          </table>
        </div>
      </section>
      <p v-if="result.tables.some((table) => table.totals?.reconciles === false)" class="mt-4 rounded-md border border-destructive/40 bg-danger-bg px-4 py-3 text-sm text-destructive" data-testid="combined-reconcile-warning">
        The cash flow statement does not reconcile across every member company.
      </p>
    </template>
  </AppShell>
</template>
