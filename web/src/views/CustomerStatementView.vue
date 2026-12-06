<script setup lang="ts">
import UiDropdown from '@/components/ui/UiDropdown.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiModal from '@/components/ui/UiModal.vue'
import UiPageHeader from '@/components/ui/UiPageHeader.vue'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { formatCents } from '@/accounting/api'
import { clientFor } from '@/auth/clients'
import { cachedMe } from '@/auth/session'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import DocumentPrintButton from '@/components/DocumentPrintButton.vue'
import { createStaffReportApi, type ReportTable, type StaffReportApi } from '@/reports/staff'
import { ReportsApiError } from '@/reports/api'
import { invoiceSettingsApi, type InvoiceSettingsApi } from '@/companies/invoiceSettings'
import { contactsApi, type ContactRecord, type ContactsApi } from '@/contacts/api'
import { useCompanyInvoiceSettingsWrite } from '@/documents/useCompanyInvoiceSettingsWrite'
import type { EditLocksApi } from '@/editlock/api'

const props = defineProps<{
  api?: StaffReportApi
  contacts?: Pick<ContactsApi, 'getContact'>
  settings?: InvoiceSettingsApi
  locks?: EditLocksApi
}>()
const api = props.api ?? createStaffReportApi()
const settings = props.settings ?? invoiceSettingsApi
const contacts = props.contacts ?? contactsApi
const { t } = useI18n()
const route = useRoute()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const contactId = computed(() => Number(route.params.id))
const defaultWrite = useCompanyInvoiceSettingsWrite(slug, props.locks)
const canViewReport = computed(() => {
  const member = cachedMe('staff')?.companies.find((item) => item.slug === slug.value)
  return member?.sections?.includes('reports') && !member.disabled_sections?.includes('reports')
})

const presets = {
  custom: 'Custom',
  this_month: 'This Month',
  this_month_to_date: 'This Month-to-date',
  this_fiscal_quarter: 'This Fiscal Quarter',
  this_fiscal_quarter_to_date: 'This Fiscal Quarter-to-date',
  this_fiscal_year: 'This Fiscal Year',
  this_fiscal_year_to_date: 'This Fiscal Year-to-date',
  last_month: 'Last Month',
  last_fiscal_quarter: 'Last Fiscal Quarter',
  last_fiscal_year: 'Last Fiscal Year',
  last_fiscal_year_to_date: 'Last Fiscal Year-to-date',
  all: 'All',
}

function defaultPreset(kind: 'open' | 'activity'): keyof typeof presets {
  return kind === 'open' ? 'all' : 'this_fiscal_year_to_date'
}

const columnsOpen = ref(false)
const columnsTrigger = ref<HTMLButtonElement | null>(null)
const emailOpen = ref(false)
const type = ref<'open' | 'activity'>('open')
const preset = ref<keyof typeof presets>('all')
const start = ref('')
const end = ref('')
const dates = computed(() => {
  const query: Record<string, string> = { range: preset.value }
  if (preset.value === 'custom') {
    query.start = start.value
    query.end = end.value
  }
  return query
})
const tables = ref<ReportTable[]>([])
const aging = ref<ReportTable['totals']>()
const agingBuckets = [
  ['current', 'Current'], ['b1_30', '1–30 days'], ['b31_60', '31–60 days'],
  ['b61_90', '61–90 days'], ['b90_plus', '90+ days'], ['aging_total', 'Total due'],
] as const
const customer = ref<ContactRecord | null>(null)
const currency = ref('USD')
const loading = ref(false)
const loadError = ref('')
const statusText = ref('')
const errorText = ref('')
const sending = ref(false)
const toEmail = ref('')
const ccEmail = ref('')
const ccSelf = ref(false)
const message = ref(t('statementMessage'))

const registryDefaults: Record<string, string[]> = {
  'open-invoices': ['memo', 'due_date', 'original'],
  activity: ['type', 'memo'],
}
const savedColumns = ref(registryDefaults)
const columnOverrides = ref<Record<string, string[]>>({})
const statementKind = computed(() => type.value === 'open' ? 'open-invoices' : 'activity')
const columnsDiffer = computed(() => {
  const defaults = savedColumns.value[statementKind.value] ?? []
  return activeColumnKeys.value.length !== defaults.length || !activeColumnKeys.value.every((key) => defaults.includes(key))
})
const statementFor = computed(() => {
  const contact = customer.value
  if (!contact?.is_customer) return []
  const name = [contact.parent_name, contact.display_name].filter(Boolean).join(' : ')
  return [
    name, contact.billing_line1, contact.billing_line2,
    [contact.billing_city, contact.billing_region, contact.billing_postal_code].filter(Boolean).join(', '),
  ].filter(Boolean)
})
const periodStart = computed(() => type.value === 'open' && preset.value === 'all' ? '' : start.value)
const periodLabel = computed(() => periodStart.value ? `${dateLabel(periodStart.value)} – ${dateLabel(end.value)}` : `As of ${dateLabel(end.value)}`)
const previewTotals = computed(() => tables.value[0]?.totals ?? {})

