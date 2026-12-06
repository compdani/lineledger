<script setup lang="ts">
import UiAccountCombo from '@/components/ui/UiAccountCombo'
import UiContactCombo from '@/components/ui/UiContactCombo'
import { formReferenceOptions, formContactOptions, type FormContactOption } from '@/reference/api'
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import {
  accountingApi,
  formatCents,
  parseDecimalToCents,
  todayDateString,
  type AccountingApi,
  type AccountSummary,
} from '@/accounting/api'
import { companyBySlug } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import { contactsApi, listAllContacts, type ContactsApi } from '@/contacts/api'
import AppShell from '@/components/AppShell.vue'
import { useCompanyFeatures } from '@/companies/features'
import Notice from '@/components/Notice.vue'
import { useServerEditLock } from '@/editlock/useEditLock'
import type { EditLocksApi } from '@/editlock/api'
import {
  journalTemplatesApi,
  type JournalTemplatesApi,
  type JournalTemplateSummary,
} from '@/journalTemplates/api'
import {
  type ClassificationRow,
  type FundRow,
  type LocationRow,
  type ReferenceListsApi,
} from '@/reference/api'
import {
  recurringApi,
  RecurringApiError,
  type RecurringApi,
  type RecurringGeneratedJournal,
  type RecurringJournal,
  type RecurringJournalInput,
  type RecurrenceDayAnchor,
  type RecurrenceEndType,
  type RecurrenceFrequency,
} from '@/recurring/api'

const props = defineProps<{
  references?: Pick<ReferenceListsApi, 'get'>
  api?: RecurringApi
  accountsApi?: Pick<AccountingApi, 'listAllAccounts'>
  templatesApi?: Pick<JournalTemplatesApi, 'list' | 'get'>
  locks?: EditLocksApi
  journalApi?: Pick<AccountingApi, 'getJournal'>
  contacts?: Pick<ContactsApi, 'listContacts'>
}>()

const api = props.api ?? recurringApi
const accountsApi = props.accountsApi ?? accountingApi
const templatesApi = props.templatesApi ?? journalTemplatesApi
const references = props.references ?? formReferenceOptions('journal')
const journalApi = props.journalApi ?? accountingApi
const directory = props.contacts ?? contactsApi
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const companyFeatures = useCompanyFeatures(slug)
void companyFeatures.load()
const me = computed(() => cachedMe('staff'))
const company = computed(() => (me.value ? companyBySlug(me.value, slug.value) : undefined))

const lock = useServerEditLock({
  locks: props.locks,
  onError: (err) => {
    errorText.value = err instanceof Error ? err.message : t('recurringUnexpectedError')
  },
})

const classOptions = ref<ClassificationRow[]>([])
const locationOptions = ref<LocationRow[]>([])
const fundOptions = ref<FundRow[]>([])
const contactOptions = ref<FormContactOption[]>([])

async function loadContacts(): Promise<void> {
  if (contactOptions.value.length) return
  contactOptions.value = await (props.contacts ? listAllContacts(directory, slug.value, { active: true }) : formContactOptions(slug.value, 'journal'))
}

async function loadDimensions(): Promise<void> {
  const classes = await references.get<ClassificationRow>(slug.value, 'classifications')
  classOptions.value = classes.items.filter((row) => row.is_active)
  const locations = await references.get<LocationRow>(slug.value, 'locations')
  locationOptions.value = locations.items.filter((row) => row.is_active)
  const funds = await references.get<FundRow>(slug.value, 'funds')
  fundOptions.value = funds.items.filter((row) => row.is_active)
}

const mode = computed<'list' | 'create' | 'edit' | 'show'>(() => {
  if (route.name === 'recurring-journal-create') return 'create'
  if (route.name === 'recurring-journal-edit') return 'edit'
  if (route.name === 'recurring-journal-show') return 'show'
  return 'list'
})

const journals = ref<RecurringJournal[]>([])
const detail = ref<RecurringJournal | null>(null)
const generated = ref<RecurringGeneratedJournal[]>([])
const accounts = ref<AccountSummary[]>([])
const accountChoices = computed(() => [
  { value: 0, label: t('recurringJournalsSelectAccount') },
  ...accounts.value.map((account) => ({ value: account.id, label: `${account.code} — ${account.name}` })),
])

const templates = ref<JournalTemplateSummary[]>([])
const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const statusText = ref('')

interface LineState {
  key: number
  accountId: number
  contactId: number | null
  debit: string
  credit: string
  memo: string
  classId: number | null
  locationId: number | null
  fundId: number | null
}

const form = reactive({
  name: '',
  memo: '',
  frequency: 'monthly' as RecurrenceFrequency,
  startDate: todayDateString(),
  dayAnchor: 'day_of_month' as RecurrenceDayAnchor,
  dayOfMonth: 1,
  endType: 'never' as RecurrenceEndType,
  endDate: '',
  maxOccurrences: 1,
  templateId: 0,
  lines: [] as LineState[],
})

let lineKey = 1

function todayDay(): number {
  const day = Number(todayDateString().slice(8, 10))
  return Number.isFinite(day) && day > 0 ? day : 1
}

function emptyLine(): LineState {
  return { key: lineKey++, accountId: 0, contactId: null, debit: '', credit: '', memo: '', classId: null, locationId: null, fundId: null }
}

function resetForm(): void {
  form.name = ''
  form.memo = ''
  form.frequency = 'monthly'
  form.startDate = todayDateString()
  form.dayAnchor = 'day_of_month'
  form.dayOfMonth = todayDay()
  form.endType = 'never'
  form.endDate = ''
  form.maxOccurrences = 1
  form.templateId = 0
  form.lines = [emptyLine(), emptyLine()]
}

