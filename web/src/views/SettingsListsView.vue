<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { accountingApi, type AccountingApi } from '@/accounting/api'
import AppShell from '@/components/AppShell.vue'
import SettingsLayout from '@/components/SettingsLayout.vue'
import Notice from '@/components/Notice.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiModal from '@/components/ui/UiModal.vue'
import ListCsvImport from '@/reference/ListCsvImport.vue'
import InventoryView from './InventoryView.vue'
import { useCompanyFeatures } from '@/companies/features'
import { useServerEditLock } from '@/editlock/useEditLock'
import type { EditLocksApi } from '@/editlock/api'
import {
  referenceListsApi,
  ReferenceListsApiError,
  type AssetCategoryRow,
  type ClassificationRow,
  type FundRow,
  type ItemCategoryRow,
  type LocationRow,
  type ListAccountOption,
  type ImportableList,
  type PaymentMethodRow,
  type PaymentTermRow,
  type ReferenceListKind,
  type ReferenceListPayload,
  type ReferenceListsApi,
  type TaxAgencyRow,
  type TaxAuthorityRow,
  type TaxCodeRow,
} from '@/reference/api'

type Row =
  | PaymentTermRow
  | PaymentMethodRow
  | TaxAgencyRow
  | TaxCodeRow
  | ClassificationRow
  | LocationRow
  | FundRow
  | ItemCategoryRow
  | AssetCategoryRow

const props = defineProps<{
  api?: ReferenceListsApi
  locks?: EditLocksApi
  accountsApi?: AccountingApi
}>()
const api = props.api ?? referenceListsApi
const accountsApi = props.accountsApi ?? accountingApi
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const companyFeatures = useCompanyFeatures(slug)

const tabs: { kind: ReferenceListKind; labelKey: string }[] = [
  { kind: 'payment-terms', labelKey: 'listsPaymentTerms' },
  { kind: 'payment-methods', labelKey: 'listsPaymentMethods' },
  { kind: 'tax-agencies', labelKey: 'listsTaxAgencies' },
  { kind: 'tax-codes', labelKey: 'listsTaxCodes' },
  { kind: 'classifications', labelKey: 'listsClassifications' },
  { kind: 'locations', labelKey: 'listsLocations' },
  { kind: 'funds', labelKey: 'listsFunds' },
  { kind: 'item-categories', labelKey: 'listsItemCategories' },
  { kind: 'asset-categories', labelKey: 'listsAssetCategories' },
  { kind: 'items', labelKey: 'listsItems' },
]

const lockResources: Partial<Record<ReferenceListKind, string>> = {
  'payment-terms': 'payment_terms',
  'payment-methods': 'payment_methods',
  'tax-agencies': 'tax_agencies',
  'tax-codes': 'tax_codes',
  'asset-categories': 'asset_categories',
  classifications: 'classifications',
  locations: 'locations',
  funds: 'funds',
  'item-categories': 'item_categories',
}

function initialKind(): ReferenceListKind {
  const requested = typeof route.query.tab === 'string' ? route.query.tab : ''
  return tabs.some((tab) => tab.kind === requested)
    ? (requested as ReferenceListKind)
    : 'payment-terms'
}

const visibleTabs = computed(() =>
  tabs.filter((tab) => {
    if (tab.kind === 'classifications') return companyFeatures.enabled('features_classes')
    if (tab.kind === 'locations') return companyFeatures.enabled('features_locations')
    if (tab.kind === 'asset-categories') return companyFeatures.enabled('features_fixed_assets')
    return true
  }),
)
const allLists = computed(() => !route.query.tab)
const listDescriptions: Partial<Record<ReferenceListKind, string>> = {
  items: 'Products and services you sell or buy.',
  'item-categories': 'Group items for easier browsing.',
  'tax-codes': 'Sales tax rates used on transactions.',
  'payment-terms': 'Used to compute invoice and bill due dates.',
  'payment-methods': 'Used on receipts and bill payments.',
  classifications: 'Tag transaction lines by segment or program, then filter reports.',
  locations: 'Tag transaction lines by location or branch, then filter reports.',
  'asset-categories': 'Group fixed assets and define default accounts for new asset records.',
  'tax-agencies': 'Manage authorities and sales tax payable accounts.',
  funds: 'Manage funds for restricted and unrestricted activity.',
}
const listDirectory = computed(() => visibleTabs.value.map(({ kind, labelKey }) => ({
    label: t(labelKey),
    description: listDescriptions[kind],
    to: { path: `/${slug.value}/settings/lists`, query: { tab: kind } },
})))

const active = ref<ReferenceListKind>(initialKind())
const rows = ref<Row[]>([])
const loading = ref(false)
const loadError = ref('')
const statusText = ref('')
const itemImportVersion = ref(0)
const importableList = computed<ImportableList | undefined>(() =>
  active.value === 'items' || active.value === 'item-categories' ? active.value : undefined,
)