const optionalColumns = computed(() =>
  statementColumnDefinitions.value
    .filter((column) => !column.fixed)
    .map((column) => ({ key: column.key, label: t(column.labelKey) })),
)

const activeColumnKeys = computed({
  get: () => columnOverrides.value[statementKind.value] ?? savedColumns.value[statementKind.value] ?? [],
  set: (keys: string[]) => {
    columnOverrides.value = { ...columnOverrides.value, [statementKind.value]: keys }
  },
})

type StatementColumnFormat = 'text' | 'date' | 'cents' | 'number'

interface StatementColumnDefinition {
  key: string
  reportKey: string
  labelKey: string
  format: StatementColumnFormat
  numeric: boolean
  fixed: boolean
}

// Laravel's StatementColumns registry. The preview and the PDF share the same
// keys, so this is also the order the PDF prints.
const statementColumnDefinitions = computed<StatementColumnDefinition[]>(() =>
  type.value === 'open'
    ? [
        { key: 'invoice_date', reportKey: 'invoice_date', labelKey: 'statementColumnDate', format: 'date', numeric: false, fixed: true },
        { key: 'invoice_no', reportKey: 'invoice_no', labelKey: 'statementColumnInvoiceNumber', format: 'text', numeric: false, fixed: true },
        { key: 'po', reportKey: 'customer_po', labelKey: 'statementColumnPo', format: 'text', numeric: false, fixed: false },
        { key: 'memo', reportKey: 'memo', labelKey: 'statementColumnMemo', format: 'text', numeric: false, fixed: false },
        { key: 'terms', reportKey: 'terms', labelKey: 'statementColumnTerms', format: 'text', numeric: false, fixed: false },
        { key: 'due_date', reportKey: 'due_date', labelKey: 'statementColumnDueDate', format: 'date', numeric: false, fixed: false },
        { key: 'days_past_due', reportKey: 'days_past_due', labelKey: 'statementColumnDaysPastDue', format: 'number', numeric: true, fixed: false },
        { key: 'original', reportKey: 'total', labelKey: 'statementColumnOriginal', format: 'cents', numeric: true, fixed: false },
        { key: 'paid', reportKey: 'paid', labelKey: 'statementColumnPaid', format: 'cents', numeric: true, fixed: false },
        { key: 'balance', reportKey: 'balance', labelKey: 'statementColumnBalance', format: 'cents', numeric: true, fixed: true },
      ]
    : [
        { key: 'date', reportKey: 'date', labelKey: 'statementColumnDate', format: 'date', numeric: false, fixed: true },
        { key: 'type', reportKey: 'type', labelKey: 'statementColumnType', format: 'text', numeric: false, fixed: false },
        { key: 'doc_no', reportKey: 'doc_no', labelKey: 'statementColumnDocument', format: 'text', numeric: false, fixed: true },
        { key: 'po', reportKey: 'customer_po', labelKey: 'statementColumnPo', format: 'text', numeric: false, fixed: false },
        { key: 'memo', reportKey: 'memo', labelKey: 'statementColumnMemo', format: 'text', numeric: false, fixed: false },
        { key: 'charges', reportKey: 'debit', labelKey: 'statementColumnCharges', format: 'cents', numeric: true, fixed: true },
        { key: 'payments', reportKey: 'credit', labelKey: 'statementColumnPayments', format: 'cents', numeric: true, fixed: true },
        { key: 'running', reportKey: 'running', labelKey: 'statementColumnBalance', format: 'cents', numeric: true, fixed: true },
      ],
)

const visibleStatementColumns = computed(() => {
  const chosen = new Set(activeColumnKeys.value)
  return statementColumnDefinitions.value
    .filter((column) => column.fixed || chosen.has(column.key))
    .map((column) => ({ ...column, label: t(column.labelKey) }))
})

