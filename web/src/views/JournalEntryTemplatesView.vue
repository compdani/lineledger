<script setup lang="ts">
import UiAccountCombo from '@/components/ui/UiAccountCombo'
import { formReferenceOptions } from '@/reference/api'
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { accountingApi, type AccountingApi, type AccountSummary } from '@/accounting/api'
import { companyBySlug } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import AppShell from '@/components/AppShell.vue'
import { useCompanyFeatures } from '@/companies/features'
import Notice from '@/components/Notice.vue'
import {
  type ClassificationRow,
  type FundRow,
  type LocationRow,
  type ReferenceListsApi,
} from '@/reference/api'
import { editLocks, type EditLocksApi } from '@/editlock/api'
import { useServerEditLock } from '@/editlock/useEditLock'
import {
  journalTemplatesApi,
  JournalTemplatesApiError,
  type JournalDraftResult,
  type JournalTemplateLinePayload,
  type JournalTemplatePayload,
  type JournalTemplatesApi,
  type JournalTemplateSummary,
} from '@/journalTemplates/api'

const props = defineProps<{
  api?: JournalTemplatesApi
  accountsApi?: AccountingApi
  references?: Pick<ReferenceListsApi, 'get'>
  locks?: EditLocksApi
}>()
const api = props.api ?? journalTemplatesApi
const accountsApi = props.accountsApi ?? accountingApi
const references = props.references ?? formReferenceOptions('journal')
const lock = useServerEditLock({
  locks: props.locks ?? editLocks,
  onError: (err) => {
    errorText.value = err instanceof Error ? err.message : t('journalTemplatesUnexpectedError')
  },
})
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const companyFeatures = useCompanyFeatures(slug)
void companyFeatures.load()
const me = computed(() => cachedMe('staff'))
const company = computed(() => (me.value ? companyBySlug(me.value, slug.value) : undefined))

const mode = computed<'list' | 'create' | 'edit'>(() => {
  if (route.name === 'journal-entry-templates-create') return 'create'
  if (route.name === 'journal-entry-templates-edit') return 'edit'
  return 'list'
})

const templates = ref<JournalTemplateSummary[]>([])
const listMeta = ref<{ page: number; per_page: number; total: number; total_pages: number } | null>(null)
const listPage = ref(
  typeof route.query.page === 'string' && Number.isInteger(Number(route.query.page)) && Number(route.query.page) > 0
    ? Number(route.query.page)
    : 1,
)
const accounts = ref<AccountSummary[]>([])
const accountChoices = computed(() => [
  { value: 0, label: t('journalTemplatesSelectAccount') },
  ...accounts.value.map((account) => ({ value: account.id, label: `${account.code} — ${account.name}` })),
])

const classOptions = ref<ClassificationRow[]>([])
const locationOptions = ref<LocationRow[]>([])
const fundOptions = ref<FundRow[]>([])
const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const statusText = ref('')
const errorText = ref('')
const draftDate = ref(today())

interface LineState {
  key: number
  accountId: number
  debit: string
  credit: string
  memo: string
  classId: number | null
  locationId: number | null
  fundId: number | null
}

const form = reactive<{ name: string; isActive: boolean; lines: LineState[] }>({
  name: '',
  isActive: true,
  lines: [],
})

let lineKey = 1

function today(): string {
  return new Date().toISOString().slice(0, 10)
}

function emptyLine(): LineState {
  return { key: lineKey++, accountId: 0, debit: '', credit: '', memo: '', classId: null, locationId: null, fundId: null }
}

function resetForm(): void {
  form.name = ''
  form.isActive = true
  form.lines = [emptyLine(), emptyLine()]
}

function linesAsPayload(): JournalTemplateLinePayload[] {
  return form.lines.map((line) => ({
    account_id: line.accountId,
    debit: line.debit,
    credit: line.credit,
    memo: line.memo,
    ...(line.classId ? { class_id: line.classId } : {}),
    ...(line.locationId ? { location_id: line.locationId } : {}),
    ...(line.fundId ? { fund_id: line.fundId } : {}),
  }))
}