async function imported(count: number) {
  if (active.value === 'items') itemImportVersion.value++
  else await load()
  statusText.value = active.value === 'items'
    ? `${count} new items imported.`
    : `${count} new item categories imported.`
}


const lock = useServerEditLock({
  locks: props.locks,
  onError: (err) => {
    formError.value = err instanceof Error ? err.message : t('listsUnexpectedError')
  },
})

interface DisplayRow {
  key: string
  row: Row
  code: string
  name: string
  days: string
  rate: string
  agency: string
  recoverable: string
  fundType: string
  status: string
}

const authorities = ref<TaxAuthorityRow[]>([])
const authorityKey = ref('')

async function loadAuthorities(): Promise<void> {
  try {
    const response = await api.get<TaxAuthorityRow>(slug.value, 'tax-authorities')
    authorities.value = response.items
  } catch {
    authorities.value = []
  }
}

function applyAuthority(): void {
  const entry = authorities.value.find((row) => row.key === authorityKey.value)
  if (!entry) {
    return
  }
  form.name = entry.name
  form.accountName = entry.account_name
}

const categoryOptions = computed(() =>
  rows.value
    .filter((row): row is ItemCategoryRow => 'parent_id' in row)
    .filter((row) => row.id !== form.id),
)

const agencies = ref<TaxAgencyRow[]>([])
const agencyName = computed(() => new Map(agencies.value.map((a) => [a.id, a.name])))

const displayRows = computed<DisplayRow[]>(() =>
  rows.value.map((row) => {
    const base: DisplayRow = {
      key: `${active.value}-${row.id}`,
      row,
      code: '',
      name: row.name,
      days: '',
      rate: '',
      agency: '',
      recoverable: '',
      fundType: '',
      status: '—',
    }
    if ('is_active' in row) {
      base.status = row.is_active ? t('listsActive') : t('listsInactive')
    }
    if ('fund_type' in row) {
      base.fundType =
        row.fund_type === 'general'
          ? t('listsFundTypeGeneral')
          : row.fund_type === 'endowment'
            ? t('listsFundTypeEndowment')
            : t('listsFundTypeRestricted')
    }
    if ('days' in row) {
      base.days = String(row.days)
    }
    if ('code' in row) {
      base.code = row.code
      base.rate = `${row.rate}%`
      base.recoverable = row.is_recoverable ? t('listsYes') : t('listsNo')
      base.agency = agencyName.value.get(row.agency_id) ?? ''
    }
    return base
  }),
)

function describe(err: unknown): string {
  if (err instanceof ReferenceListsApiError) {
    return err.status === 0 ? t('listsNetworkError') : err.message || t('listsUnexpectedError')
  }
  return err instanceof Error && err.message ? err.message : t('listsUnexpectedError')
}

async function load(): Promise<void> {
  loading.value = true
  loadError.value = ''
  statusText.value = ''
  rows.value = []
  if (active.value === 'items') {
    loading.value = false
    return
  }
  try {
    const response = await api.get<Row>(slug.value, active.value)
    rows.value = response.items
    if (active.value === 'tax-codes' || active.value === 'tax-agencies') {
      await loadAgencies()
    }
  } catch (err) {
    loadError.value = describe(err)
  } finally {
    loading.value = false
  }
}

async function loadAgencies(): Promise<void> {
  const response = await api.get<TaxAgencyRow>(slug.value, 'tax-agencies')
  agencies.value = response.items
}

const accounts = ref<ListAccountOption[]>([])
const activeAccounts = computed(() => accounts.value.filter((account) => account.active))
const fixedAssetAccounts = computed(() =>
  activeAccounts.value.filter((account) => account.subtype === 'fixed_asset'),
)
const expenseAccounts = computed(() => activeAccounts.value.filter((account) => account.type === 'expense'))
const taxPayableAccounts = computed(() => activeAccounts.value.filter((account) => account.subtype === 'tax_payable'))

function withSelected(options: ListAccountOption[], selected: number): ListAccountOption[] {
  if (!selected || options.some((account) => account.id === selected)) {
    return options
  }
  const current = accounts.value.find((account) => account.id === selected)
  return current ? [...options, current] : options
}

const assetAccountOptions = computed(() => withSelected(fixedAssetAccounts.value, form.assetAccountId))
const accumAccountOptions = computed(() => withSelected(fixedAssetAccounts.value, form.accumAccountId))
const expenseAccountOptions = computed(() => withSelected(expenseAccounts.value, form.expenseAccountId))
const payableAccountOptions = computed(() => withSelected(taxPayableAccounts.value, form.payableAccountId))