const printPath = computed(
  () => {
    const query = new URLSearchParams({ ...dates.value, type: type.value })
    query.set('cols', activeColumnKeys.value.length ? activeColumnKeys.value.join(',') : 'none')
    return `customers/${contactId.value}/statement/print?` + query.toString()
  },
)
const downloadPath = computed(() => printPath.value.replace('/statement/print', '/statement/download'))

async function load(signal: AbortSignal): Promise<void> {
  loading.value = true
  loadError.value = ''
  errorText.value = ''
  try {
    const query: Record<string, string> = {
      ...dates.value,
      kind: 'ar',
      type: type.value === 'open' ? 'open-invoices' : 'activity',
    }
    const report = await api.statement(slug.value, contactId.value, query, signal)
    if (signal.aborted) return
    tables.value = report.tables
    aging.value = type.value === 'open' ? report.tables[0]?.totals : undefined
    currency.value = report.currency || 'USD'
    if (preset.value !== 'custom') {
      start.value = report.parameters?.start || (preset.value === 'all' ? '1970-01-01' : '')
      end.value = report.parameters?.end ?? ''
    }
    if (type.value === 'activity') {
      const open = await api.statement(slug.value, contactId.value, { ...query, type: 'open-invoices' }, signal).catch(() => null)
      if (!signal.aborted) aging.value = open?.tables[0]?.totals
    }
  } catch (err) {
    if (signal.aborted) return
    loadError.value =
      err instanceof ReportsApiError ? err.message : t('statementNoRows')
  } finally {
    if (!signal.aborted) loading.value = false
  }
}

async function saveDefaultColumns(): Promise<void> {
  if (!defaultWrite.canWrite.value || !columnsDiffer.value || defaultWrite.saving.value) return
  const company = slug.value
  const kind = statementKind.value
  const keys = optionalColumns.value.map((column) => column.key).filter((key) => activeColumnKeys.value.includes(key))
  errorText.value = ''
  statusText.value = ''
  try {
    const updated = await defaultWrite.save(async (lease) => {
      const current = await settings.forDocuments(company)
      return settings.update(company, { statement_columns: { ...current.statement_columns, [kind]: keys } }, lease)
    })
    if (slug.value !== company) return
    savedColumns.value = { ...registryDefaults, ...updated.statement_columns }
    const override = columnOverrides.value[kind]
    if (override?.length === keys.length && keys.every((key) => override.includes(key))) {
      delete columnOverrides.value[kind]
    }
    statusText.value = `These columns are now the default for ${kind === 'activity' ? 'account activity' : 'open invoice'} statements.`
  } catch (err) {
    if (slug.value === company) errorText.value = err instanceof Error ? err.message : 'Could not save the default columns.'
  }
}

function dateLabel(value: string): string {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) return value || '—'
  const [year, month, day] = value.split('-')
  return `${Number(month)}/${Number(day)}/${year}`
}

function moneyLabel(value: unknown): string {
  return new Intl.NumberFormat('en-US', { style: 'currency', currency: currency.value })
    .format(typeof value === 'number' ? value / 100 : 0)
}

async function send(): Promise<void> {
  sending.value = true
  errorText.value = ''
  statusText.value = ''
  try {
    const headers = new Headers({ Accept: 'application/json', 'Content-Type': 'application/json' })
    const token = clientFor('staff').authStore.token
    if (token) headers.set('Authorization', `Bearer ${token}`)
    const response = await fetch(
      `/api/lineledger/companies/${encodeURIComponent(slug.value)}/customers/${contactId.value}/statement/email`,
      {
        method: 'POST',
        headers,
        body: JSON.stringify({
          type: type.value,
          ...dates.value,
          cols: activeColumnKeys.value.join(',') || 'none',
          cc_self: ccSelf.value,
          to: toEmail.value.trim(),
          cc: ccEmail.value.trim(),
          message: message.value,
        }),
      },
    )
    if (!response.ok) {
      const payload = (await response.json().catch(() => null)) as { message?: string } | null
      throw new Error(payload?.message || t('statementNoRows'))
    }
    statusText.value = t('statementSent')
    emailOpen.value = false
  } catch (err) {
    errorText.value = err instanceof Error ? err.message : t('statementNoRows')
  } finally {
    sending.value = false
  }
}

function openEmail(): void {
  errorText.value = ''
  emailOpen.value = true
}

