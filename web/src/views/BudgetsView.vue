<script setup lang="ts">
import { formAccountOptions, type FormAccountOption, formReferenceOptions } from '@/reference/api'
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import {
  centsToDecimalString,
  formatCents,
  parseDecimalToCents,
  type AccountingApi,
} from '@/accounting/api'
import {
  BudgetsApiError,
  budgetsApi,
  type BudgetLine,
  type BudgetOptions,
  type BudgetRecord,
  type BudgetSavePayload,
  type BudgetsApi,
} from '@/budgets/api'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import type { EditLocksApi } from '@/editlock/api'
import { useServerEditLock } from '@/editlock/useEditLock'
import {
  type ClassificationRow,
  type LocationRow,
  type ReferenceListsApi,
} from '@/reference/api'

const props = defineProps<{
  api?: BudgetsApi
  locks?: EditLocksApi
  accounts?: Pick<AccountingApi, 'listAllAccounts'>
  references?: Pick<ReferenceListsApi, 'get'>
}>()

const api = props.api ?? budgetsApi
const references = props.references ?? formReferenceOptions('budgets')
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const lock = useServerEditLock({ locks: props.locks })

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const isCreate = computed(() => route.name === 'budgets-create')
const isEdit = computed(() => route.name === 'budgets-edit')
const isForm = computed(() => isCreate.value || isEdit.value)
const routeID = computed(() => {
  const raw = route.params.budget
  const parsed = typeof raw === 'string' ? Number.parseInt(raw, 10) : Number.NaN
  return Number.isFinite(parsed) ? parsed : 0
})

interface RowDraft {
  key: number
  account_id: number | null
  months: string[]
}

function blankMonths(): string[] {
  return Array.from({ length: 12 }, () => '')
}

let nextRowKey = 0

function blankRow(accountId: number | null = null, months: string[] = blankMonths()): RowDraft {
  nextRowKey += 1
  return { key: nextRowKey, account_id: accountId, months }
}

const budgets = ref<BudgetRecord[]>([])
const budgetOptions = ref<BudgetOptions | null>(null)
const current = ref<BudgetRecord | null>(null)
const accounts = ref<FormAccountOption[]>([])
const classes = ref<ClassificationRow[]>([])
const locations = ref<LocationRow[]>([])
const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const formError = ref('')
const statusText = ref('')
const seedMode = ref<'blank' | 'actuals' | 'copy'>('blank')
const copyFrom = ref<number | null>(null)
const form = ref({ name: '', fiscal_year: currentFiscalYear(), class_id: 0, location_id: 0, notes: '' })
const rows = ref<RowDraft[]>([blankRow()])

// Laravel's currentFiscalYear(), computed by the server from the company's own
// date and fiscal_year_start_month.
function currentFiscalYear(): number {
  // Only the server's anchor counts; the form is re-seeded after options load.
  return budgetOptions.value?.default_fiscal_year ?? 0
}

// The grid columns are the twelve fiscal months, anchored to the company's
// fiscal_year_start_month: a July year shows Jul…Jun.
const monthLabels = computed(() => {
  const start = budgetOptions.value?.fiscal_year_start_month ?? 1
  const labels = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec']
  return Array.from({ length: 12 }, (_, index) => labels[(start - 1 + index) % 12])
})

const accountOptions = computed(() => {
  const used = new Set(rows.value.map((row) => row.account_id).filter((id): id is number => !!id))
  return accounts.value
    .filter((account) => {
      if (used.has(account.id)) {
        return true
      }
      return account.active && (account.type === 'income' || account.type === 'expense')
    })
    .sort((a, b) => a.code.localeCompare(b.code, undefined, { numeric: true }) || a.id - b.id)
})

const classOptions = computed(() =>
  classes.value
    .filter((row) => row.is_active || row.id === form.value.class_id)
    .sort((a, b) => a.name.localeCompare(b.name)),
)
const locationOptions = computed(() =>
  locations.value
    .filter((row) => row.is_active || row.id === form.value.location_id)
    .sort((a, b) => a.name.localeCompare(b.name)),
)

const copyOptions = computed(() =>
  budgets.value.filter((budget) => budget.id !== routeID.value),
)