async function loadEditorOptions(editingID?: number): Promise<boolean> {
  const kind = active.value
  try {
    if (kind === 'tax-codes') {
      await loadAgencies()
    } else if (kind === 'tax-agencies' || kind === 'asset-categories') {
      accounts.value = await (props.accountsApi
        ? accountsApi.listAllAccounts(slug.value)
        : referenceListsApi.accountOptions(slug.value, kind, editingID))
    }
    return true
  } catch (err) {
    loadError.value = describe(err)
    return false
  }
}

// Editor state
interface EditorState {
  id: number
  recordId: string
  name: string
  days: number
  isActive: boolean
  isCheque: boolean
  isCard: boolean
  registration: string
  payableAccountId: number
  code: string
  rate: string
  agencyId: number
  appliesTo: string
  isRecoverable: boolean
  description: string
  assetAccountId: number
  accumAccountId: number
  expenseAccountId: number
  usefulLife: number
  fundType: 'general' | 'restricted' | 'endowment'
  parentId: number
  accountName: string
}

const editorOpen = ref(false)
const formError = ref('')
const fieldErrors = ref<Record<string, string[]>>({})
const saving = ref(false)
const deleting = ref(false)
const editing = ref<Row | null>(null)
const pending = ref<Row | null>(null)
const form = reactive<EditorState>({
  id: 0,
  recordId: '',
  name: '',
  days: 30,
  isActive: true,
  isCheque: false,
  isCard: false,
  registration: '',
  payableAccountId: 0,
  code: '',
  rate: '',
  agencyId: 0,
  appliesTo: 'both',
  isRecoverable: true,
  description: '',
  assetAccountId: 0,
  accumAccountId: 0,
  expenseAccountId: 0,
  usefulLife: 0,
  fundType: 'restricted',
  parentId: 0,
  accountName: '',
})

// Items are managed on the inventory screen.
const canEdit = computed(() => active.value !== 'items')
const canDelete = computed(() => active.value === 'item-categories' && editing.value !== null)
const editorTitle = computed(() => {
  if (editing.value) {
    return t('listsFormEditTitle')
  }
  return active.value === 'item-categories' ? t('listsNewItemCategory') : t('listsFormCreateTitle')
})

function resetForm(): void {
  form.id = 0
  form.recordId = ''
  form.name = ''
  form.days = 30
  form.isActive = true
  form.isCheque = false
  form.isCard = false
  form.registration = ''
  form.payableAccountId = 0
  form.code = ''
  form.rate = ''
  form.agencyId = agencies.value[0]?.id ?? 0
  form.appliesTo = 'both'
  form.isRecoverable = true
  form.description = ''
  form.assetAccountId = 0
  form.accumAccountId = 0
  form.expenseAccountId = 0
  form.usefulLife = 0
  form.fundType = 'restricted'
  form.parentId = 0
  form.accountName = ''
  formError.value = ''
  fieldErrors.value = {}
}

async function closeEditor(): Promise<void> {
  editorOpen.value = false
  editing.value = null
  pending.value = null
  await lock.release()
}

async function openCreate(): Promise<void> {
  await lock.release()
  if (!(await loadEditorOptions())) return
  resetForm()
  editing.value = null
  authorityKey.value = ''
  if (active.value === 'tax-agencies') {
    await loadAuthorities()
  }
  editorOpen.value = true
}

async function openEdit(row: Row): Promise<void> {
  if (!canEdit.value) {
    return
  }
  pending.value = row
  const resource = lockResources[active.value]
  if (resource) {
    const claimed = await lock.begin(slug.value, resource, row.record_id ?? '')
    if (!claimed) {
      return
    }
  }
  pending.value = null
  if (!(await loadEditorOptions(row.id))) {
    await lock.release()
    return
  }
  if (active.value === 'tax-agencies') {
    await loadAuthorities()
  }
  resetForm()
  editing.value = row
  form.id = row.id
  form.recordId = 'record_id' in row ? row.record_id : ''
  form.name = row.name
  if ('days' in row) form.days = row.days
  if ('is_active' in row) form.isActive = row.is_active
  if ('is_cheque' in row) form.isCheque = row.is_cheque
  if ('is_card' in row) form.isCard = row.is_card
  if ('registration_number' in row) form.registration = row.registration_number ?? ''
  if ('payable_account_id' in row) form.payableAccountId = row.payable_account_id
  if ('code' in row) {
    form.code = row.code
    form.rate = Number(row.rate).toString()
    form.agencyId = row.agency_id
    form.appliesTo = row.applies_to || 'both'
    form.isRecoverable = row.is_recoverable
  }
  if ('description' in row) {
    form.description = row.description ?? ''
    form.assetAccountId = row.default_asset_account_id ?? 0
    form.accumAccountId = row.default_accumulated_depreciation_account_id ?? 0
    form.expenseAccountId = row.default_depreciation_expense_account_id ?? 0
    form.usefulLife = row.default_useful_life_months ?? 0
  }
  if ('fund_type' in row) {
    form.fundType = row.fund_type
  }
  if ('parent_id' in row) {
    form.parentId = row.parent_id ?? 0
  }
  editorOpen.value = true
}