function closeColumns(): void {
  if (!columnsOpen.value) return
  columnsOpen.value = false
  columnsTrigger.value?.focus()
}

function cell(value: unknown): string {
  if (typeof value === 'number') return formatCents(value)
  if (value === null || value === undefined) return ''
  return String(value)
}

function cellFor(column: StatementColumnDefinition, value: unknown): string {
  if (column.format === 'cents') {
    return typeof value === 'number' ? formatCents(value) : ''
  }
  if (column.format === 'number') {
    return typeof value === 'number' ? String(Math.trunc(value)) : ''
  }
  if (column.format === 'date') {
    return value == null ? '' : dateLabel(String(value))
  }
  return cell(value)
}

function summaryLabel(values: Record<string, unknown>): string {
  const label = values.label
  return typeof label === 'string' && label ? label : ''
}

function statementTotal(totals: Record<string, unknown>): unknown {
  if (type.value === 'open') {
    return totals.total_due ?? totals.balance_forward ?? 0
  }
  return totals.closing ?? 0
}

function totalLabel(totals: Record<string, unknown>): string {
  const total = statementTotal(totals)
  if (typeof total === 'number' && total < 0) return t('statementCreditBalance')
  return type.value === 'open' ? t('statementTotalDue') : t('statementBalanceDue')
}

watch(type, (kind, previous) => {
  if (preset.value === defaultPreset(previous)) preset.value = defaultPreset(kind)
}, { flush: 'sync' })

watch(() => route.fullPath, () => {
  type.value = route.query.type === 'activity' ? 'activity' : 'open'
  const range = route.query.range
  preset.value = typeof range === 'string' && range !== 'custom' && Object.hasOwn(presets, range)
    ? range as keyof typeof presets
    : defaultPreset(type.value)
  if (typeof route.query.start === 'string' && typeof route.query.end === 'string') {
    start.value = route.query.start
    end.value = route.query.end
    if (typeof range !== 'string' || range === 'custom') preset.value = 'custom'
  }
}, { immediate: true })

watch([type, dates, slug, contactId], (_, __, onCleanup) => {
  const request = new AbortController()
  onCleanup(() => request.abort())
  void load(request.signal)
}, { immediate: true })

watch([slug, contactId], async ([company, id], _, onCleanup) => {
  let active = true
  onCleanup(() => { active = false })
  customer.value = null
  toEmail.value = ''
  const contact = await contacts.getContact(company, id).catch(() => null)
  if (active && contact?.is_customer) {
    customer.value = contact
    if (!emailOpen.value) toEmail.value = contact.email
  }
}, { immediate: true })

watch(slug, async (company, _, onCleanup) => {
  let active = true
  onCleanup(() => { active = false })
  savedColumns.value = registryDefaults
  columnOverrides.value = {}
  const defaults = await settings.forDocuments(company).catch(() => null)
  if (active && defaults?.statement_columns) savedColumns.value = { ...registryDefaults, ...defaults.statement_columns }
}, { immediate: true })
</script>