function fillForm(record: RecurringJournal): void {
  form.name = record.name
  form.memo = record.memo
  form.frequency = record.frequency
  form.startDate = record.start_date
  form.dayAnchor = record.day_anchor
  form.dayOfMonth = record.day_of_month || todayDay()
  form.endType = record.end_type
  form.endDate = record.end_date
  form.maxOccurrences = record.max_occurrences || 1
  form.templateId = 0
  form.lines = record.lines.length
    ? record.lines.map((line) => ({
        key: lineKey++,
        accountId: line.account_id,
        contactId: line.contact_id ?? null,
        debit: line.debit_cents > 0 ? decimal(line.debit_cents) : '',
        credit: line.credit_cents > 0 ? decimal(line.credit_cents) : '',
        memo: line.memo ?? '',
        classId: line.class_id ?? null,
        locationId: line.location_id ?? null,
        fundId: line.fund_id ?? null,
      }))
    : [emptyLine(), emptyLine()]
}

function decimal(cents: number): string {
  return (cents / 100).toFixed(2)
}

function describe(err: unknown): string {
  if (err instanceof RecurringApiError) {
    return err.message || t('recurringUnexpectedError')
  }
  if (err instanceof Error && err.message) {
    return err.message
  }
  return t('recurringUnexpectedError')
}

function frequencyLabel(frequency: RecurrenceFrequency): string {
  switch (frequency) {
    case 'weekly':
      return t('recurrenceWeekly')
    case 'quarterly':
      return t('recurrenceQuarterly')
    case 'semi_annual':
      return t('recurrenceSemiAnnual')
    case 'annual':
      return t('recurrenceAnnual')
    default:
      return t('recurrenceMonthly')
  }
}

const frequencyOptions: RecurrenceFrequency[] = [
  'weekly',
  'monthly',
  'quarterly',
  'semi_annual',
  'annual',
]

const dayAnchorOptions: RecurrenceDayAnchor[] = ['day_of_month', 'last_day', 'last_business_day']

function dayAnchorLabel(anchor: RecurrenceDayAnchor): string {
  switch (anchor) {
    case 'last_day':
      return t('recurrenceLastDay')
    case 'last_business_day':
      return t('recurrenceLastBusinessDay')
    default:
      return t('recurrenceDayOfMonth')
  }
}

const endTypeOptions: RecurrenceEndType[] = ['never', 'on_date', 'after_occurrences']

function endTypeLabel(endType: RecurrenceEndType): string {
  switch (endType) {
    case 'on_date':
      return t('recurrenceEndOnDate')
    case 'after_occurrences':
      return t('recurrenceEndAfterOccurrences')
    default:
      return t('recurrenceEndNever')
  }
}

function lineContactRole(line: LineState): 'customer' | 'vendor' | null {
  const subtype = accounts.value.find((account) => account.id === line.accountId)?.subtype
  if (subtype === 'accounts_receivable') return 'customer'
  if (subtype === 'accounts_payable') return 'vendor'
  return null
}

function lineContactOptions(line: LineState): FormContactOption[] {
  const role = lineContactRole(line)
  if (role === 'customer') return contactOptions.value.filter((contact) => contact.is_customer)
  if (role === 'vendor') return contactOptions.value.filter((contact) => contact.is_vendor)
  return []
}

function accountLabel(id: number): string {
  const account = accounts.value.find((row) => row.id === id)
  return account ? `${account.code} — ${account.name}` : `#${id}`
}

function statusLabel(record: RecurringJournal): string {
  if (record.paused_reason) return t('recurringJournalsNeedsAttention')
  if (!record.is_active) {
    return record.next_run_date ? t('recurringJournalsPaused') : t('recurringJournalsEnded')
  }
  return t('recurringJournalsActive')
}

function statusClass(record: RecurringJournal): string {
  if (record.paused_reason) return 'bg-destructive/10 text-destructive'
  if (!record.is_active) return 'bg-muted text-muted-foreground'
  return 'bg-emerald-500/10 text-emerald-700'
}

function generatedStatusLabel(status: RecurringGeneratedJournal['status']): string {
  switch (status) {
    case 'posted':
      return t('recurringGeneratedPosted')
    case 'voided':
      return t('journalStatusVoided')
    default:
      return t('recurringGeneratedDraft')
  }
}

const visibleJournals = computed(() => journals.value)
const listMeta = ref<{ page: number; per_page: number; total: number; total_pages: number } | null>(null)
const listPage = ref(
  typeof route.query.page === 'string' && Number.isInteger(Number(route.query.page)) && Number(route.query.page) > 0
    ? Number(route.query.page)
    : 1,
)

const totalDebits = computed(() =>
  form.lines.reduce((total, line) => total + (parseDecimalToCents(line.debit) ?? 0), 0),
)
const totalCredits = computed(() =>
  form.lines.reduce((total, line) => total + (parseDecimalToCents(line.credit) ?? 0), 0),
)
const difference = computed(() => totalDebits.value - totalCredits.value)

function changeJournalPage(page: number): void {
  listPage.value = Math.max(1, page)
  void router.replace({ query: listPage.value > 1 ? { page: String(listPage.value) } : {} })
  void loadList()
}

async function loadAccounts(): Promise<void> {
  if (accounts.value.length) return
  accounts.value = await accountsApi.listAllAccounts(slug.value)
}

async function loadTemplates(): Promise<void> {
  if (templates.value.length) return
  try {
    const response = await templatesApi.list(slug.value)
    templates.value = response.items.filter((template) => template.is_active)
  } catch {
    // Copying a template is optional.
  }
}