function parseMoney(raw: string): number | null {
  return parseDecimalToCents(raw.replace(/,/g, '').trim())
}

function rowTotal(row: RowDraft): number {
  return row.months.reduce((total, value) => total + (parseMoney(value) ?? 0), 0)
}

function scopeLabel(budget: BudgetRecord): string {
  if (budget.class_id) {
    return classes.value.find((row) => row.id === budget.class_id)?.name ?? 'Class'
  }
  if (budget.location_id) {
    return locations.value.find((row) => row.id === budget.location_id)?.name ?? 'Location'
  }
  return t('budgetsAllScopes')
}

function hydrate(budget: BudgetRecord): void {
  current.value = budget
  form.value = {
    name: budget.name,
    fiscal_year: budget.fiscal_year,
    class_id: budget.class_id ?? 0,
    location_id: budget.location_id ?? 0,
    notes: budget.notes ?? '',
  }
  rows.value = (budget.lines ?? []).map((line) =>
    blankRow(line.account, line.months.map((cents) => (cents === 0 ? '' : centsToDecimalString(cents)))),
  )
  if (rows.value.length === 0) {
    rows.value = [blankRow()]
  }
}

function resetForm(): void {
  current.value = null
  form.value = { name: '', fiscal_year: currentFiscalYear(), class_id: 0, location_id: 0, notes: '' }
  rows.value = [blankRow()]
  seedMode.value = 'blank'
  copyFrom.value = null
  formError.value = ''
}

async function load(): Promise<void> {
  loading.value = true
  loadError.value = ''
  formError.value = ''
  statusText.value = ''
  try {
    const [list, options, accountRows, classList, locationList] = await Promise.all([
      api.list(slug.value),
      api.options(slug.value),
      (props.accounts?.listAllAccounts(slug.value) ?? formAccountOptions(slug.value, 'budgets')),
      references.get<ClassificationRow>(slug.value, 'classifications'),
      references.get<LocationRow>(slug.value, 'locations'),
    ])
    budgets.value = list
    budgetOptions.value = options
    accounts.value = accountRows
    classes.value = classList.items ?? []
    locations.value = locationList.items ?? []
    if (isEdit.value) {
      const budget = await api.get(slug.value, routeID.value)
      hydrate(budget)
      await lock.begin(slug.value, 'budgets', budget.record_id)
    } else if (isCreate.value) {
      resetForm()
    }
  } catch (err) {
    loadError.value = errorText(err)
  } finally {
    loading.value = false
  }
}

function addRow(): void {
  rows.value.push(blankRow())
}

function removeRow(index: number): void {
  rows.value.splice(index, 1)
  if (rows.value.length === 0) {
    rows.value = [blankRow()]
  }
}

async function applySeed(): Promise<void> {
  if (seedMode.value === 'blank') {
    rows.value = [blankRow()]
    return
  }
  busy.value = true
  formError.value = ''
  try {
    if (seedMode.value === 'actuals') {
      const seeded = await api.seed(slug.value, {
        fiscalYear: form.value.fiscal_year,
        classId: form.value.class_id || null,
        locationId: form.value.location_id || null,
      })
      const filled = seeded.filter((line) => line.months.some((value) => value !== 0))
      rows.value = filled.length
        ? filled.map((line) => blankRow(line.account, line.months.map((cents) => (cents === 0 ? '' : centsToDecimalString(cents)))))
        : [blankRow()]
    } else if (copyFrom.value) {
      const source = await api.get(slug.value, copyFrom.value)
      rows.value = (source.lines ?? []).map((line) =>
        blankRow(line.account, line.months.map((cents) => (cents === 0 ? '' : centsToDecimalString(cents)))),
      )
      if (rows.value.length === 0) {
        rows.value = [blankRow()]
      }
    }
  } catch (err) {
    formError.value = errorText(err)
  } finally {
    busy.value = false
  }
}