<template>
  <AppShell>
    <RouterLink :to="`/${slug}/customers`" class="mb-2 inline-flex items-center gap-1 text-sm text-muted-foreground hover:underline">
      <UiIcon name="chevron-left" /> Customers
    </RouterLink>
    <RouterLink v-if="canViewReport"
      :to="{ name: 'report-contact-statement', params: { company: slug, id: contactId }, query: { kind: 'ar', start, end } }"
      class="mb-2 ml-3 inline-flex items-center gap-1 text-sm text-muted-foreground hover:underline"
      data-testid="statement-back-to-report">
      AR statement
    </RouterLink>
    <UiPageHeader :title="t('statementTitle')" :description="statementFor.length ? `${statementFor[0]} · ${periodLabel}` : undefined">
      <div class="flex flex-wrap gap-2">
        <div @keydown.esc.stop="closeColumns">
        <UiDropdown :open="columnsOpen" @toggle="columnsOpen = !columnsOpen" @close="columnsOpen = false">
          <template #trigger="{ expanded }">
            <button ref="columnsTrigger" type="button" class="ui-button ui-button-ghost" data-testid="statement-columns-button"
              :aria-expanded="expanded" @click="columnsOpen = !columnsOpen"
            >
              <UiIcon name="table-cells" /> Columns <UiIcon name="chevron-down" />
            </button>
          </template>
          <div role="dialog" :aria-label="t('statementColumnsTitle')">
            <fieldset class="grid gap-1 p-2" data-testid="statement-column-picker">
              <legend class="sr-only">{{ t('statementColumnsTitle') }}</legend>
              <label v-for="column in optionalColumns" :key="column.key" class="flex items-center gap-2 text-sm">
                <input v-model="activeColumnKeys" type="checkbox" :value="column.key" :data-testid="`statement-column-${column.key}`" />
                {{ column.label }}
              </label>
            </fieldset>
          </div>
        </UiDropdown>
        </div>
        <button v-if="defaultWrite.canWrite.value && columnsDiffer" type="button" class="ui-button ui-button-ghost"
          data-testid="statement-save-default-columns" :disabled="defaultWrite.saving.value" @click="saveDefaultColumns">
          Save as default columns
        </button>
        <DocumentPrintButton :company="slug" :path="printPath" label="View PDF" data-testid="statement-print" />
        <DocumentPrintButton :company="slug" :path="downloadPath" label="Download" download data-testid="statement-download" />
        <button type="button" class="ui-button ui-button-primary" data-testid="statement-email-open" @click="openEmail">
          <UiIcon name="envelope" /> Email…
        </button>
      </div>
    </UiPageHeader>

    <div class="mt-4 space-y-3">
      <Notice v-if="loadError" kind="error" :message="loadError" />
      <Notice v-if="errorText" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />
    </div>

    <div class="mt-6 grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
      <label class="text-sm font-medium">
        {{ t('statementType') }}
        <select v-model="type" data-testid="statement-type" class="ui-field px-3 py-2">
          <option value="open">{{ t('statementTypeOpen') }}</option>
          <option value="activity">{{ t('statementTypeActivity') }}</option>
        </select>
      </label>
      <label class="text-sm font-medium">
        Date range
        <select v-model="preset" data-testid="statement-range" class="ui-field px-3 py-2">
          <option v-for="(label, key) in presets" :key="key" :value="key">{{ label }}</option>
        </select>
      </label>
      <label class="text-sm font-medium">
        {{ t('statementFrom') }}
        <input v-model="start" type="date" data-testid="statement-start" class="ui-field px-3 py-2" @input="preset = 'custom'" />
      </label>
      <label class="text-sm font-medium">
        {{ t('statementTo') }}
        <input v-model="end" type="date" data-testid="statement-end" @input="preset = 'custom'" class="ui-field px-3 py-2" />
      </label>
    </div>

    <p v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('statementLoading') }}</p>
    <div v-else class="mt-6 space-y-6">
      <div v-if="tables.length" class="grid gap-4 md:grid-cols-2">
        <section class="ui-card p-4" data-testid="statement-for">
          <h2 class="mb-1 text-xs uppercase tracking-wide text-muted-foreground">Statement for</h2>
          <p v-for="(line, index) in statementFor" :key="index" class="text-sm">{{ line }}</p>
        </section>
        <dl class="ui-card grid grid-cols-2 gap-x-4 gap-y-1 p-4 text-sm" data-testid="statement-meta">
          <dt class="text-muted-foreground">Statement date</dt>
          <dd class="text-right whitespace-nowrap">{{ dateLabel(end) }}</dd>
          <dt class="text-muted-foreground">{{ periodStart ? 'Period' : 'As of' }}</dt>
          <dd v-if="periodStart" class="text-right whitespace-nowrap" data-testid="statement-period">{{ periodLabel }}</dd>
          <dd v-else class="text-right whitespace-nowrap" data-testid="statement-as-of">{{ dateLabel(end) }}</dd>
          <dt class="font-semibold">{{ totalLabel(previewTotals) }}</dt>
          <dd class="text-right font-mono font-semibold whitespace-nowrap" data-testid="statement-total-due">{{ moneyLabel(statementTotal(previewTotals)) }}</dd>
        </dl>
      </div>
      <section v-for="table in tables" :key="table.key" class="ui-card overflow-x-auto">
        <table class="ui-table" data-testid="statement-preview">
          <thead class="bg-muted">
            <tr>
              <th
                v-for="column in visibleStatementColumns"
                :key="column.key"
                class="px-3 py-2"
                :class="column.numeric ? 'text-right' : 'text-left'"
                :data-testid="`statement-column-header-${column.key}`"
              >
                {{ column.label }}
              </th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="type === 'activity' && table.totals" class="bg-muted/50">
              <td :colspan="visibleStatementColumns.length - 1" class="px-3 py-2 italic text-muted-foreground">Opening balance</td>
              <td class="px-3 py-2 whitespace-nowrap text-right font-mono" data-testid="statement-opening">{{ cell(table.totals.opening) }}</td>
            </tr>
            <tr v-if="!table.rows.length">
              <td :colspan="visibleStatementColumns.length" class="px-3 py-6 text-center text-muted-foreground">
                {{ type === 'open' ? 'No open invoices — thank you, your account is up to date.' : 'No transactions in this period.' }}
              </td>
            </tr>
            <tr v-for="(row, index) in table.rows" :key="index" class="border-t border-border">
              <template v-if="summaryLabel(row.values)">
                <td :colspan="visibleStatementColumns.length - 1" class="px-3 py-2 italic text-muted-foreground">
                  {{ summaryLabel(row.values) }}
                </td>
                <td class="px-3 py-2 whitespace-nowrap text-right font-mono">
                  {{ cell(row.values.balance ?? row.values.total) }}
                </td>
              </template>
              <template v-else>
                <td
                  v-for="column in visibleStatementColumns"
                  :key="column.key"
                  class="px-3 py-2"
                  :class="column.numeric ? 'whitespace-nowrap text-right font-mono' : column.key === 'memo' ? 'text-muted-foreground' : 'whitespace-nowrap'"
                >
                  {{ cellFor(column, row.values[column.reportKey]) }}
                </td>
              </template>
            </tr>
          </tbody>
          <tfoot v-if="table.totals" class="bg-muted">
            <tr class="border-t border-border font-medium">
              <td :colspan="visibleStatementColumns.length - 1" class="px-3 py-2 text-right">
                {{ totalLabel(table.totals) }}
              </td>
              <td class="px-3 py-2 whitespace-nowrap text-right font-mono" data-testid="statement-total">
                {{ moneyLabel(statementTotal(table.totals)) }}
              </td>
            </tr>
          </tfoot>
        </table>
      </section>
      <section v-if="aging && 'current' in aging" class="ui-card overflow-x-auto">
        <table class="ui-table" aria-label="Aging" data-testid="statement-aging">
          <thead class="bg-muted">
            <tr><th v-for="[key, label] in agingBuckets" :key="key" scope="col" class="whitespace-nowrap text-right">{{ label }}</th></tr>
          </thead>
          <tbody>
            <tr>
              <td v-for="[key] in agingBuckets" :key="key" class="whitespace-nowrap text-right font-mono"
                :class="{ 'font-semibold': key === 'aging_total' }">
                {{ cell(aging[key]) }}
              </td>
            </tr>
          </tbody>
        </table>
      </section>
    </div>

    <UiModal v-if="emailOpen" :open="true" :label="t('statementEmail')" class="max-w-xl" @close="emailOpen = false">
    <form class="p-5 sm:p-6" data-testid="statement-email" @submit.prevent="send">
      <h2 class="text-lg font-semibold">{{ t('statementEmail') }}</h2>
      <p class="mt-1 text-sm text-muted-foreground">They get a one-click link to view their statement online, with the PDF attached exactly as previewed.</p>
      <Notice v-if="customer?.invoice_emails_enabled === false" kind="status"
        message="This customer has automated invoice emails turned off. Sending now will still reach them, and will not change that setting." />
      <Notice v-if="errorText" kind="error" :message="errorText" class="mt-3" />
      <div class="mt-4 grid gap-3 sm:grid-cols-2">
        <label class="text-sm font-medium">{{ t('statementToEmail') }}<input v-model="toEmail" type="email" multiple class="ui-field px-3 py-2" /></label>
        <label class="text-sm font-medium">{{ t('statementCcEmail') }}<input v-model="ccEmail" type="email" multiple class="ui-field px-3 py-2" /></label>
        <label class="flex items-center gap-2 text-sm sm:col-span-2"><input v-model="ccSelf" type="checkbox" data-testid="statement-cc-self" />CC my business email</label>
        <label class="text-sm font-medium sm:col-span-2">{{ t('statementMessage') }}<textarea v-model="message" rows="3" class="ui-field px-3 py-2" /></label>
      </div>
      <div class="mt-4 flex justify-end gap-2">
        <button type="button" class="ui-button ui-button-ghost" @click="emailOpen = false">Close</button>
        <button type="submit" class="ui-button ui-button-primary" :disabled="sending">{{ t('statementSend') }}</button>
      </div>
    </form>
    </UiModal>
  </AppShell>
</template>