const totalDebits = computed(() =>
  form.lines.reduce((total, line) => total + cents(line.debit), 0),
)
const totalCredits = computed(() =>
  form.lines.reduce((total, line) => total + cents(line.credit), 0),
)
const difference = computed(() => totalDebits.value - totalCredits.value)

function cents(text: string): number {
  const clean = text.trim().replace(/,/g, '')
  if (!/^-?(\d+(\.\d{1,2})?|\.\d{1,2})$/.test(clean)) {
    return 0
  }
  return Math.round(Number(clean) * 100)
}

function money(value: number): string {
  return (value / 100).toFixed(2)
}

function describe(err: unknown): string {
  if (err instanceof JournalTemplatesApiError) {
    return err.status === 0 ? t('listsNetworkError') : err.message || t('journalTemplatesUnexpectedError')
  }
  return err instanceof Error && err.message ? err.message : t('journalTemplatesUnexpectedError')
}

async function loadList(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    const response = await api.list(slug.value, listPage.value)
    templates.value = response.items
    listMeta.value = response.meta ?? null
  } catch (err) {
    loadError.value = describe(err)
  } finally {
    loading.value = false
  }
}

function changeTemplatePage(page: number): void {
  listPage.value = Math.max(1, page)
  void router.replace({ query: listPage.value > 1 ? { page: String(listPage.value) } : {} })
  void loadList()
}

async function loadAccounts(): Promise<void> {
  if (accounts.value.length) return
  accounts.value = await accountsApi.listAllAccounts(slug.value)
}

async function loadDimensions(): Promise<void> {
  const classes = await references.get<ClassificationRow>(slug.value, 'classifications')
  classOptions.value = classes.items.filter((row) => row.is_active)
  const locations = await references.get<LocationRow>(slug.value, 'locations')
  locationOptions.value = locations.items.filter((row) => row.is_active)
  const funds = await references.get<FundRow>(slug.value, 'funds')
  fundOptions.value = funds.items.filter((row) => row.is_active)
}

async function loadDetail(id: number): Promise<void> {
  loading.value = true
  loadError.value = ''
  resetForm()
  try {
    const detail = await api.get(slug.value, id)
    if (!(await lock.begin(slug.value, 'journal_entry_templates', detail.record_id))) {
      loading.value = false
      return
    }
    form.name = detail.name
    form.isActive = detail.is_active
    form.lines = detail.lines.length
      ? detail.lines.map((line) => ({
          key: lineKey++,
          accountId: line.account_id,
          debit: line.debit_cents > 0 ? money(line.debit_cents) : '',
          credit: line.credit_cents > 0 ? money(line.credit_cents) : '',
          memo: line.memo ?? '',
          classId: line.class_id ?? null,
          locationId: line.location_id ?? null,
          fundId: line.fund_id ?? null,
        }))
      : [emptyLine(), emptyLine()]
  } catch (err) {
    loadError.value = describe(err)
  } finally {
    loading.value = false
  }
}

async function startCreate(): Promise<void> {
  resetForm()
  await router.push({ name: 'journal-entry-templates-create', params: { company: slug.value } })
}

async function openEdit(template: JournalTemplateSummary): Promise<void> {
  await router.push({
    name: 'journal-entry-templates-edit',
    params: { company: slug.value, id: template.id },
  })
}

function cancelForm(): void {
  void lock.release()
  void router.push({ name: 'journal-entry-templates', params: { company: slug.value } })
}

function addLine(): void {
  form.lines.push(emptyLine())
}

function removeLine(index: number): void {
  if (form.lines.length <= 2) return
  form.lines.splice(index, 1)
}