async function takeOver(): Promise<void> {
  const row = pending.value ?? editing.value
  const resource = lockResources[active.value]
  if (!row || !resource) {
    return
  }
  const claimed = await lock.takeOver(slug.value, resource, row.record_id ?? '')
  if (claimed) {
    editorOpen.value = true
  }
}

/** Converts a percentage text (up to five decimals) to exact basis points. */
function percentToBasisPoints(text: string): string {
  const clean = text.trim().replace(',', '.')
  if (!/^\d+(\.\d{1,5})?$/.test(clean)) {
    return clean
  }
  const [whole, fraction = ''] = clean.split('.')
  const padded = (fraction + '00000').slice(0, 5)
  const shifted = `${whole}${padded.slice(0, 2)}.${padded.slice(2)}`
  return shifted.replace(/\.?0+$/, '') || '0'
}

function nullableId(id: number): number | null {
  return id > 0 ? id : null
}

function payload(): ReferenceListPayload {
  switch (active.value) {
    case 'payment-terms':
      return { name: form.name, days: form.days, is_active: form.isActive }
    case 'payment-methods':
      return {
        name: form.name,
        is_cheque: form.isCheque,
        is_card: form.isCard,
        is_active: form.isActive,
      }
    case 'tax-agencies':
      return {
        name: form.name,
        registration_number: form.registration,
        payable_account_id: nullableId(form.payableAccountId),
        payable_account_name: form.accountName.trim() || null,
        is_active: form.isActive,
      }
    case 'tax-codes':
      return {
        code: form.code,
        name: form.name,
        rate_basis_points: percentToBasisPoints(form.rate),
        agency_id: nullableId(form.agencyId),
        applies_to: form.appliesTo,
        is_recoverable: form.isRecoverable,
        is_active: form.isActive,
      }
    case 'asset-categories':
      return {
        name: form.name,
        description: form.description,
        default_asset_account_id: nullableId(form.assetAccountId),
        default_accumulated_depreciation_account_id: nullableId(form.accumAccountId),
        default_depreciation_expense_account_id: nullableId(form.expenseAccountId),
        default_useful_life_months: form.usefulLife > 0 ? form.usefulLife : null,
        is_active: form.isActive,
      }
    case 'classifications':
    case 'locations':
      return { name: form.name, is_active: form.isActive }
    case 'funds':
      return { name: form.name, fund_type: form.fundType, is_active: form.isActive }
    case 'item-categories':
      return { name: form.name, parent_id: nullableId(form.parentId), is_active: form.isActive }
    default:
      return { name: form.name }
  }
}

function takeFieldErrors(err: unknown): void {
  fieldErrors.value = {}
  if (!(err instanceof ReferenceListsApiError) || !err.payload || typeof err.payload !== 'object') {
    return
  }
  const errors = (err.payload as { errors?: unknown }).errors
  if (errors && typeof errors === 'object') {
    fieldErrors.value = errors as Record<string, string[]>
  }
}

async function submit(): Promise<void> {
  saving.value = true
  formError.value = ''
  fieldErrors.value = {}
  try {
    if (editing.value) {
      await api.update(slug.value, active.value, editing.value.id, payload(), {
        token: lock.token.value,
        version: lock.version.value,
      })
    } else {
      await api.create(slug.value, active.value, payload())
    }
    statusText.value = t('listsSaved')
    await closeEditor()
    await load()
    statusText.value = t('listsSaved')
  } catch (err) {
    takeFieldErrors(err)
    formError.value = describe(err)
  } finally {
    saving.value = false
  }
}

async function deleteEditing(): Promise<void> {
  if (!editing.value || !canDelete.value) {
    return
  }
  deleting.value = true
  formError.value = ''
  fieldErrors.value = {}
  try {
    await api.remove(slug.value, active.value, editing.value.id, {
      token: lock.token.value,
      version: lock.version.value,
    })
    statusText.value = t('listsDeleted')
    await closeEditor()
    await load()
    statusText.value = t('listsDeleted')
  } catch (err) {
    takeFieldErrors(err)
    formError.value = describe(err)
  } finally {
    deleting.value = false
  }
}

async function select(kind: ReferenceListKind): Promise<void> {
  await closeEditor()
  active.value = kind
  void router.replace({ query: { ...route.query, tab: kind } })
  await load()
}

function fieldMessage(name: string): string {
  return fieldErrors.value[name]?.[0] ?? ''
}