async function save(): Promise<void> {
  if (loading.value || loadError.value) return
  formError.value = ''
  const name = form.value.name.trim()
  if (!name) {
    formError.value = t('budgetsNameRequired')
    return
  }
  if (form.value.fiscal_year < 2000 || form.value.fiscal_year > 2100) {
    formError.value = t('budgetsFiscalYearRange')
    return
  }
  const lines: BudgetLine[] = []
  const seen = new Set<number>()
  for (const row of rows.value) {
    if (!row.account_id) {
      continue
    }
    if (seen.has(row.account_id)) {
      formError.value = t('budgetsDuplicateAccount')
      return
    }
    seen.add(row.account_id)
    const months: number[] = []
    for (const value of row.months) {
      if (value.trim() === '') {
        months.push(0)
        continue
      }
      const cents = parseMoney(value)
      if (cents === null) {
        formError.value = t('budgetsInvalidAmount')
        return
      }
      months.push(cents)
    }
    lines.push({ account: row.account_id, months })
  }
  if (lines.length === 0) {
    formError.value = t('budgetsRowRequired')
    return
  }
  const payload: BudgetSavePayload = {
    name,
    fiscal_year: form.value.fiscal_year,
    class_id: form.value.class_id || null,
    location_id: form.value.location_id || null,
    notes: form.value.notes,
    lines,
  }
  busy.value = true
  try {
    if (isEdit.value && current.value) {
      await api.update(slug.value, current.value.id, payload, lock.credentials.value)
    } else {
      await api.create(slug.value, payload)
    }
    await router.push({ name: 'budgets', params: { company: slug.value } })
  } catch (err) {
    formError.value = errorText(err)
  } finally {
    busy.value = false
  }
}

async function duplicate(budget: BudgetRecord): Promise<void> {
  busy.value = true
  statusText.value = ''
  try {
    await api.duplicate(slug.value, budget.id)
    budgets.value = await api.list(slug.value)
    statusText.value = t('budgetsDuplicated')
  } catch (err) {
    statusText.value = errorText(err)
  } finally {
    busy.value = false
  }
}

async function remove(budget: BudgetRecord): Promise<void> {
  if (typeof window !== 'undefined' && !window.confirm(t('budgetsDeleteConfirm'))) {
    return
  }
  busy.value = true
  statusText.value = ''
  try {
    await api.remove(slug.value, budget.id, undefined)
    budgets.value = await api.list(slug.value)
    statusText.value = t('budgetsDeleted')
  } catch (err) {
    statusText.value = errorText(err)
  } finally {
    busy.value = false
  }
}

function errorText(err: unknown): string {
  if (err instanceof BudgetsApiError) {
    if (err.status === 423) {
      return t('budgetsLocked')
    }
    return err.message || t('budgetsSaveFailed')
  }
  return err instanceof Error ? err.message : t('budgetsSaveFailed')
}

onMounted(load)
watch(() => route.fullPath, load)
</script>