async function save(): Promise<void> {
  if (loading.value || loadError.value) return
  errorText.value = ''
  statusText.value = ''
  if (!form.name.trim()) {
    errorText.value = t('journalTemplatesNameRequired')
    return
  }
  busy.value = true
  const payload: JournalTemplatePayload = {
    name: form.name.trim(),
    is_active: form.isActive,
    lines: linesAsPayload(),
  }
  try {
    if (mode.value === 'edit') {
      const id = Number(route.params.id)
      await api.update(slug.value, id, payload, lock.credentials.value)
      statusText.value = t('journalTemplatesSaved')
    } else {
      await api.create(slug.value, payload)
      statusText.value = t('journalTemplatesSaved')
    }
    cancelForm()
  } catch (err) {
    errorText.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function remove(template: JournalTemplateSummary): Promise<void> {
  if (!globalThis.confirm?.(t('journalTemplatesDeleteConfirm'))) {
    return
  }
  errorText.value = ''
  try {
    await api.remove(slug.value, template.id, lock.credentials.value)
    statusText.value = t('journalTemplatesDeleted')
    await loadList()
  } catch (err) {
    errorText.value = describe(err)
  }
}

async function createDraft(template: JournalTemplateSummary): Promise<void> {
  errorText.value = ''
  statusText.value = ''
  if (!template.is_active) {
    errorText.value = t('journalTemplatesInactive')
    return
  }
  busy.value = true
  try {
    const key =
      globalThis.crypto?.randomUUID?.() ??
      `${Date.now()}-${Math.random().toString(16).slice(2)}`
    const result: JournalDraftResult = await api.createDraft(
      slug.value,
      template.id,
      { date: draftDate.value, memo: template.name },
      key,
    )
    statusText.value = t('journalTemplatesDraftCreated', { entry: result.entry_no })
  } catch (err) {
    errorText.value = describe(err)
  } finally {
    busy.value = false
  }
}

// The list, create and edit URLs share one component instance, so a route
// change inside the page does not remount it. Watch the route and reload the
// matching view instead of running this only on mount.
async function syncFromRoute(): Promise<void> {
  errorText.value = ''
  statusText.value = ''
  if (mode.value !== 'list') {
    loading.value = true
    loadError.value = ''
    try {
      await Promise.all([loadAccounts(), loadDimensions()])
    } catch (err) {
      loadError.value = describe(err)
      loading.value = false
      return
    }
  }
  if (mode.value === 'create') {
    await lock.release()
    resetForm()
    loading.value = false
    return
  }
  if (mode.value === 'list') {
    await lock.release()
  }
  if (mode.value === 'edit') {
    const id = Number(route.params.id)
    if (!Number.isFinite(id) || id <= 0) {
      loadError.value = t('journalTemplatesUnexpectedError')
      loading.value = false
      return
    }
    await loadDetail(id)
    return
  }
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
        <h1 class="mt-1 text-2xl leading-tight font-semibold tracking-tight">{{ t(mode === 'edit' ? 'journalTemplatesEditTitle' : mode === 'create' ? 'journalTemplatesNewTitle' : 'journalTemplatesTitle') }}</h1>
        <p v-if="mode === 'list'" class="mt-2 max-w-2xl text-sm text-muted-foreground">{{ t('journalTemplatesIntro') }}</p>
      </div>
      <button
        v-if="mode === 'list'"
        type="button"
        class="ui-button ui-button-primary"
        data-testid="new-journal-template"
        @click="startCreate"
      >
        {{ t('journalTemplatesNew') }}
      </button>
    </div>

    <div class="mt-4 space-y-3">
      <Notice v-if="loadError" kind="error" :message="loadError" />
      <Notice v-if="errorText" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />
    </div>

    <section v-if="mode !== 'list'" class="ui-card mt-6 bg-card p-5">
      <form data-testid="journal-template-form" @submit.prevent="save">
        <div class="mt-4 grid gap-4 sm:grid-cols-2">
          <div>
            <label class="text-sm font-medium" for="template-name">{{ t('journalTemplatesName') }}</label>
            <input
              id="template-name"
              v-model="form.name"
              class="ui-field mt-1 px-3 py-2"
              type="text"
              autocomplete="off"
              data-testid="journal-template-name"
            />
          </div>
          <label class="flex items-end gap-2 pb-2 text-sm">
            <input v-model="form.isActive" type="checkbox" data-testid="journal-template-active" />
            {{ t('listsActive') }}
          </label>
        </div>

        <div class="ui-card mt-6 overflow-x-auto min-w-0">
          <table class="ui-table table-fixed min-w-[32rem]" data-testid="journal-template-lines">
            <thead class="bg-muted/40">
              <tr>
                <th class="w-[27%] px-3 py-2 text-left font-medium">{{ t('journalTemplatesAccount') }}</th>
                <th class="w-24 px-3 py-2 text-right font-medium">{{ t('journalTemplatesDebit') }}</th>
                <th class="w-24 px-3 py-2 text-right font-medium">{{ t('journalTemplatesCredit') }}</th>
                <th class="px-3 py-2 text-left font-medium">{{ t('journalTemplatesMemo') }}</th>
                <th class="w-12 px-3 py-2"></th>
              </tr>
            </thead>
            <tbody>
              <template v-for="(line, index) in form.lines" :key="line.key">
                <tr class="align-top border-t border-border">
                  <td class="px-3 py-2 wrap-anywhere">
                    <UiAccountCombo
                      v-model="line.accountId"
                      :options="accountChoices"
                      :placeholder="t('journalTemplatesSelectAccount')"
                      :aria-label="t('journalTemplatesSelectAccount')"
                      :data-testid="`journal-template-account-${index}`"
                    />
                  </td>
                  <td class="px-3 py-2 wrap-anywhere">
                    <input
                      v-model="line.debit"
                      class="ui-field px-2 py-1 text-right font-mono"
                      type="text"
                      inputmode="decimal"
                      placeholder="0.00"
                      :data-testid="`journal-template-debit-${index}`"
                    />
                  </td>
                  <td class="px-3 py-2 wrap-anywhere">
                    <input
                      v-model="line.credit"
                      class="ui-field px-2 py-1 text-right font-mono"
                      type="text"
                      inputmode="decimal"
                      placeholder="0.00"
                      :data-testid="`journal-template-credit-${index}`"
                    />
                  </td>
                  <td class="px-3 py-2 wrap-anywhere">
                    <input
                      v-model="line.memo"
                      class="ui-field px-2 py-1"
                      type="text"
                      :data-testid="`journal-template-memo-${index}`"
                    />
                  </td>
                  <td class="px-3 py-2 text-right whitespace-nowrap tabular-nums">
                    <button
                      type="button"
                      class="ui-button ui-button-ghost ui-button-icon ui-button-sm"
                      aria-label="Remove line"
                      :disabled="form.lines.length <= 2"
                      :data-testid="`journal-template-remove-${index}`"
                      @click="removeLine(index)"
                    >
                      <span aria-hidden="true">×</span>
                    </button>
                  </td>
                </tr>
                <tr v-if="companyFeatures.enabled('features_classes') || companyFeatures.enabled('features_locations') || companyFeatures.enabled('features_funds') || line.fundId">
                  <td colspan="5" class="px-3 pb-3">
                    <div class="grid gap-2 sm:grid-cols-3">
                      <select v-if="companyFeatures.enabled('features_classes')" v-model.number="line.classId" :aria-label="t('documentLineClass')" class="ui-field px-2 py-1 text-sm" :data-testid="`journal-template-class-${index}`">
                        <option :value="null">{{ t('documentLineClass') + ': ' + t('documentLineNone') }}</option>
                        <option v-for="option in classOptions" :key="option.id" :value="option.id">{{ option.name }}</option>
                      </select>
                      <select v-if="companyFeatures.enabled('features_locations')" v-model.number="line.locationId" :aria-label="t('documentLineLocation')" class="ui-field px-2 py-1 text-sm" :data-testid="`journal-template-location-${index}`">
                        <option :value="null">{{ t('documentLineLocation') + ': ' + t('documentLineNone') }}</option>
                        <option v-for="option in locationOptions" :key="option.id" :value="option.id">{{ option.name }}</option>
                      </select>
                      <select v-if="companyFeatures.enabled('features_funds') || line.fundId" v-model.number="line.fundId" :aria-label="t('documentLineFund')" class="ui-field px-2 py-1 text-sm" :data-testid="`journal-template-fund-${index}`">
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
                <td class="px-3 py-2 font-medium wrap-anywhere">{{ t('journalTemplatesTotals') }}</td>
                <td class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums" data-testid="template-total-debits">
                  {{ money(totalDebits) }}
                </td>
                <td class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums" data-testid="template-total-credits">
                  {{ money(totalCredits) }}
                </td>
                <td class="px-3 py-2 text-sm text-muted-foreground wrap-anywhere" data-testid="template-balance">
                  {{
                    difference === 0 && totalDebits > 0
                      ? t('journalTemplatesBalanced')
                      : difference !== 0
                        ? t('journalTemplatesOffBy', { amount: money(Math.abs(difference)) })
                        : ''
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
            data-testid="journal-template-add-line"
            @click="addLine"
          >
            {{ t('journalTemplatesAddLine') }}
          </button>
          <div class="flex gap-2">
            <button
              type="button"
              class="ui-button ui-button-outline h-9"
              data-testid="journal-template-cancel"
              @click="cancelForm"
            >
              {{ t('listsCancel') }}
            </button>
            <button
              type="submit"
              class="ui-button ui-button-primary h-9"
              data-testid="journal-template-save"
              :disabled="busy"
            >
              {{ t('listsSave') }}
            </button>
          </div>
        </div>
      </form>
    </section>

    <template v-else>
      <p v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('journalTemplatesLoading') }}</p>
      <p
        v-else-if="!templates.length"
        class="mt-6 rounded-lg border border-border bg-card px-4 py-6 text-sm text-muted-foreground"
        data-testid="journal-templates-empty"
      >
        {{ t('journalTemplatesEmpty') }}
      </p>
      <div v-else class="ui-card mt-6 overflow-x-auto bg-card min-w-0">
        <table class="ui-table min-w-[31rem]" data-testid="journal-templates-table">
          <thead class="border-b border-border bg-muted/40">
            <tr>
              <th class="px-3 py-2 font-medium">{{ t('journalTemplatesName') }}</th>
              <th class="px-3 py-2 text-right font-medium">{{ t('journalTemplatesLines') }}</th>
              <th class="px-3 py-2 font-medium">{{ t('listsColumnStatus') }}</th>
              <th class="px-3 py-2 font-medium">{{ t('journalTemplatesDraftDate') }}</th>
              <th class="px-3 py-2"></th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="template in templates"
              :key="template.id"
              class="border-t border-border"
              data-testid="journal-template-row"
            >
              <td class="px-3 py-2 font-medium wrap-anywhere">
                <button type="button" class="underline" @click="openEdit(template)">
                  {{ template.name }}
                </button>
              </td>
              <td class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ template.line_count }}</td>
              <td class="px-3 py-2 wrap-anywhere">
                <span class="rounded-full bg-muted px-2 py-0.5 text-xs">
                  {{ template.is_active ? t('listsActive') : t('listsInactive') }}
                </span>
              </td>
              <td class="px-3 py-2 wrap-anywhere">
                <input
                  v-model="draftDate"
                  class="rounded-md border border-border bg-card px-2 py-1"
                  type="date"
                  :data-testid="`journal-template-draft-date-${template.id}`"
                />
              </td>
              <td class="px-3 py-2 text-right whitespace-nowrap tabular-nums">
                <div class="flex justify-end gap-2">
                  <button
                    type="button"
                    class="ui-button ui-button-outline ui-button-sm text-xs"
                    :disabled="busy || !template.is_active"
                    :data-testid="`journal-template-create-draft-${template.id}`"
                    @click="createDraft(template)"
                  >
                    {{ t('journalTemplatesCreateDraft') }}
                  </button>
                  <button
                    type="button"
                    class="ui-button ui-button-outline ui-button-sm text-xs"
                    :data-testid="`journal-template-delete-${template.id}`"
                    @click="remove(template)"
                  >
                    {{ t('journalTemplatesDelete') }}
                  </button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div v-if="listMeta && listMeta.total_pages > 1" class="mt-4 flex items-center justify-between gap-3 text-sm" data-testid="journal-template-pagination">
        <button type="button" class="ui-button ui-button-outline" :disabled="listPage <= 1 || loading" data-testid="journal-template-previous" @click="changeTemplatePage(listMeta.page - 1)">{{ t('journalTemplatesPrevious') }}</button>
        <span class="text-muted-foreground">{{ t('journalTemplatesPageOf', { page: listMeta.page, pages: listMeta.total_pages }) }}</span>
        <button type="button" class="ui-button ui-button-outline" :disabled="listMeta.page >= listMeta.total_pages || loading" data-testid="journal-template-next" @click="changeTemplatePage(listMeta.page + 1)">{{ t('journalTemplatesNext') }}</button>
      </div>
    </template>
  </AppShell>
</template>