watch(
  () => route.query.tab,
  (tab, previous) => {
    if (typeof tab !== 'string') {
      void closeEditor()
      return
    }
    if (tab === active.value) {
      if (typeof previous !== 'string') void load()
      return
    }
    if (visibleTabs.value.some((entry) => entry.kind === tab)) {
      void select(tab as ReferenceListKind)
    }
  },
)

onMounted(async () => {
  void companyFeatures.load().then(async () => {
    if (!allLists.value && !visibleTabs.value.some((tab) => tab.kind === active.value)) {
      await select(visibleTabs.value[0]?.kind ?? 'payment-terms')
    }
  })
  if (!allLists.value) await load()
})
</script>

<template>
  <AppShell>
    <SettingsLayout>
    <section v-if="allLists" class="max-w-3xl">
      <h2 class="text-base font-semibold">All lists</h2>
      <p class="mt-1 text-sm text-muted-foreground">Every list your company uses.</p>
      <ul class="mt-5 divide-y divide-border overflow-hidden rounded-lg border border-border" data-testid="all-lists">
        <li v-for="entry in listDirectory" :key="entry.label" class="px-4 py-3">
          <RouterLink :to="entry.to" class="text-sm font-medium text-accent-content hover:underline">{{ entry.label }}</RouterLink>
          <p class="mt-0.5 text-sm text-muted-foreground">{{ entry.description }}</p>
        </li>
        <li class="px-4 py-3">
          <RouterLink :to="`/${slug}/settings/lists/other-names`" class="text-sm font-medium text-accent-content hover:underline">Other names</RouterLink>
          <p class="mt-0.5 text-sm text-muted-foreground">One-time payees for checks and expenses who aren’t vendors, customers or employees.</p>
        </li>
        <li class="px-4 py-3">
          <RouterLink :to="`/${slug}/settings/lists/form-styles`" class="text-sm font-medium text-accent-content hover:underline">Form styles</RouterLink>
          <p class="mt-0.5 text-sm text-muted-foreground">Named invoice templates with logo, accent color and footer overrides.</p>
        </li>
        <li v-if="companyFeatures.enabled('features_membership')" class="px-4 py-3">
          <RouterLink :to="`/${slug}/settings/lists/membership-levels`" class="text-sm font-medium text-accent-content hover:underline">Membership levels</RouterLink>
          <p class="mt-0.5 text-sm text-muted-foreground">Membership tiers and the default dues billed to members.</p>
        </li>
      </ul>
    </section>
    <template v-else>
    <RouterLink :to="`/${slug}/settings/lists`" class="inline-flex items-center gap-1 text-sm font-medium text-accent-content hover:underline">
      <UiIcon name="chevron-left" /> All lists
    </RouterLink>
    <div class="mt-2 flex flex-wrap items-start justify-between gap-4">
      <div>
        <h2 class="text-base font-semibold">{{ t(tabs.find(tab => tab.kind === active)?.labelKey ?? 'listsTitle') }}</h2>
        <p class="mt-1 max-w-2xl text-sm text-muted-foreground">{{ listDescriptions[active] }}</p>
      </div>
      <div class="flex flex-wrap items-center gap-2">
        <a
          v-if="companyFeatures.enabled('features_membership')"
          :href="`/${slug}/settings/lists/membership-levels`"
          class="ui-button ui-button-outline"
          data-testid="membership-levels-link"
        >
          {{ t('membershipLevelsTitle') }}
        </a>
        <button
          v-if="active !== 'items'"
          type="button"
          class="ui-button ui-button-primary"
          data-testid="list-new"
          :disabled="loading || saving"
          @click="openCreate"
        >
          <UiIcon name="plus" /> {{ t('listsNew') }}
        </button>
      </div>
    </div>

    <div class="mt-4 space-y-3">
      <Notice v-if="loadError" kind="error" :message="loadError" />
      <Notice v-if="formError && !editorOpen" kind="error" :message="formError" />
      <Notice v-if="statusText" kind="status" :message="statusText" />
      <div
        v-if="lock.blocked.value || lock.state.value === 'lost'"
        class="rounded-lg border border-warning bg-warning-bg px-4 py-3 text-sm text-warning-foreground"
        data-testid="list-lock-banner"
      >
        <p class="font-medium">{{ t('editLockHeldTitle') }}</p>
        <p class="mt-1">{{ lock.message.value || t('editLockExpired') }}</p>
        <button
          v-if="lock.blocked.value"
          type="button"
          class="ui-button ui-button-outline ui-button-sm mt-3"
          data-testid="list-take-over"
          @click="takeOver"
        >
          {{ t('editLockTakeOver') }}
        </button>
      </div>
    </div>

    <div class="mt-5 flex flex-wrap gap-1 border-b border-border pb-3" role="tablist" data-testid="list-tabs">
      <button
        v-for="tab in visibleTabs"
        :key="tab.kind"
        type="button"
        role="tab"
        :aria-selected="active === tab.kind"
        class="ui-tab"
        :data-testid="`list-tab-${tab.kind}`"
        @click="select(tab.kind)"
      >
        {{ t(tab.labelKey) }}
      </button>
    </div>

    <UiModal :open="editorOpen" :label="editorTitle" class="max-w-lg" @close="closeEditor">
    <form
      v-if="editorOpen"
      class="space-y-5 p-6"
      data-testid="list-editor"
      @submit.prevent="submit"
    >
      <h2 class="text-lg font-semibold">{{ editorTitle }}</h2>
      <Notice v-if="formError" kind="error" :message="formError" />

      <div class="mt-4 grid gap-4 sm:grid-cols-2">
        <div v-if="active !== 'tax-codes'">
          <div v-if="active === 'tax-agencies'" class="sm:col-span-2">
            <label class="text-sm font-medium" for="list-authority">{{ t('listsKnownAuthority') }}</label>
            <select
              id="list-authority"
              v-model="authorityKey"
              data-testid="list-authority"
              class="ui-field mt-1"
              @change="applyAuthority"
            >
              <option value="">{{ t('listsCustomAuthority') }}</option>
              <option v-for="entry in authorities" :key="entry.key" :value="entry.key">
                {{ entry.name }}
              </option>
            </select>
          </div>
          <label class="text-sm font-medium" for="list-name">{{ t('listsFieldName') }}</label>
          <input
            id="list-name"
            v-model="form.name"
            class="ui-field mt-1"
            type="text"
            autocomplete="off"
            data-testid="list-field-name"
          />
          <p v-if="fieldMessage('name')" class="mt-1 text-sm text-red-700">{{ fieldMessage('name') }}</p>
        </div>

        <div v-if="active === 'funds'">
          <label class="text-sm font-medium" for="list-fund-type">{{ t('listsColumnFundType') }}</label>
          <select
            id="list-fund-type"
            v-model="form.fundType"
            class="ui-field mt-1"
            data-testid="list-field-fund-type"
          >
            <option value="general">{{ t('listsFundTypeGeneral') }}</option>
            <option value="restricted">{{ t('listsFundTypeRestricted') }}</option>
            <option value="endowment">{{ t('listsFundTypeEndowment') }}</option>
          </select>
          <p v-if="fieldMessage('fund_type')" class="mt-1 text-sm text-red-700">
            {{ fieldMessage('fund_type') }}
          </p>
        </div>

        <div v-if="active === 'payment-terms'">
          <label class="text-sm font-medium" for="list-days">{{ t('listsColumnDays') }}</label>
          <input
            id="list-days"
            v-model.number="form.days"
            class="ui-field mt-1"
            type="number"
            min="0"
            max="365"
          />
          <p v-if="fieldMessage('days')" class="mt-1 text-sm text-red-700">{{ fieldMessage('days') }}</p>
        </div>

        <div v-if="active === 'tax-codes'">
          <label class="text-sm font-medium" for="list-code">{{ t('listsColumnCode') }}</label>
          <input
            id="list-code"
            v-model="form.code"
            class="ui-field mt-1 font-mono uppercase"
            type="text"
          />
          <p v-if="fieldMessage('code')" class="mt-1 text-sm text-red-700">{{ fieldMessage('code') }}</p>
        </div>
        <div v-if="active === 'tax-codes'">
          <label class="text-sm font-medium" for="list-code-name">{{ t('listsFieldName') }}</label>
          <input
            id="list-code-name"
            v-model="form.name"
            class="ui-field mt-1"
            type="text"
          />
          <p v-if="fieldMessage('name')" class="mt-1 text-sm text-red-700">{{ fieldMessage('name') }}</p>
        </div>
        <div v-if="active === 'tax-codes'">
          <label class="text-sm font-medium" for="list-rate">{{ t('listsFieldRatePercent') }}</label>
          <input
            id="list-rate"
            v-model="form.rate"
            class="ui-field mt-1 font-mono"
            type="text"
            inputmode="decimal"
            placeholder="5"
          />
          <p v-if="fieldMessage('rate_basis_points')" class="mt-1 text-sm text-red-700">
            {{ fieldMessage('rate_basis_points') }}
          </p>
        </div>
        <div v-if="active === 'tax-codes'">
          <label class="text-sm font-medium" for="list-agency">{{ t('listsTaxAgency') }}</label>
          <select
            id="list-agency"
            v-model.number="form.agencyId"
            class="ui-field mt-1"
          >
            <option :value="0">{{ t('listsNone') }}</option>
            <option v-for="agency in agencies" :key="agency.id" :value="agency.id">
              {{ agency.name }}
            </option>
          </select>
          <p v-if="fieldMessage('agency_id')" class="mt-1 text-sm text-red-700">{{ fieldMessage('agency_id') }}</p>
        </div>
        <div v-if="active === 'tax-codes'">
          <label class="text-sm font-medium" for="list-applies">{{ t('listsAppliesTo') }}</label>
          <select
            id="list-applies"
            v-model="form.appliesTo"
            class="ui-field mt-1"
          >
            <option value="both">{{ t('listsAppliesBoth') }}</option>
            <option value="sale_only">{{ t('listsAppliesSale') }}</option>
            <option value="purchase_only">{{ t('listsAppliesPurchase') }}</option>
          </select>
        </div>

        <div v-if="active === 'tax-agencies'">
          <label class="text-sm font-medium" for="list-registration">{{ t('listsRegistration') }}</label>
          <input
            id="list-registration"
            v-model="form.registration"
            class="ui-field mt-1 font-mono"
            type="text"
          />
          <p v-if="fieldMessage('registration_number')" class="mt-1 text-sm text-red-700">
            {{ fieldMessage('registration_number') }}
          </p>
        </div>
        <div v-if="active === 'tax-agencies'">
          <label class="text-sm font-medium" for="list-payable">{{ t('listsPayableAccount') }}</label>
          <select
            id="list-payable"
            v-model.number="form.payableAccountId"
            class="ui-field mt-1"
          >
            <option :value="0">{{ t('listsSelectAccount') }}</option>
            <option v-for="account in payableAccountOptions" :key="account.id" :value="account.id">
              {{ account.code }} — {{ account.name }}
            </option>
          </select>
          <p v-if="fieldMessage('payable_account_id')" class="mt-1 text-sm text-red-700">
            {{ fieldMessage('payable_account_id') }}
          </p>
        </div>

        <div v-if="active === 'item-categories'">
          <label class="text-sm font-medium" for="list-parent-category">{{ t('listsParentCategory') }}</label>
          <select
            id="list-parent-category"
            v-model.number="form.parentId"
            data-testid="list-parent-category"
            class="ui-field mt-1"
          >
            <option :value="0">{{ t('listsNone') }}</option>
            <option v-for="category in categoryOptions" :key="category.id" :value="category.id">
              {{ category.name }}
            </option>
          </select>
          <p v-if="fieldMessage('parent_id')" class="mt-1 text-sm text-red-700">
            {{ fieldMessage('parent_id') }}
          </p>
        </div>
        <div v-if="active === 'asset-categories'" class="sm:col-span-2">
          <label class="text-sm font-medium" for="list-description">{{ t('listsDescription') }}</label>
          <textarea
            id="list-description"
            v-model="form.description"
            class="ui-field mt-1"
            rows="2"
          />
        </div>
        <div v-if="active === 'asset-categories'">
          <label class="text-sm font-medium" for="list-asset-account">{{ t('listsDefaultAssetAccount') }}</label>
          <select
            id="list-asset-account"
            v-model.number="form.assetAccountId"
            class="ui-field mt-1"
          >
            <option :value="0">{{ t('listsNone') }}</option>
            <option v-for="account in assetAccountOptions" :key="account.id" :value="account.id">
              {{ account.code }} — {{ account.name }}
            </option>
          </select>
        </div>
        <div v-if="active === 'asset-categories'">
          <label class="text-sm font-medium" for="list-accum-account">{{ t('listsAccumulatedAccount') }}</label>
          <select
            id="list-accum-account"
            v-model.number="form.accumAccountId"
            class="ui-field mt-1"
          >
            <option :value="0">{{ t('listsNone') }}</option>
            <option v-for="account in accumAccountOptions" :key="account.id" :value="account.id">
              {{ account.code }} — {{ account.name }}
            </option>
          </select>
        </div>
        <div v-if="active === 'asset-categories'">
          <label class="text-sm font-medium" for="list-expense-account">{{ t('listsDepreciationAccount') }}</label>
          <select
            id="list-expense-account"
            v-model.number="form.expenseAccountId"
            class="ui-field mt-1"
          >
            <option :value="0">{{ t('listsNone') }}</option>
            <option v-for="account in expenseAccountOptions" :key="account.id" :value="account.id">
              {{ account.code }} — {{ account.name }}
            </option>
          </select>
        </div>
        <div v-if="active === 'asset-categories'">
          <label class="text-sm font-medium" for="list-useful-life">{{ t('listsUsefulLife') }}</label>
          <input
            id="list-useful-life"
            v-model.number="form.usefulLife"
            class="ui-field mt-1"
            type="number"
            min="1"
            max="1200"
          />
        </div>
      </div>

      <div class="mt-4 flex flex-wrap items-center gap-5">
        <label class="inline-flex items-center gap-2 text-sm">
          <input v-model="form.isActive" type="checkbox" data-testid="list-field-active" />
          {{ t('listsActive') }}
        </label>
        <label v-if="active === 'payment-methods'" class="inline-flex items-center gap-2 text-sm">
          <input v-model="form.isCheque" type="checkbox" />
          {{ t('listsCheque') }}
        </label>
        <label v-if="active === 'payment-methods'" class="inline-flex items-center gap-2 text-sm">
          <input v-model="form.isCard" type="checkbox" />
          {{ t('listsCard') }}
        </label>
        <label v-if="active === 'tax-codes'" class="inline-flex items-center gap-2 text-sm">
          <input v-model="form.isRecoverable" type="checkbox" />
          {{ t('listsColumnRecoverable') }}
        </label>
      </div>

      <div class="flex justify-end gap-2 pt-2">
        <button
          v-if="canDelete"
          type="button"
          class="ui-button ui-button-danger ui-button-sm mr-auto"
          data-testid="list-delete"
          :disabled="saving || deleting"
          @click="deleteEditing"
        >
          <UiIcon name="trash" /> {{ deleting ? t('working') : t('listsDelete') }}
        </button>
        <button
          type="button"
          class="ui-button ui-button-ghost"
          data-testid="list-cancel"
          @click="closeEditor"
        >
          {{ t('listsCancel') }}
        </button>
        <button
          type="submit"
          class="ui-button ui-button-primary"
          data-testid="list-save"
          :disabled="saving"
        >
          {{ t('listsSave') }}
        </button>
      </div>
    </form>
    </UiModal>

    <ListCsvImport v-if="importableList" :key="`${slug}:${importableList}`" :slug="slug" :list="importableList" @imported="imported" />
    <InventoryView v-if="active === 'items'" :key="`${slug}:${itemImportVersion}`" catalog-only :locks="locks" />

    <p v-else-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('listsLoading') }}</p>
    <p
      v-else-if="!rows.length"
      class="ui-card mt-6 bg-card px-4 py-6 text-sm text-muted-foreground"
      data-testid="list-empty"
    >
      {{ t('listsEmpty') }}
    </p>
    <div v-else class="mt-6 overflow-x-auto rounded-lg border border-border bg-card">
      <table class="ui-table w-full text-left text-sm" data-testid="list-table">
        <thead class="bg-muted">
          <tr>
            <th class="px-4 py-2 font-medium">{{ t('listsColumnName') }}</th>
            <th v-if="active === 'payment-terms'" class="whitespace-nowrap px-4 py-2 font-medium">
              {{ t('listsColumnDays') }}
            </th>
            <th v-if="active === 'tax-codes'" class="whitespace-nowrap px-4 py-2 font-medium">
              {{ t('listsColumnRate') }}
            </th>
            <th v-if="active === 'tax-codes'" class="px-4 py-2 font-medium">
              {{ t('listsTaxAgency') }}
            </th>
            <th v-if="active === 'tax-codes'" class="whitespace-nowrap px-4 py-2 font-medium">
              {{ t('listsColumnRecoverable') }}
            </th>
            <th v-if="active === 'funds'" class="px-4 py-2 font-medium">
              {{ t('listsColumnFundType') }}
            </th>
            <th class="whitespace-nowrap px-4 py-2 font-medium">{{ t('listsColumnStatus') }}</th>
            <th class="px-4 py-2"></th>
          </tr>
        </thead>
        <tbody class="divide-y divide-border">
          <tr v-for="row in displayRows" :key="row.key">
            <td class="px-4 py-2 font-medium">
              <span v-if="row.code" class="font-mono">{{ row.code }} — </span>{{ row.name }}
            </td>
            <td v-if="active === 'payment-terms'" class="whitespace-nowrap px-4 py-2 tabular-nums">{{ row.days }}</td>
            <td v-if="active === 'tax-codes'" class="whitespace-nowrap px-4 py-2 font-mono tabular-nums">
              {{ row.rate }}
            </td>
            <td v-if="active === 'tax-codes'" class="px-4 py-2">{{ row.agency }}</td>
            <td v-if="active === 'tax-codes'" class="whitespace-nowrap px-4 py-2">{{ row.recoverable }}</td>
            <td v-if="active === 'funds'" class="px-4 py-2">{{ row.fundType }}</td>
            <td class="whitespace-nowrap px-4 py-2">
              <UiBadge :tone="row.status === t('listsActive') ? 'positive' : 'neutral'">{{ row.status }}</UiBadge>
            </td>
            <td class="whitespace-nowrap px-4 py-2 text-right">
              <button
                v-if="canEdit"
                type="button"
                class="ui-button ui-button-ghost ui-button-sm"
                :data-testid="`list-edit-${row.row.id}`"
                @click="openEdit(row.row)"
              >
                <UiIcon name="pencil" /> {{ t('listsEdit') }}
              </button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    </template>
    </SettingsLayout>
  </AppShell>
</template>