async function loadList(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    const response = await api.listJournals(slug.value, listPage.value)
    journals.value = response.items
    listMeta.value = response.meta ?? null
  } catch (err) {
    loadError.value = describe(err)
  } finally {
    loading.value = false
  }
}

async function loadGenerated(id: string): Promise<void> {
  generated.value = []
  try {
    const response = await api.listGeneratedJournal(slug.value, id)
    generated.value = response.items
  } catch (err) {
    errorText.value = describe(err)
  }
}

async function loadDetail(id: string): Promise<void> {
  loading.value = true
  loadError.value = ''
  detail.value = null
  try {
    const record = await api.getJournal(slug.value, id)
    detail.value = record
    if (mode.value === 'edit') {
      fillForm(record)
    }
    const claimed = await lock.begin(
      slug.value,
      'recurring_journal_entries',
      record.record_id || record.id,
    )
    if (!claimed) {
      errorText.value = lock.message.value || t('editLockExpired')
    }
    if (mode.value === 'show') {
      await loadGenerated(id)
    } else {
      generated.value = []
    }
  } catch (err) {
    loadError.value = describe(err)
  } finally {
    loading.value = false
  }
}

// Mirrors Laravel's memorize flow: the journal show page links here with
// ?from=<entry>, and the template copies the entry's memo, lines and the
// customer/vendor each AR/AP line carries.
async function prefillFromJournal(entryId: number): Promise<void> {
  try {
    const entry = await journalApi.getJournal(slug.value, entryId)
    form.name = entry.memo ? entry.memo.slice(0, 255) : ''
    form.memo = entry.memo
    form.lines = entry.lines.length
      ? entry.lines.map((line) => ({
          key: lineKey++,
          accountId: line.account_id,
          contactId: line.contact_id ?? null,
          debit: line.debit_cents > 0 ? decimal(line.debit_cents) : '',
          credit: line.credit_cents > 0 ? decimal(line.credit_cents) : '',
          memo: line.memo ?? '',
          classId: line.class_id ?? null,
          locationId: line.location_id ?? null,
          fundId: line.fund_id ?? null,
        }))
      : [emptyLine(), emptyLine()]
  } catch (err) {
    errorText.value = describe(err)
  }
}

async function copyTemplate(): Promise<void> {
  if (!form.templateId) return
  errorText.value = ''
  try {
    const template = await templatesApi.get(slug.value, form.templateId)
    if (!form.name.trim()) form.name = template.name
    if (!form.memo.trim()) form.memo = template.name
    form.lines = template.lines.length
      ? template.lines.map((line) => ({
          key: lineKey++,
          accountId: line.account_id,
          contactId: null,
          debit: line.debit_cents > 0 ? decimal(line.debit_cents) : '',
          credit: line.credit_cents > 0 ? decimal(line.credit_cents) : '',
          memo: line.memo ?? '',
          classId: line.class_id ?? null,
          locationId: line.location_id ?? null,
          fundId: line.fund_id ?? null,
        }))
      : [emptyLine(), emptyLine()]
  } catch (err) {
    errorText.value = describe(err)
  }
}

function addLine(): void {
  form.lines.push(emptyLine())
}

function removeLine(index: number): void {
  if (form.lines.length <= 1) return
  form.lines.splice(index, 1)
}

function validate(): string {
  if (!form.name.trim() || form.name.trim().length > 255) {
    return t('recurringJournalsNameRequired')
  }
  if (!/^\d{4}-\d{2}-\d{2}$/.test(form.startDate)) {
    return t('recurringStartDateRequired')
  }
  if (form.frequency !== 'weekly' && form.dayAnchor === 'day_of_month') {
    if (!Number.isInteger(form.dayOfMonth) || form.dayOfMonth < 1 || form.dayOfMonth > 31) {
      return t('recurringDayOfMonthInvalid')
    }
  }
  if (form.endType === 'on_date') {
    if (!/^\d{4}-\d{2}-\d{2}$/.test(form.endDate) || form.endDate < form.startDate) {
      return t('recurringEndDateInvalid')
    }
  }
  if (form.endType === 'after_occurrences') {
    if (!Number.isInteger(form.maxOccurrences) || form.maxOccurrences < 1) {
      return t('recurringMaxOccurrencesInvalid')
    }
  }

  let amountLines = 0
  for (const line of form.lines) {
    const debit = line.debit.trim() ? parseDecimalToCents(line.debit) : 0
    const credit = line.credit.trim() ? parseDecimalToCents(line.credit) : 0
    if (debit === null || credit === null || debit < 0 || credit < 0) {
      return t('recurringJournalsAmountInvalid')
    }
    if (debit > 0 && credit > 0) {
      return t('recurringJournalsOneSide')
    }
    if (debit > 0 || credit > 0) {
      amountLines += 1
      if (!line.accountId) return t('recurringJournalsLineAccountRequired')
      if (lineContactRole(line) && !line.contactId) {
        return t('recurringJournalsLineContactRequired')
      }
    }
  }
  if (amountLines < 2) {
    return t('recurringJournalsLinesMin')
  }
  if (totalDebits.value !== totalCredits.value || totalDebits.value === 0) {
    return t('recurringJournalsLinesBalanced')
  }
  return ''
}