<template>
  <AppShell>
    <section class="w-full space-y-6">
      <div v-if="loading" class="text-sm text-muted-foreground">{{ t('loading') }}</div>
      <Notice v-else-if="loadError" kind="error" :message="loadError" />

      <template v-else-if="isForm">
        <div class="flex items-center justify-between">
          <h1 class="text-2xl leading-tight font-semibold tracking-tight">{{ isEdit ? t('budgetsEditTitle') : t('budgetsNewTitle') }}</h1>
          <RouterLink :to="{ name: 'budgets', params: { company: slug } }" class="text-sm text-primary hover:underline">
            {{ t('budgetsBack') }}
          </RouterLink>
        </div>

        <Notice v-if="lock.state.value === 'blocked' || lock.state.value === 'lost'" kind="error" :message="lock.message.value" />
        <Notice v-if="formError" kind="error" :message="formError" />

        <form class="space-y-6" @submit.prevent="save">
          <div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
            <label class="block text-sm">
              <span class="mb-1 block font-medium">{{ t('budgetsName') }}</span>
              <input v-model="form.name" maxlength="255" required data-testid="budget-name" class="ui-field rounded px-3 py-2" />
            </label>
            <label class="block text-sm">
              <span class="mb-1 block font-medium">{{ t('budgetsFiscalYear') }}</span>
              <input v-model.number="form.fiscal_year" type="number" min="2000" max="2100" required data-testid="budget-fiscal-year" class="ui-field rounded px-3 py-2" />
            </label>
            <label class="block text-sm">
              <span class="mb-1 block font-medium">{{ t('budgetsClass') }}</span>
              <select v-model.number="form.class_id" data-testid="budget-class" class="ui-field rounded px-3 py-2">
                <option :value="0">{{ t('budgetsAllClasses') }}</option>
                <option v-for="option in classOptions" :key="option.id" :value="option.id">{{ option.name }}</option>
              </select>
            </label>
            <label class="block text-sm">
              <span class="mb-1 block font-medium">{{ t('budgetsLocation') }}</span>
              <select v-model.number="form.location_id" data-testid="budget-location" class="ui-field rounded px-3 py-2">
                <option :value="0">{{ t('budgetsAllLocations') }}</option>
                <option v-for="option in locationOptions" :key="option.id" :value="option.id">{{ option.name }}</option>
              </select>
            </label>
          </div>

          <label class="block text-sm">
            <span class="mb-1 block font-medium">{{ t('budgetsNotes') }}</span>
            <textarea v-model="form.notes" rows="2" class="ui-field rounded px-3 py-2" />
          </label>

          <div v-if="isCreate" class="flex flex-wrap items-end gap-3 rounded border border-border bg-muted p-4">
            <label class="block text-sm">
              <span class="mb-1 block font-medium">{{ t('budgetsStartFrom') }}</span>
              <select v-model="seedMode" data-testid="budget-seed-mode" class="w-56 rounded border border-border bg-background px-3 py-2">
                <option value="blank">{{ t('budgetsSeedBlank') }}</option>
                <option value="actuals">{{ t('budgetsSeedActuals') }}</option>
                <option value="copy">{{ t('budgetsSeedCopy') }}</option>
              </select>
            </label>
            <label v-if="seedMode === 'copy'" class="block text-sm">
              <span class="mb-1 block font-medium">{{ t('budgetsCopyFrom') }}</span>
              <select v-model.number="copyFrom" data-testid="budget-copy-from" class="w-56 rounded border border-border bg-background px-3 py-2">
                <option :value="null">—</option>
                <option v-for="budget in copyOptions" :key="budget.id" :value="budget.id">{{ budget.name }} ({{ budget.fiscal_year }})</option>
              </select>
            </label>
            <button type="button" class="ui-button ui-button-primary" :disabled="busy" data-testid="budget-apply-seed" @click="applySeed">
              {{ t('budgetsApply') }}
            </button>
          </div>

          <div class="overflow-x-auto rounded border border-border">
            <table class="ui-table">
              <thead class="bg-muted">
                <tr>
                  <th class="px-2 py-2 text-left font-medium">{{ t('budgetsAccount') }}</th>
                  <th v-for="month in monthLabels" :key="month" class="px-2 py-2 text-right font-medium">{{ month }}</th>
                  <th class="px-2 py-2 text-right font-medium">{{ t('budgetsTotal') }}</th>
                  <th class="w-10"></th>
                </tr>
              </thead>
              <tbody class="divide-y divide-border">
                <tr v-for="(row, index) in rows" :key="row.key" data-testid="budget-row">
                  <td class="min-w-56 px-2 py-1 wrap-anywhere">
                    <select v-model.number="row.account_id" data-testid="budget-row-account" class="ui-field rounded px-2 py-1">
                      <option :value="null">—</option>
                      <option v-for="account in accountOptions" :key="account.id" :value="account.id">{{ account.code }} — {{ account.name }}</option>
                    </select>
                  </td>
                  <td v-for="(_, month) in monthLabels" :key="month" class="px-1 py-1 wrap-anywhere">
                    <input v-model="row.months[month]" inputmode="decimal" placeholder="0.00" class="w-24 rounded border border-border bg-background px-2 py-1 text-right" data-testid="budget-month" />
                  </td>
                  <td class="px-2 py-1 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents(rowTotal(row)) }}</td>
                  <td class="px-2 py-1 text-right whitespace-nowrap tabular-nums">
                    <button type="button" class="text-sm text-muted-foreground hover:text-destructive" :aria-label="t('budgetsRemoveRow')" data-testid="budget-remove-row" @click="removeRow(index)">×</button>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>

          <div class="flex items-center justify-between">
            <button type="button" class="text-sm text-primary hover:underline" data-testid="budget-add-row" @click="addRow">{{ t('budgetsAddAccount') }}</button>
            <div class="flex gap-2">
              <RouterLink :to="{ name: 'budgets', params: { company: slug } }" class="ui-button ui-button-outline">{{ t('budgetsCancel') }}</RouterLink>
              <button type="submit" class="ui-button ui-button-primary" :disabled="busy || lock.state.value === 'blocked'" data-testid="budget-save">
                {{ t('budgetsSave') }}
              </button>
            </div>
          </div>
        </form>
      </template>

      <template v-else>
        <div class="flex items-center justify-between">
          <div>
            <h1 class="text-2xl leading-tight font-semibold tracking-tight">{{ t('budgetsTitle') }}</h1>
            <p class="text-sm text-muted-foreground">{{ t('budgetsSubtitle') }}</p>
          </div>
          <RouterLink :to="{ name: 'budgets-create', params: { company: slug } }" class="ui-button ui-button-primary" data-testid="budget-new">
            {{ t('budgetsNew') }}
          </RouterLink>
        </div>

        <Notice v-if="statusText" kind="status" :message="statusText" />
        <Notice v-if="lock.state.value === 'blocked' || lock.state.value === 'lost'" kind="error" :message="lock.message.value" />

        <div class="overflow-x-auto rounded border border-border">
          <table class="ui-table min-w-[32rem]">
            <thead class="bg-muted">
              <tr>
                <th class="px-4 py-3 text-left font-medium">{{ t('budgetsName') }}</th>
                <th class="px-4 py-3 text-left font-medium">{{ t('budgetsFiscalYear') }}</th>
                <th class="px-4 py-3 text-left font-medium">{{ t('budgetsScope') }}</th>
                <th class="px-4 py-3 text-right font-medium">{{ t('budgetsAccounts') }}</th>
                <th class="px-4 py-3 text-right font-medium">{{ t('budgetsActions') }}</th>
              </tr>
            </thead>
            <tbody class="divide-y divide-border">
              <tr v-for="budget in budgets" :key="budget.id" data-testid="budget-row-list">
                <td class="px-4 py-3 wrap-anywhere">
                  <RouterLink :to="{ name: 'budgets-edit', params: { company: slug, budget: budget.id } }" class="text-primary hover:underline">{{ budget.name }}</RouterLink>
                </td>
                <td class="px-4 py-3 wrap-anywhere">{{ budget.fiscal_year }}</td>
                <td class="px-4 py-3 wrap-anywhere">{{ scopeLabel(budget) }}</td>
                <td class="px-4 py-3 text-right whitespace-nowrap tabular-nums">{{ budget.lines_count ?? budget.lines?.length ?? 0 }}</td>
                <td class="px-4 py-3 text-right whitespace-nowrap tabular-nums">
                  <div class="flex justify-end gap-2">
                    <RouterLink :to="{ name: 'report-viewer', params: { company: slug, report: 'budget-vs-actual' }, query: { budget: budget.id } }" class="text-primary hover:underline">{{ t('budgetsVsActual') }}</RouterLink>
                    <RouterLink :to="{ name: 'budgets-edit', params: { company: slug, budget: budget.id } }" class="text-primary hover:underline">{{ t('budgetsEdit') }}</RouterLink>
                    <button type="button" class="text-primary hover:underline" :disabled="busy" data-testid="budget-duplicate" @click="duplicate(budget)">{{ t('budgetsDuplicate') }}</button>
                    <button type="button" class="text-destructive hover:underline" :disabled="busy" data-testid="budget-delete" @click="remove(budget)">{{ t('budgetsDelete') }}</button>
                  </div>
                </td>
              </tr>
              <tr v-if="budgets.length === 0">
                <td colspan="5" class="px-4 py-8 text-center text-muted-foreground wrap-anywhere">{{ t('budgetsEmpty') }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </template>
    </section>
  </AppShell>
</template>