function buildPayload(extra: Partial<RecurringJournalInput> = {}): RecurringJournalInput {
  return {
    name: form.name.trim(),
    memo: form.memo.trim(),
    frequency: form.frequency,
    day_anchor: form.frequency === 'weekly' ? 'day_of_month' : form.dayAnchor,
    day_of_month:
      form.frequency !== 'weekly' && form.dayAnchor === 'day_of_month' ? form.dayOfMonth : 0,
    start_date: form.startDate,
    end_type: form.endType,
    end_date: form.endType === 'on_date' ? form.endDate : '',
    max_occurrences: form.endType === 'after_occurrences' ? form.maxOccurrences : 0,
    lines: form.lines.map((line) => ({
      account_id: line.accountId,
      debit_cents: parseDecimalToCents(line.debit) ?? 0,
      credit_cents: parseDecimalToCents(line.credit) ?? 0,
      memo: line.memo.trim(),
      ...(lineContactRole(line) && line.contactId ? { contact_id: line.contactId } : {}),
      ...(line.classId ? { class_id: line.classId } : {}),
      ...(line.locationId ? { location_id: line.locationId } : {}),
      ...(line.fundId ? { fund_id: line.fundId } : {}),
    })),
    ...extra,
  }
}

async function save(): Promise<void> {
  if (loading.value || loadError.value) return
  errorText.value = ''
  statusText.value = ''
  const message = validate()
  if (message) {
    errorText.value = message
    return
  }
  busy.value = true
  try {
    if (mode.value === 'edit' && detail.value) {
      detail.value = await api.updateJournal(
        slug.value,
        detail.value.id,
        {
          ...buildPayload(),
          expected_updated: detail.value.updated,
        },
        lock.credentials.value,
      )
      statusText.value = t('recurringJournalsSaved')
      await router.push({
        name: 'recurring-journal-show',
        params: { company: slug.value, id: detail.value.id },
      })
    } else {
      const created = await api.createJournal(slug.value, buildPayload())
      statusText.value = t('recurringJournalsSaved')
      await router.push({
        name: 'recurring-journal-show',
        params: { company: slug.value, id: created.id },
      })
    }
  } catch (err) {
    errorText.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function setActive(active: boolean): Promise<void> {
  const record = detail.value
  if (!record || busy.value) return
  busy.value = true
  errorText.value = ''
  statusText.value = ''
  try {
    const updated = active
      ? await api.resumeJournal(slug.value, record.id, lock.credentials.value)
      : await api.pauseJournal(slug.value, record.id, lock.credentials.value)
    detail.value = updated
    statusText.value = active ? t('recurringJournalsResumedToast') : t('recurringJournalsPausedToast')
  } catch (err) {
    errorText.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function generateNow(): Promise<void> {
  const record = detail.value
  if (!record || busy.value) return
  busy.value = true
  errorText.value = ''
  statusText.value = ''
  try {
    const result = await api.generateJournal(slug.value, record.id, lock.credentials.value)
    detail.value = result.schedule as RecurringJournal
    await loadGenerated(record.id)
    statusText.value = t('recurringJournalsGeneratedToast', {
      number: result.generated.id,
    })
  } catch (err) {
    errorText.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function remove(record: RecurringJournal): Promise<void> {
  if (!globalThis.confirm?.(t('recurringJournalsDeleteConfirm'))) {
    return
  }
  busy.value = true
  errorText.value = ''
  try {
    await api.removeJournal(slug.value, record.id, lock.credentials.value)
    statusText.value = t('recurringJournalsDeleted')
    await router.push({ name: 'recurring-journal', params: { company: slug.value } })
  } catch (err) {
    errorText.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function openShow(record: RecurringJournal): Promise<void> {
  await router.push({
    name: 'recurring-journal-show',
    params: { company: slug.value, id: record.id },
  })
}

async function openCreate(): Promise<void> {
  await router.push({ name: 'recurring-journal-create', params: { company: slug.value } })
}

async function openEdit(record: RecurringJournal): Promise<void> {
  await router.push({
    name: 'recurring-journal-edit',
    params: { company: slug.value, id: record.id },
  })
}

async function cancel(): Promise<void> {
  await router.push({ name: 'recurring-journal', params: { company: slug.value } })
}

async function syncFromRoute(): Promise<void> {
  await lock.release()
  errorText.value = ''
  statusText.value = ''
  loadError.value = ''
  generated.value = []
  if (mode.value === 'create' || mode.value === 'edit') {
    loading.value = true
    try {
      await Promise.all([loadAccounts(), loadTemplates(), loadContacts(), loadDimensions()])
    } catch (err) {
      loadError.value = describe(err)
      loading.value = false
      return
    }
  }
  if (mode.value === 'create') {
    resetForm()
    detail.value = null
    loading.value = false
    const from = Number(route.query.from ?? 0)
    if (Number.isSafeInteger(from) && from > 0) {
      await prefillFromJournal(from)
    }
    return
  }
  if (mode.value === 'edit' || mode.value === 'show') {
    const id = typeof route.params.id === 'string' ? route.params.id : ''
    if (!id) {
      loadError.value = t('recurringUnexpectedError')
      loading.value = false
      return
    }
    try {
      await Promise.all([loadAccounts(), loadContacts()])
      await loadDetail(id)
    } catch (err) {
      loadError.value = describe(err)
      loading.value = false
    }
    return
  }
  detail.value = null
  await loadList()
}

watch(
  [() => route.name, () => route.params.company, () => route.params.id],
  () => {
    void syncFromRoute()
  },
  { immediate: true },
)
</script>

<template>
  <AppShell>
    <div class="flex flex-wrap items-start justify-between gap-4">
      <div>
        <p v-if="company" class="text-sm text-muted-foreground">{{ company.name }}</p>
        <h1 class="mt-1 text-2xl leading-tight font-semibold tracking-tight">{{ mode === 'show' ? (detail?.name || t('recurringJournalsUntitled')) : t(mode === 'edit' ? 'recurringJournalsEditTitle' : mode === 'create' ? 'recurringJournalsNewTitle' : 'recurringJournalsTitle') }}</h1>
        <p v-if="mode === 'list'" class="mt-2 max-w-2xl text-sm text-muted-foreground">
          {{ t('recurringJournalsIntro') }}
        </p>
      </div>
      <button
        v-if="mode === 'list'"
        type="button"
        class="ui-button ui-button-primary"
        data-testid="new-recurring-journal"
        @click="openCreate"
      >
        {{ t('recurringJournalsNew') }}
      </button>
    </div>

    <div class="mt-4 space-y-3">
      <Notice v-if="loadError" kind="error" :message="loadError" />
      <Notice v-if="errorText" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />
      <Notice
        v-if="(lock.blocked.value || lock.state.value === 'lost') && lock.message.value"
        kind="error"
        :message="lock.message.value"
      />
    </div>

    <p v-if="loading" class="mt-6 text-sm text-muted-foreground">
      {{ t('recurringJournalsLoading') }}
    </p>

    <template v-else-if="mode === 'list'">
      <p
        v-if="!journals.length"
        class="mt-6 rounded-lg border border-border bg-card px-4 py-6 text-sm text-muted-foreground"
        data-testid="recurring-journals-empty"
      >
        {{ t('recurringJournalsEmpty') }}
      </p>
      <div v-if="visibleJournals.length" class="mt-4 space-y-3 lg:hidden">
        <button
          v-for="journal in visibleJournals"
          :key="journal.id"
          type="button"
          class="ui-card block w-full p-4 text-left hover:bg-muted"
          @click="openShow(journal)"
        >
          <span class="flex items-start justify-between gap-3">
            <span class="font-semibold wrap-anywhere">{{ journal.name || t('recurringJournalsUntitled') }}</span>
            <span class="rounded-md px-2 py-0.5 text-xs" :class="statusClass(journal)">{{ statusLabel(journal) }}</span>
          </span>
          <span class="mt-1 block text-sm text-muted-foreground">{{ frequencyLabel(journal.frequency) }}</span>
          <span class="mt-3 block text-xs text-muted-foreground">{{ t('recurringJournalsNextRun') }} · {{ journal.next_run_date || '—' }}</span>
        </button>
      </div>
      <div v-if="visibleJournals.length" class="ui-card mt-6 hidden min-w-0 overflow-x-auto bg-card lg:block">
        <table class="ui-table" data-testid="recurring-journals-table">
          <thead class="border-b border-border bg-muted/40">
            <tr>
              <th class="px-3 py-2 font-medium">{{ t('recurringJournalsName') }}</th>
              <th class="px-3 py-2 font-medium">{{ t('recurringJournalsFrequency') }}</th>
              <th class="px-3 py-2 font-medium">{{ t('recurringJournalsNextRun') }}</th>
              <th class="px-3 py-2 text-right font-medium">{{ t('recurringJournalsGenerated') }}</th>
              <th class="px-3 py-2 font-medium">{{ t('recurringJournalsStatus') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="journal in visibleJournals"
              :key="journal.id"
              class="border-t border-border"
              data-testid="recurring-journal-row"
            >
              <td class="px-3 py-2 font-medium wrap-anywhere">
                <button type="button" class="underline" @click="openShow(journal)">
                  {{ journal.name || t('recurringJournalsUntitled') }}
                </button>
              </td>
              <td class="px-3 py-2 wrap-anywhere">{{ frequencyLabel(journal.frequency) }}</td>
              <td class="px-3 py-2 whitespace-nowrap">{{ journal.next_run_date || '—' }}</td>
              <td class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ journal.occurrences_generated }}</td>
              <td class="px-3 py-2 wrap-anywhere">
                <span class="rounded-full px-2 py-0.5 text-xs" :class="statusClass(journal)">
                  {{ statusLabel(journal) }}
                </span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div v-if="listMeta && listMeta.total_pages > 1" class="mt-4 flex items-center justify-between gap-3 text-sm" data-testid="recurring-journals-pagination">
        <button type="button" class="ui-button ui-button-outline" :disabled="listMeta.page <= 1 || loading" data-testid="recurring-journals-previous" @click="changeJournalPage(listMeta.page - 1)">{{ t('recurringJournalsPrevious') }}</button>
        <span class="text-muted-foreground">{{ t('recurringJournalsPageOf', { page: listMeta.page, pages: listMeta.total_pages }) }}</span>
        <button type="button" class="ui-button ui-button-outline" :disabled="listMeta.page >= listMeta.total_pages || loading" data-testid="recurring-journals-next" @click="changeJournalPage(listMeta.page + 1)">{{ t('recurringJournalsNext') }}</button>
      </div>
    </template>

    <section
      v-else-if="mode === 'create' || mode === 'edit'"
      class="ui-card mt-6 bg-card p-5"
    >
      <form data-testid="recurring-journal-form" @submit.prevent="save">

        <div class="mt-4 grid gap-4 sm:grid-cols-2">
          <label class="text-sm font-medium">
            {{ t('recurringJournalsScheduleName') }}
            <input
              v-model="form.name"
              data-testid="recurring-journal-name"
              class="ui-field mt-1 px-3 py-2"
              type="text"
              autocomplete="off"
              :placeholder="t('recurringJournalsNamePlaceholder')"
            />
          </label>
          <label class="text-sm font-medium">
            {{ t('recurringJournalsMemo') }}
            <input
              v-model="form.memo"
              data-testid="recurring-journal-memo"
              class="ui-field mt-1 px-3 py-2"
              type="text"
            />
            <span class="mt-1 block text-xs font-normal text-muted-foreground">
              {{ t('recurringJournalsMemoHelp') }}
            </span>
          </label>
          <label v-if="mode === 'create'" class="text-sm font-medium sm:col-span-2">
            {{ t('recurringJournalsCopyTemplate') }}
            <select
              v-model.number="form.templateId"
              data-testid="recurring-journal-template"
              class="ui-field mt-1 px-3 py-2"
              @change="copyTemplate"
            >
              <option :value="0">{{ t('recurringJournalsNoTemplate') }}</option>
              <option v-for="template in templates" :key="template.id" :value="template.id">
                {{ template.name }}
              </option>
            </select>
          </label>
        </div>

        <h3 class="mt-6 text-sm font-semibold uppercase tracking-wide text-muted-foreground">
          {{ t('recurringJournalsSchedule') }}
        </h3>
        <div class="mt-3 grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
          <label class="text-sm font-medium">
            {{ t('recurringJournalsFrequency') }}
            <select
              v-model="form.frequency"
              data-testid="recurring-frequency"
              class="ui-field mt-1 px-3 py-2"
            >
              <option v-for="option in frequencyOptions" :key="option" :value="option">
                {{ frequencyLabel(option) }}
              </option>
            </select>
          </label>
          <label class="text-sm font-medium">
            {{ t('recurringStartDate') }}
            <input
              v-model="form.startDate"
              data-testid="recurring-start-date"
              class="ui-field mt-1 px-3 py-2"
              type="date"
            />
          </label>
          <label v-if="form.frequency !== 'weekly'" class="text-sm font-medium">
            {{ t('recurringJournalsRunsOn') }}
            <select
              v-model="form.dayAnchor"
              data-testid="recurring-day-anchor"
              class="ui-field mt-1 px-3 py-2"
            >
              <option v-for="option in dayAnchorOptions" :key="option" :value="option">
                {{ dayAnchorLabel(option) }}
              </option>
            </select>
          </label>
          <label
            v-if="form.frequency !== 'weekly' && form.dayAnchor === 'day_of_month'"
            class="text-sm font-medium"
          >
            {{ t('recurringJournalsDayOfMonth') }}
            <input
              v-model.number="form.dayOfMonth"
              data-testid="recurring-day-of-month"
              class="ui-field mt-1 px-3 py-2"
              type="number"
              min="1"
              max="31"
            />
          </label>
        </div>

        <div class="mt-4 grid gap-4 sm:grid-cols-3">
          <label class="text-sm font-medium">
            {{ t('recurringJournalsEnds') }}
            <select
              v-model="form.endType"
              data-testid="recurring-end-type"
              class="ui-field mt-1 px-3 py-2"
            >
              <option v-for="option in endTypeOptions" :key="option" :value="option">
                {{ endTypeLabel(option) }}
              </option>
            </select>
          </label>
          <label v-if="form.endType === 'on_date'" class="text-sm font-medium">
            {{ t('recurringJournalsEndDate') }}
            <input
              v-model="form.endDate"
              data-testid="recurring-end-date"
              class="ui-field mt-1 px-3 py-2"
              type="date"
            />
          </label>
          <label v-if="form.endType === 'after_occurrences'" class="text-sm font-medium">
            {{ t('recurringJournalsMaxOccurrences') }}
            <input
              v-model.number="form.maxOccurrences"
              data-testid="recurring-max-occurrences"
              class="ui-field mt-1 px-3 py-2"
              type="number"
              min="1"
            />
          </label>
        </div>

        <h3 class="mt-6 text-sm font-semibold uppercase tracking-wide text-muted-foreground">
          {{ t('recurringJournalsTemplateLines') }}
        </h3>
        <div class="ui-card mt-3 overflow-x-auto min-w-0">
          <table class="ui-table table-fixed min-w-[32rem]" data-testid="recurring-journal-lines">
            <thead class="bg-muted/40">
              <tr>
                <th class="w-[27%] px-3 py-2 text-left font-medium">{{ t('recurringJournalsAccount') }}</th>
                <th class="w-24 px-3 py-2 text-right font-medium">{{ t('recurringJournalsDebit') }}</th>
                <th class="w-24 px-3 py-2 text-right font-medium">{{ t('recurringJournalsCredit') }}</th>
                <th class="px-3 py-2 text-left font-medium">{{ t('recurringJournalsLineMemo') }}</th>
                <th class="w-12 px-3 py-2"></th>
              </tr>
            </thead>
            <tbody>
              <template v-for="(line, index) in form.lines" :key="line.key">
                <tr
                  class="align-top border-t border-border"
                  data-testid="recurring-journal-line"
                >
                  <td class="px-3 py-2 wrap-anywhere">
                    <UiAccountCombo
                      v-model="line.accountId"
                      :options="accountChoices"
                      :placeholder="t('recurringJournalsSelectAccount')"
                      :aria-label="t('recurringJournalsSelectAccount')"
                      :data-testid="`recurring-journal-account-${index}`"
                    />
                    <UiContactCombo
                      v-if="lineContactRole(line)"
                      v-model="line.contactId"
                      :options="lineContactOptions(line).map((contact) => ({ value: contact.id, label: contact.display_name }))"
                      :placeholder="t('journalLineContactNone')"
                      :aria-label="t('journalLineContact')"
                      :data-testid="`recurring-journal-contact-${index}`"
                      clearable
                    />
                  </td>
                  <td class="px-3 py-2 wrap-anywhere">
                    <input
                      v-model="line.debit"
                      class="ui-field px-2 py-1 text-right font-mono"
                      type="text"
                      inputmode="decimal"
                      placeholder="0.00"
                      :data-testid="`recurring-journal-debit-${index}`"
                    />
                  </td>
                  <td class="px-3 py-2 wrap-anywhere">
                    <input
                      v-model="line.credit"
                      class="ui-field px-2 py-1 text-right font-mono"
                      type="text"
                      inputmode="decimal"
                      placeholder="0.00"
                      :data-testid="`recurring-journal-credit-${index}`"
                    />
                  </td>
                  <td class="px-3 py-2 wrap-anywhere">
                    <input
                      v-model="line.memo"
                      class="ui-field px-2 py-1"
                      type="text"
                      :data-testid="`recurring-journal-line-memo-${index}`"
                    />
                  </td>
                  <td class="px-3 py-2 text-right whitespace-nowrap tabular-nums">
                    <button
                      type="button"
                      class="ui-button ui-button-outline ui-button-sm text-xs"
                      :disabled="form.lines.length <= 1"
                      :data-testid="`recurring-journal-remove-${index}`"
                      @click="removeLine(index)"
                    >
                      {{ t('recurringJournalsRemoveLine') }}
                    </button>
                  </td>
                </tr>
                <tr v-if="companyFeatures.enabled('features_classes') || companyFeatures.enabled('features_locations') || companyFeatures.enabled('features_funds') || line.fundId">
                  <td colspan="5" class="px-3 pb-3">
                    <div class="grid gap-2 sm:grid-cols-3">
                      <select v-if="companyFeatures.enabled('features_classes')" v-model.number="line.classId" :aria-label="t('documentLineClass')" class="ui-field px-2 py-1 text-sm" :data-testid="`recurring-journal-class-${index}`">
                        <option :value="null">{{ t('documentLineClass') + ': ' + t('documentLineNone') }}</option>
                        <option v-for="option in classOptions" :key="option.id" :value="option.id">{{ option.name }}</option>
                      </select>
                      <select v-if="companyFeatures.enabled('features_locations')" v-model.number="line.locationId" :aria-label="t('documentLineLocation')" class="ui-field px-2 py-1 text-sm" :data-testid="`recurring-journal-location-${index}`">
                        <option :value="null">{{ t('documentLineLocation') + ': ' + t('documentLineNone') }}</option>
                        <option v-for="option in locationOptions" :key="option.id" :value="option.id">{{ option.name }}</option>
                      </select>
                      <select v-if="companyFeatures.enabled('features_funds') || line.fundId" v-model.number="line.fundId" :aria-label="t('documentLineFund')" class="ui-field px-2 py-1 text-sm" :data-testid="`recurring-journal-fund-${index}`">
                        <option :value="null">{{ t('documentLineFund') + ': ' + t('documentLineNone') }}</option>
                        <option v-for="option in fundOptions" :key="option.id" :value="option.id">{{ option.name }}</option>
                      </select>
                    </div>
                  </td>
                </tr>
              </template>
            </tbody>
            <tfoot class="border-t border-border bg-muted/30">
              <tr>
                <td class="px-3 py-2 font-medium wrap-anywhere">{{ t('recurringJournalsTotals') }}</td>
                <td class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums" data-testid="recurring-journal-total-debits">
                  {{ formatCents(totalDebits) }}
                </td>
                <td class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums" data-testid="recurring-journal-total-credits">
                  {{ formatCents(totalCredits) }}
                </td>
                <td class="px-3 py-2 text-sm text-muted-foreground wrap-anywhere" data-testid="recurring-journal-balance">
                  {{
                    difference === 0 && totalDebits > 0
                      ? t('recurringJournalsBalanced')
                      : difference !== 0
                        ? t('recurringJournalsOffBy', { amount: formatCents(Math.abs(difference)) })
                        : t('recurringJournalsEnterAmounts')
                  }}
                </td>
                <td></td>
              </tr>
            </tfoot>
          </table>
        </div>

        <div class="mt-4 flex flex-wrap items-center justify-between gap-2">
          <button
            type="button"
            class="ui-button ui-button-outline h-9"
            data-testid="recurring-journal-add-line"
            @click="addLine"
          >
            {{ t('recurringJournalsAddLine') }}
          </button>
          <div class="flex gap-2">
            <button
              type="button"
              class="ui-button ui-button-outline h-9"
              data-testid="recurring-journal-cancel"
              @click="cancel"
            >
              {{ t('recurringJournalsCancel') }}
            </button>
            <button
              type="submit"
              class="ui-button ui-button-primary h-9"
              data-testid="recurring-journal-save"
              :disabled="busy"
            >
              {{ t('recurringJournalsSave') }}
            </button>
          </div>
        </div>
      </form>
    </section>

    <section v-else-if="mode === 'show' && detail" class="mt-6">
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 class="text-xl font-semibold">
            {{ detail.name || t('recurringJournalsUntitled') }}
          </h2>
          <p class="mt-1 text-sm text-muted-foreground">
            {{ t('recurringJournalsShowTitle') }}{{ detail.memo ? ` — ${detail.memo}` : '' }}
          </p>
        </div>
        <div class="flex flex-wrap gap-2">
          <button
            type="button"
            class="ui-button ui-button-outline h-9"
            data-testid="recurring-journal-edit"
            @click="openEdit(detail)"
          >
            {{ t('recurringJournalsEdit') }}
          </button>
          <button
            v-if="detail.is_active"
            type="button"
            class="ui-button ui-button-outline h-9"
            data-testid="recurring-journal-generate"
            :disabled="busy || lock.blocked.value"
            @click="generateNow"
          >
            {{ t('recurringJournalsGenerateNow') }}
          </button>
          <button
            v-if="detail.is_active"
            type="button"
            class="ui-button ui-button-outline h-9"
            data-testid="recurring-journal-pause"
            :disabled="busy"
            @click="setActive(false)"
          >
            {{ t('recurringJournalsPause') }}
          </button>
          <button
            v-else-if="detail.next_run_date"
            type="button"
            class="ui-button ui-button-outline h-9"
            data-testid="recurring-journal-resume"
            :disabled="busy"
            @click="setActive(true)"
          >
            {{ t('recurringJournalsResume') }}
          </button>
          <button
            type="button"
            class="inline-flex h-9 items-center rounded-md border border-destructive px-3 text-sm text-destructive"
            data-testid="recurring-journal-delete"
            :disabled="busy"
            @click="remove(detail)"
          >
            {{ t('recurringJournalsDelete') }}
          </button>
        </div>
      </div>

      <p
        v-if="detail.paused_reason"
        class="mt-4 rounded-lg border border-amber-500/40 bg-amber-500/10 px-4 py-3 text-sm"
        data-testid="recurring-journal-paused-reason"
      >
        {{ t('recurringJournalsPausedReason') }}: {{ detail.paused_reason }}
      </p>

      <dl class="mt-6 grid grid-cols-2 gap-4 md:grid-cols-4">
        <div>
          <dt class="text-sm text-muted-foreground">{{ t('recurringJournalsFrequency') }}</dt>
          <dd class="text-lg font-semibold">{{ frequencyLabel(detail.frequency) }}</dd>
        </div>
        <div>
          <dt class="text-sm text-muted-foreground">{{ t('recurringJournalsNextRun') }}</dt>
          <dd class="text-lg font-semibold">{{ detail.next_run_date || '—' }}</dd>
        </div>
        <div>
          <dt class="text-sm text-muted-foreground">{{ t('recurringJournalsGenerated') }}</dt>
          <dd class="text-lg font-semibold">{{ detail.occurrences_generated }}</dd>
        </div>
        <div>
          <dt class="text-sm text-muted-foreground">{{ t('recurringJournalsStatus') }}</dt>
          <dd class="text-lg font-semibold">{{ statusLabel(detail) }}</dd>
        </div>
      </dl>

      <h3 class="mt-8 text-sm font-semibold uppercase tracking-wide text-muted-foreground">
        {{ t('recurringJournalsTemplateLines') }}
      </h3>
      <div class="ui-card mt-3 overflow-x-auto bg-card min-w-0">
        <table class="ui-table" data-testid="recurring-journal-detail-lines">
          <thead class="border-b border-border bg-muted/40">
            <tr>
              <th class="px-3 py-2 text-left font-medium">{{ t('recurringJournalsAccount') }}</th>
              <th class="px-3 py-2 text-left font-medium">{{ t('recurringJournalsMemo') }}</th>
              <th class="px-3 py-2 text-right font-medium">{{ t('recurringJournalsDebit') }}</th>
              <th class="px-3 py-2 text-right font-medium">{{ t('recurringJournalsCredit') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(line, index) in detail.lines" :key="index" class="border-t border-border">
              <td class="px-3 py-2 wrap-anywhere">
                {{ accountLabel(line.account_id) }}
              </td>
              <td class="px-3 py-2 text-muted-foreground wrap-anywhere">{{ line.memo }}</td>
              <td class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums">
                {{ line.debit_cents > 0 ? formatCents(line.debit_cents) : '' }}
              </td>
              <td class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums">
                {{ line.credit_cents > 0 ? formatCents(line.credit_cents) : '' }}
              </td>
            </tr>
          </tbody>
          <tfoot class="border-t border-border bg-muted/30">
            <tr>
              <td colspan="2" class="px-3 py-2 text-right font-medium whitespace-nowrap tabular-nums">
                {{ t('recurringJournalsTotals') }}
              </td>
              <td class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums">
                {{ formatCents(detail.lines.reduce((sum, line) => sum + line.debit_cents, 0)) }}
              </td>
              <td class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums">
                {{ formatCents(detail.lines.reduce((sum, line) => sum + line.credit_cents, 0)) }}
              </td>
            </tr>
          </tfoot>
        </table>
      </div>

      <h3 class="mt-8 text-sm font-semibold uppercase tracking-wide text-muted-foreground">
        {{ t('recurringJournalsGeneratedTitle') }}
      </h3>
      <div class="ui-card mt-3 overflow-x-auto bg-card min-w-0">
        <table class="ui-table" data-testid="recurring-journal-generated">
          <thead class="border-b border-border bg-muted/40">
            <tr>
              <th class="px-3 py-2 text-left font-medium">{{ t('recurringGeneratedDate') }}</th>
              <th class="px-3 py-2 text-left font-medium">{{ t('recurringGeneratedNumber') }}</th>
              <th class="px-3 py-2 text-left font-medium">{{ t('recurringJournalsStatus') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="entry in generated"
              :key="entry.id"
              class="border-t border-border"
              data-testid="recurring-journal-generated-row"
            >
              <td class="px-3 py-2 whitespace-nowrap">{{ entry.entry_date }}</td>
              <td class="px-3 py-2 font-mono wrap-anywhere">{{ entry.entry_no }}</td>
              <td class="px-3 py-2 wrap-anywhere">
                <span class="rounded-full bg-muted px-2 py-0.5 text-xs text-muted-foreground">
                  {{ generatedStatusLabel(entry.status) }}
                </span>
              </td>
            </tr>
            <tr v-if="!generated.length">
              <td colspan="3" class="px-3 py-6 text-center text-muted-foreground wrap-anywhere">
                {{ t('recurringJournalsGeneratedEmpty') }}
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div class="mt-6">
        <button
          type="button"
          class="text-sm text-muted-foreground underline-offset-2 hover:underline"
          data-testid="recurring-journal-back"
          @click="cancel"
        >
          {{ t('recurringJournalsBack') }}
        </button>
      </div>
    </section>
  </AppShell>
</template>
