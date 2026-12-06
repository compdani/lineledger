<script setup lang="ts">
import { documentStatusLabel } from '@/format'
import AttachmentsPanel from '@/components/AttachmentsPanel.vue'
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import {
  accountingApi,
  centsToDecimalString,
  formatCents,
  parseDecimalToCents,
  todayDateString,
  type AccountingApi,
  type AccountSummary,
} from '@/accounting/api'
import { companyBySlug } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import type { EditLocksApi } from '@/editlock/api'
import { useServerEditLock } from '@/editlock/useEditLock'
import {
  ReportsApiError,
  reportsApi,
  type AssetCategory,
  type AssetResult,
  type AssetSummary,
  type AssetSourcePrefill,
  type AssetSourceLineType,
  type AssetSourceType,
  type AssetWritePayload,
  type DepreciationDraft,
  type ReportsApi,
} from '@/reports/api'

const props = defineProps<{
  api?: ReportsApi
  accounts?: Pick<AccountingApi, 'listAllAccounts'>
  locks?: EditLocksApi
}>()

const api = props.api ?? reportsApi
const ledger = props.accounts ?? accountingApi
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const me = computed(() => cachedMe('staff'))
const company = computed(() => (me.value ? companyBySlug(me.value, slug.value) : undefined))
const buttonClass = 'rounded-md border border-border bg-card px-3 py-2 text-sm font-medium disabled:opacity-60'

const assets = ref<AssetSummary[]>([])
const listMeta = ref<{ page: number; per_page: number; total: number; total_pages: number } | null>(null)
const search = ref(typeof route.query.q === 'string' ? route.query.q : '')
const statusFilter = ref(typeof route.query.status === 'string' ? route.query.status : '')
const categoryFilter = ref(
  typeof route.query.cat === 'string' && /^\d+$/.test(route.query.cat) ? Number(route.query.cat) : 0,
)
const showInactive = ref(route.query.inactive === '1')
const sortField = ref(typeof route.query.sort === 'string' ? route.query.sort : 'asset_no')
const sortDir = ref<'asc' | 'desc'>(route.query.dir === 'desc' ? 'desc' : 'asc')
const listPage = ref(
  typeof route.query.page === 'string' && Number.isInteger(Number(route.query.page)) && Number(route.query.page) > 0
    ? Number(route.query.page)
    : 1,
)
const accounts = ref<AccountSummary[]>([])
const categories = ref<AssetCategory[]>([])
const depreciationDrafts = ref<DepreciationDraft[]>([])
const detail = ref<AssetResult | null>(null)
const mode = computed(() => String(route.name))
const formMode = computed(
  () => mode.value === 'accounting-assets-create' || mode.value === 'accounting-assets-edit',
)
const showMode = computed(() => mode.value === 'accounting-assets-show')
const editingAsset = ref<AssetResult | null>(null)
const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const statusText = ref('')

const lock = useServerEditLock({
  locks: props.locks,
  onError: (err) => {
    errorText.value = err instanceof Error ? err.message : t('assetsUnexpectedError')
  },
})
const pendingAsset = ref<AssetSummary | null>(null)
const pendingAction = ref<'depreciate' | 'dispose' | null>(null)

const formOpen = ref(false)
const formName = ref('')
const formNumber = ref('')
const formAcquired = ref(todayDateString())
const formInService = ref('')
const formCost = ref('')
const formSalvage = ref('')
const formLife = ref('')
const formAssetAccount = ref<number | null>(null)
const formAccumAccount = ref<number | null>(null)
const formExpenseAccount = ref<number | null>(null)
const formDescription = ref('')
const formSerial = ref('')
const formLocation = ref('')
const formCategory = ref<number | null>(null)
const formAuto = ref(false)
const formStatus = ref('in-service')
const formDisposedAt = ref('')
const formDisposalNotes = ref('')
const formNotes = ref('')
const formActive = ref(true)
const formError = ref('')
const source = ref<AssetSourcePrefill | null>(null)
const sourceLine = ref<{ type: AssetSourceLineType; id: number } | null>(null)
const formSource = computed(() => editingAsset.value ?? source.value)

function sourceName(type: AssetSourceType): string {
  return { bill: 'Bill', cheque: 'Check', journal_entry: 'Journal entry' }[type]
}

function sourceLink(type: AssetSourceType, id: number) {
  const company = slug.value
  if (type === 'journal_entry') {
    return { name: 'accounting-journals', params: { company, entry: id } }
  }
  return { name: type === 'bill' ? 'purchases-bills-show' : 'cheques-show', params: { company, id } }
}

const depreciationAsset = ref<AssetSummary | null>(null)
const depreciationPeriod = ref(todayDateString().slice(0, 7))
const depreciationError = ref('')

const disposalAsset = ref<AssetSummary | null>(null)
const disposalDate = ref(todayDateString())
const disposalProceeds = ref('')
const disposalProceedsAccount = ref<number | null>(null)
const disposalGainLossAccount = ref<number | null>(null)
const disposalMemo = ref('')
const disposalError = ref('')

const selectableAccounts = computed(() =>
  [...accounts.value].sort(
    (a, b) =>
      a.code.localeCompare(b.code, undefined, { numeric: true }) ||
      a.name.localeCompare(b.name) ||
      a.id - b.id,
  ),
)

const assetAccounts = computed(() =>
  selectableAccounts.value.filter((account) => account.type === 'asset' && account.active),
)

const expenseAccounts = computed(() =>
  selectableAccounts.value.filter((account) => account.type === 'expense' && account.active),
)

function accountOptionLabel(account: AccountSummary): string {
  return `${account.code} — ${account.name}`
}

function preferredAssetAccountId(): number | null {
  const fixed = assetAccounts.value.find((account) => account.subtype === 'fixed_asset')
  return (fixed ?? assetAccounts.value[0])?.id ?? null
}

function preferredExpenseAccountId(): number | null {
  return expenseAccounts.value[0]?.id ?? null
}

function describe(err: unknown): string {
  if (err instanceof ReportsApiError) {
    if (err.status === 0) {
      return t('assetsNetworkError')
    }
    return err.message || t('assetsUnexpectedError')
  }
  if (err instanceof Error && err.message) {
    return err.message
  }
  return t('assetsUnexpectedError')
}

async function perform(fn: () => Promise<void>): Promise<boolean> {
  if (busy.value) {
    return false
  }
  busy.value = true
  errorText.value = ''
  statusText.value = ''
  try {
    await fn()
    return true
  } catch (err) {
    errorText.value = describe(err)
    return false
  } finally {
    busy.value = false
  }
}

function netBookValue(asset: AssetSummary): number {
  return asset.cost_cents - asset.accumulated_depreciation_cents
}

function statusLabel(status: string): string {
  switch (status) {
    case 'active':
      return t('assetsStatusActive')
    case 'in-service':
      return t('assetsStatusInService')
    case 'fully_depreciated':
      return t('assetsStatusFullyDepreciated')
    case 'disposed':
      return t('assetsStatusDisposed')
    case 'sold':
      return t('assetsStatusSold')
    case 'lost':
      return t('assetsStatusLost')
    default:
      return status
  }
}

function statusClass(status: string): string {
  switch (status) {
    case 'active':
    case 'in-service':
      return 'bg-positive-bg text-positive'
    case 'disposed':
      return 'bg-muted text-muted-foreground'
    default:
      return 'border border-border bg-card'
  }
}

function assetQuery(): Record<string, string> {
  const query: Record<string, string> = {}
  if (search.value.trim()) query.q = search.value.trim()
  if (statusFilter.value) query.status = statusFilter.value
  if (categoryFilter.value) query.cat = String(categoryFilter.value)
  if (showInactive.value) query.inactive = '1'
  if (sortField.value !== 'asset_no') query.sort = sortField.value
  if (sortDir.value !== 'asc') query.dir = sortDir.value
  if (listPage.value > 1) query.page = String(listPage.value)
  return query
}

async function refreshAssets(): Promise<void> {
  const page = await api.listAssets(slug.value, {
    q: search.value.trim() || undefined,
    status: statusFilter.value || undefined,
    category: categoryFilter.value || undefined,
    inactive: showInactive.value || undefined,
    sort: sortField.value,
    dir: sortDir.value,
    page: listPage.value,
    per_page: 25,
  })
  assets.value = page.items
  listMeta.value = page.meta ?? null
}

function applyAssetFilters(): void {
  listPage.value = 1
  void router.replace({ query: assetQuery() })
  void refreshAssets()
}

function sortAssets(field: string): void {
  if (sortField.value === field) {
    sortDir.value = sortDir.value === 'asc' ? 'desc' : 'asc'
  } else {
    sortField.value = field
    sortDir.value = 'asc'
  }
  listPage.value = 1
  void router.replace({ query: assetQuery() })
  void refreshAssets()
}

function changeAssetPage(page: number): void {
  listPage.value = Math.max(1, page)
  void router.replace({ query: assetQuery() })
  void refreshAssets()
}

async function loadInitial(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    const [accountList, categoryPage, draftPage] = await Promise.all([
      ledger.listAllAccounts(slug.value),
      api.listAssetCategories(slug.value),
      api.listDepreciationDrafts(slug.value),
    ])
    accounts.value = accountList
    categories.value = categoryPage.items
    depreciationDrafts.value = draftPage.items
    await refreshAssets()
    if (showMode.value || formMode.value) {
      const id = Number(route.params.id)
      if (Number.isSafeInteger(id) && id > 0) {
        const record = await api.getAsset(slug.value, id)
        detail.value = record
        if (formMode.value) populateForm(record)
      } else if (mode.value === 'accounting-assets-create') {
        openCreate()
        await prefillAssetFromSource()
      }
    }
  } catch (err) {
    loadError.value = describe(err)
  } finally {
    loading.value = false
  }
}

function populateForm(asset: AssetResult): void {
  editingAsset.value = asset
  errorText.value = ''
  statusText.value = ''
  formName.value = asset.name
  formNumber.value = asset.asset_no
  formAcquired.value = asset.acquired_date
  formInService.value = asset.in_service_date
  formCost.value = centsToDecimalString(asset.cost_cents)
  formSalvage.value = centsToDecimalString(asset.salvage_value_cents)
  formLife.value = String(asset.useful_life_months || '')
  formAssetAccount.value = asset.asset_account_id
  formAccumAccount.value = asset.accum_depreciation_account_id
  formExpenseAccount.value = asset.depreciation_expense_account_id
  formDescription.value = asset.description ?? ''
  formSerial.value = asset.serial_number ?? ''
  formLocation.value = asset.location ?? ''
  formCategory.value = asset.asset_category_id ?? null
  formAuto.value = asset.auto_depreciate
  formStatus.value = ['active', 'fully_depreciated'].includes(asset.status) ? 'in-service' : asset.status
  formDisposedAt.value = asset.disposed_at ?? ''
  formDisposalNotes.value = asset.disposal_notes ?? ''
  formNotes.value = asset.notes ?? ''
  formActive.value = asset.is_active
  formError.value = ''
  formOpen.value = true
}

async function prefillAssetFromSource(): Promise<void> {
  const { source_type: type, source_id: raw } = route.query
  const id = typeof raw === 'string' && /^\d+$/.test(raw) ? Number(raw) : 0
  if ((type !== 'bill_line' && type !== 'cheque_line' && type !== 'journal_line') ||
    !Number.isSafeInteger(id) || id <= 0) return

  try {
    const prefill = await api.getAssetSourcePrefill(slug.value, type, id)
    source.value = prefill
    sourceLine.value = { type, id }
    formName.value = prefill.name
    formDescription.value = prefill.description
    formAssetAccount.value = prefill.asset_account_id
    formAcquired.value = prefill.acquired_date
    formCost.value = centsToDecimalString(prefill.cost_cents)
  } catch (err) {
    if (!(err instanceof ReportsApiError && err.status === 404)) throw err
  }
}

function openCreate(): void {
  source.value = null
  sourceLine.value = null
  editingAsset.value = null
  errorText.value = ''
  statusText.value = ''
  formName.value = ''
  formNumber.value = ''
  formAcquired.value = todayDateString()
  formInService.value = ''
  formCost.value = ''
  formSalvage.value = ''
  formLife.value = ''
  formAssetAccount.value = null
  formAccumAccount.value = null
  formExpenseAccount.value = null
  formDescription.value = ''
  formSerial.value = ''
  formLocation.value = ''
  formCategory.value = null
  formAuto.value = false
  formStatus.value = 'in-service'
  formDisposedAt.value = ''
  formDisposalNotes.value = ''
  formNotes.value = ''
  formActive.value = true
  formError.value = ''
  formOpen.value = true
}

function applyCategoryDefaults(): void {
  const category = categories.value.find((row) => row.id === formCategory.value)
  if (!category) return
  if (!formAssetAccount.value && category.asset_account_id) formAssetAccount.value = category.asset_account_id
  if (!formAccumAccount.value && category.accum_depreciation_account_id) formAccumAccount.value = category.accum_depreciation_account_id
  if (!formExpenseAccount.value && category.depreciation_expense_account_id) formExpenseAccount.value = category.depreciation_expense_account_id
  if (!formLife.value && category.default_useful_life_months) formLife.value = String(category.default_useful_life_months)
}

function closeForm(): void {
  formOpen.value = false
  formError.value = ''
  editingAsset.value = null
  if (formMode.value) {
    void router.push({ name: 'accounting-assets', params: { company: slug.value } })
  }
}

function buildPayload(): AssetWritePayload | null {
  formError.value = ''
  if (!formName.value.trim()) {
    formError.value = t('assetsRequiredName')
    return null
  }
  if (
    !formAssetAccount.value ||
    (formAuto.value && (!formAccumAccount.value || !formExpenseAccount.value))
  ) {
    formError.value = t('assetsRequiredAccounts')
    return null
  }
  const acquired = formAcquired.value.trim()
  const inService = formInService.value.trim()
  if (
    !/^\d{4}-\d{2}-\d{2}$/.test(acquired) ||
    (inService !== '' && !/^\d{4}-\d{2}-\d{2}$/.test(inService))
  ) {
    formError.value = t('assetsRequiredDate')
    return null
  }
  const cost = parseDecimalToCents(formCost.value)
  const salvage = formSalvage.value.trim() === '' ? 0 : parseDecimalToCents(formSalvage.value)
  const life = Number(String(formLife.value).trim())
  if (cost === null || cost <= 0 || salvage === null || salvage < 0 || cost < salvage) {
    formError.value = t('assetsInvalidAmount')
    return null
  }
  if (!Number.isInteger(life) || (formAuto.value && life <= 0) || life < 0 || life > 1200) {
    formError.value = t('assetsRequiredLife')
    return null
  }
  if (['disposed', 'sold', 'lost'].includes(formStatus.value) && !/^\d{4}-\d{2}-\d{2}$/.test(formDisposedAt.value.trim())) {
    formError.value = t('assetsRequiredDisposalDate')
    return null
  }
  const payload: AssetWritePayload = {
    name: formName.value.trim(),
    asset_account_id: formAssetAccount.value,
    acquired_date: acquired,
    cost_cents: cost,
    salvage_value_cents: salvage,
    useful_life_months: life,
    auto_depreciate: formAuto.value,
    status: formStatus.value,
    is_active: formActive.value,
  }
  if (!editingAsset.value && sourceLine.value) {
    payload.source_line_type = sourceLine.value.type
    payload.source_line_id = sourceLine.value.id
  }
  if (formAccumAccount.value) payload.accum_depreciation_account_id = formAccumAccount.value
  if (formExpenseAccount.value) payload.depreciation_expense_account_id = formExpenseAccount.value
  if (formDescription.value.trim()) payload.description = formDescription.value.trim()
  if (formSerial.value.trim()) payload.serial_number = formSerial.value.trim()
  if (formLocation.value.trim()) payload.location = formLocation.value.trim()
  if (formCategory.value) payload.asset_category_id = formCategory.value
  if (formDisposedAt.value.trim()) payload.disposed_at = formDisposedAt.value.trim()
  if (formDisposalNotes.value.trim()) payload.disposal_notes = formDisposalNotes.value.trim()
  if (formNotes.value.trim()) payload.notes = formNotes.value.trim()
  if (formNumber.value.trim()) {
    payload.asset_no = formNumber.value.trim()
  }
  if (inService !== '') {
    payload.in_service_date = inService
  }
  return payload
}

async function saveAsset(): Promise<void> {
  const payload = buildPayload()
  if (!payload) {
    return
  }
  await perform(async () => {
    if (editingAsset.value) {
      const current = editingAsset.value
      const claimed = await lock.begin(slug.value, 'assets', current.record_id ?? '')
      if (!claimed) return
      try {
        const result = await api.updateAsset(
          slug.value,
          current.id,
          payload,
          lock.credentials.value,
        )
        statusText.value = t('assetsUpdated', { no: result.asset_no })
      } finally {
        await lock.release()
      }
      closeForm()
      await loadInitial()
      return
    }
    const result = await api.createAsset(slug.value, payload)
    statusText.value = t('assetsCreated', { no: result.asset_no })
    closeForm()
    await refreshAssets()
  })
}

async function changeAssetLifecycle(action: 'archive' | 'restore' | 'delete'): Promise<void> {
  const asset = detail.value
  if (!asset || (action === 'delete' && !window.confirm(`Delete asset "${asset.name}"?`))) return
  await perform(async () => {
    await api.changeAssetLifecycle(slug.value, asset.id, action)
    if (action === 'delete') {
      await router.push({ name: 'accounting-assets', params: { company: slug.value } })
    } else {
      detail.value = await api.getAsset(slug.value, asset.id)
      statusText.value = action === 'archive' ? 'Asset archived.' : 'Asset restored.'
    }
  })
}

async function openDepreciation(asset: AssetSummary, leaseHeld = false): Promise<void> {
  if (!leaseHeld) {
    const claimed = await claimAssetLock(asset, 'depreciate')
    if (!claimed) {
      return
    }
  }
  disposalAsset.value = null
  errorText.value = ''
  statusText.value = ''
  depreciationError.value = ''
  depreciationAsset.value = asset
  depreciationPeriod.value = todayDateString().slice(0, 7)
}

function closeDepreciation(): void {
  depreciationAsset.value = null
  depreciationError.value = ''
  void lock.release()
}

async function postDepreciation(): Promise<void> {
  const asset = depreciationAsset.value
  if (!asset) {
    return
  }
  depreciationError.value = ''
  const period = depreciationPeriod.value.trim()
  if (!/^\d{4}-\d{2}$/.test(period)) {
    depreciationError.value = t('assetsRequiredPeriod')
    return
  }
  await perform(async () => {
    const result = await api.depreciateAsset(slug.value, asset.id, period, lock.credentials.value)
    statusText.value = result.already_posted
      ? t('assetsAlreadyPosted', { period: result.period })
      : t('assetsDepreciated', {
          amount: formatCents(result.amount_cents),
          period: result.period,
        })
    closeDepreciation()
    await refreshAssets()
  })
}

async function openDisposal(asset: AssetSummary, leaseHeld = false): Promise<void> {
  if (!leaseHeld) {
    const claimed = await claimAssetLock(asset, 'dispose')
    if (!claimed) {
      return
    }
  }
  depreciationAsset.value = null
  errorText.value = ''
  statusText.value = ''
  disposalError.value = ''
  disposalAsset.value = asset
  disposalDate.value = todayDateString()
  disposalProceeds.value = ''
  disposalProceedsAccount.value = preferredAssetAccountId()
  disposalGainLossAccount.value = preferredExpenseAccountId()
  disposalMemo.value = ''
}

function closeDisposal(): void {
  disposalAsset.value = null
  disposalError.value = ''
  void lock.release()
}

async function claimAssetLock(asset: AssetSummary, action: 'depreciate' | 'dispose'): Promise<boolean> {
  errorText.value = ''
  statusText.value = ''
  pendingAsset.value = asset
  pendingAction.value = action
  const claimed = await lock.begin(slug.value, 'assets', asset.record_id ?? '')
  if (!claimed) {
    return false
  }
  pendingAsset.value = null
  pendingAction.value = null
  return true
}

async function takeOverAssetLock(): Promise<void> {
  const asset = pendingAsset.value
  const action = pendingAction.value
  if (!asset || !action) {
    return
  }
  const claimed = await lock.takeOver(slug.value, 'assets', asset.record_id ?? '')
  if (!claimed) {
    return
  }
  pendingAsset.value = null
  pendingAction.value = null
  if (action === 'depreciate') {
    await openDepreciation(asset, true)
  } else {
    await openDisposal(asset, true)
  }
}

async function submitDisposal(): Promise<void> {
  const asset = disposalAsset.value
  if (!asset) {
    return
  }
  disposalError.value = ''
  if (!/^\d{4}-\d{2}-\d{2}$/.test(disposalDate.value.trim())) {
    disposalError.value = t('assetsRequiredDate')
    return
  }
  const proceeds =
    disposalProceeds.value.trim() === '' ? 0 : parseDecimalToCents(disposalProceeds.value)
  if (proceeds === null || proceeds < 0) {
    disposalError.value = t('assetsInvalidAmount')
    return
  }
  if (proceeds > 0 && !disposalProceedsAccount.value) {
    disposalError.value = t('assetsRequiredProceedsAccount')
    return
  }
  if (!disposalGainLossAccount.value) {
    disposalError.value = t('assetsRequiredGainLossAccount')
    return
  }
  await perform(async () => {
    const result = await api.disposeAsset(slug.value, asset.id, {
      disposal_date: disposalDate.value.trim(),
      proceeds_cents: proceeds,
      ...(disposalProceedsAccount.value
        ? { proceeds_account_id: disposalProceedsAccount.value }
        : {}),
      gain_loss_account_id: disposalGainLossAccount.value as number,
      ...(disposalMemo.value.trim() ? { memo: disposalMemo.value.trim() } : {}),
    }, lock.credentials.value)
    statusText.value = t('assetsDisposalDone', {
      name: result.asset.name || asset.name,
      amount: formatCents(result.gain_loss_cents),
    })
    closeDisposal()
    await refreshAssets()
  })
}

watch(
  () => route.params.company,
  () => {
    void loadInitial()
  },
)

onMounted(loadInitial)
</script>

<template>
  <AppShell>
    <div class="flex flex-wrap items-start justify-between gap-4">
      <div>
        <p v-if="company" class="text-sm text-muted-foreground">{{ company.name }}</p>
        <h1 class="mt-1 text-2xl leading-tight font-semibold tracking-tight">{{ detail && mode === 'accounting-assets-show' ? detail.name : formOpen ? (editingAsset ? 'Edit asset' : t('assetsNew')) : t('assetsTitle') }}</h1>
        <p v-if="!formOpen && mode !== 'accounting-assets-show'" class="mt-2 max-w-2xl text-sm text-muted-foreground">{{ t('assetsIntro') }}</p>
      </div>
      <button
        type="button"
        data-testid="new-asset"
        class="ui-button ui-button-primary"
        :disabled="busy"
        @click="openCreate"
      >
        {{ t('assetsNew') }}
      </button>
    </div>

    <div class="mt-4 space-y-3">
      <Notice v-if="loadError" kind="error" :message="loadError" />
      <Notice v-if="errorText" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />
      <div
        v-if="lock.blocked.value || lock.state.value === 'lost'"
        class="rounded-lg border border-amber-300 bg-amber-50 px-4 py-3 text-sm text-amber-900"
        data-testid="asset-lock-banner"
      >
        <p class="font-medium">{{ t('editLockHeldTitle') }}</p>
        <p class="mt-1">{{ lock.message.value || t('editLockExpired') }}</p>
        <button
          v-if="lock.blocked.value"
          type="button"
          class="mt-3 inline-flex h-9 items-center rounded-md border border-amber-400 px-3 text-sm font-medium"
          data-testid="asset-take-over"
          @click="takeOverAssetLock"
        >
          {{ t('editLockTakeOver') }}
        </button>
      </div>
    </div>

    <form
      v-if="formOpen"
      class="mt-6 space-y-6"
      data-testid="asset-form"
      @submit.prevent="saveAsset"
    >
      <p v-if="formSource?.source_type && formSource.source_id" class="mt-2 text-sm">
        Source <RouterLink class="underline" :to="sourceLink(formSource.source_type, formSource.source_id)">{{ sourceName(formSource.source_type) }} #{{ formSource.source_id }}</RouterLink>
      </p>
      <Notice v-if="formError" kind="error" :message="formError" class="mt-3" />
      <fieldset class="border-t border-border pt-3">
        <legend class="pr-3 text-sm font-semibold">Identification</legend>
        <div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
            <div>
              <label class="text-sm font-medium" for="asset-number">{{ t('assetsNumber') }}</label>
              <input
                id="asset-number"
                v-model="formNumber"
                data-testid="asset-number"
                class="ui-field mt-1 px-3 py-2"
                type="text"
                autocomplete="off"
                :placeholder="t('assetsNumberHint')"
              />
            </div>
            <div>
              <label class="text-sm font-medium" for="asset-name">{{ t('assetsName') }}</label>
              <input
                id="asset-name"
                v-model="formName"
                data-testid="asset-name"
                class="ui-field mt-1 px-3 py-2"
                type="text"
                autocomplete="off"
              />
            </div>
            <div>
              <label class="text-sm font-medium" for="asset-category">{{ t('assetsCategory') }}</label>
              <select
                id="asset-category"
                v-model.number="formCategory"
                @change="applyCategoryDefaults"
                data-testid="asset-category"
                class="ui-field mt-1 px-3 py-2"
              >
                <option :value="null">{{ t('assetsCategoryNone') }}</option>
                <option v-for="category in categories" :key="category.id" :value="category.id">
                  {{ category.name }}
                </option>
              </select>
            </div>
            <div class="sm:col-span-2">
              <label class="text-sm font-medium" for="asset-description">{{ t('assetsDescription') }}</label>
              <input
                id="asset-description"
                v-model="formDescription"
                data-testid="asset-description"
                class="ui-field mt-1 px-3 py-2"
                type="text"
              />
            </div>
        </div>
      </fieldset>
      <fieldset class="border-t border-border pt-3">
        <legend class="pr-3 text-sm font-semibold">Acquisition</legend>
        <div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
            <div>
              <label class="text-sm font-medium" for="asset-acquired">{{ t('assetsAcquiredDate') }}</label>
              <input
                id="asset-acquired"
                v-model="formAcquired"
                data-testid="asset-acquired"
                class="ui-field mt-1 px-3 py-2"
                type="date"
              />
            </div>
            <div>
              <label class="text-sm font-medium" for="asset-in-service">{{ t('assetsInServiceDate') }}</label>
              <input
                id="asset-in-service"
                v-model="formInService"
                data-testid="asset-in-service"
                class="ui-field mt-1 px-3 py-2"
                type="date"
              />
            </div>
            <div>
              <label class="text-sm font-medium" for="asset-cost">{{ t('assetsCost') }}</label>
              <input
                id="asset-cost"
                v-model="formCost"
                data-testid="asset-cost"
                class="ui-field mt-1 px-3 py-2 text-right font-mono"
                type="text"
                inputmode="decimal"
              />
            </div>
        </div>
      </fieldset>
      <fieldset class="border-t border-border pt-3">
        <legend class="pr-3 text-sm font-semibold">GL accounts</legend>
        <div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
            <div>
              <label class="text-sm font-medium" for="asset-account">{{ t('assetsAssetAccount') }}</label>
              <select
                id="asset-account"
                v-model.number="formAssetAccount"
                data-testid="asset-account"
                class="ui-field mt-1 px-3 py-2"
              >
                <option :value="null">{{ t('assetsAccountPlaceholder') }}</option>
                <option v-for="account in assetAccounts" :key="account.id" :value="account.id">
                  {{ accountOptionLabel(account) }}
                </option>
              </select>
            </div>
            <div>
              <label class="text-sm font-medium" for="asset-accum-account">{{ t('assetsAccumAccount') }}</label>
              <select
                id="asset-accum-account"
                v-model.number="formAccumAccount"
                data-testid="asset-accum-account"
                class="ui-field mt-1 px-3 py-2"
              >
                <option :value="null">{{ t('assetsAccountPlaceholder') }}</option>
                <option v-for="account in assetAccounts" :key="account.id" :value="account.id">
                  {{ accountOptionLabel(account) }}
                </option>
              </select>
            </div>
            <div>
              <label class="text-sm font-medium" for="asset-expense-account">{{ t('assetsExpenseAccount') }}</label>
              <select
                id="asset-expense-account"
                v-model.number="formExpenseAccount"
                data-testid="asset-expense-account"
                class="ui-field mt-1 px-3 py-2"
              >
                <option :value="null">{{ t('assetsAccountPlaceholder') }}</option>
                <option v-for="account in expenseAccounts" :key="account.id" :value="account.id">
                  {{ accountOptionLabel(account) }}
                </option>
              </select>
            </div>
        </div>
      </fieldset>
      <fieldset class="border-t border-border pt-3">
        <legend class="pr-3 text-sm font-semibold">Details</legend>
        <div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
            <div>
              <label class="text-sm font-medium" for="asset-serial">{{ t('assetsSerial') }}</label>
              <input
                id="asset-serial"
                v-model="formSerial"
                data-testid="asset-serial"
                class="ui-field mt-1 px-3 py-2"
                type="text"
              />
            </div>
            <div>
              <label class="text-sm font-medium" for="asset-location">{{ t('assetsLocation') }}</label>
              <input
                id="asset-location"
                v-model="formLocation"
                data-testid="asset-location"
                class="ui-field mt-1 px-3 py-2"
                type="text"
              />
            </div>
            <div class="sm:col-span-2">
              <label class="text-sm font-medium" for="asset-notes">{{ t('assetsNotes') }}</label>
              <input
                id="asset-notes"
                v-model="formNotes"
                data-testid="asset-notes"
                class="ui-field mt-1 px-3 py-2"
                type="text"
              />
            </div>
        </div>
      </fieldset>
      <fieldset class="border-t border-border pt-3">
        <legend class="pr-3 text-sm font-semibold">Depreciation</legend>
        <div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
            <div>
              <label class="text-sm font-medium" for="asset-life">{{ t('assetsUsefulLife') }}</label>
              <input
                id="asset-life"
                v-model="formLife"
                data-testid="asset-life"
                class="ui-field mt-1 px-3 py-2"
                type="number"
                min="1"
                max="1200"
              />
            </div>
            <div>
              <label class="text-sm font-medium" for="asset-salvage">{{ t('assetsSalvage') }}</label>
              <input
                id="asset-salvage"
                v-model="formSalvage"
                data-testid="asset-salvage"
                class="ui-field mt-1 px-3 py-2 text-right font-mono"
                type="text"
                inputmode="decimal"
              />
            </div>
            <label class="flex items-center gap-2 text-sm font-medium">
              <input v-model="formAuto" type="checkbox" data-testid="asset-auto" />
              {{ t('assetsAutoDepreciate') }}
            </label>
        </div>
      </fieldset>
      <fieldset class="border-t border-border pt-3">
        <legend class="pr-3 text-sm font-semibold">Status</legend>
        <div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
            <div>
              <label class="text-sm font-medium" for="asset-status">{{ t('assetsStatus') }}</label>
              <select
                id="asset-status"
                v-model="formStatus"
                data-testid="asset-status"
                class="ui-field mt-1 px-3 py-2"
              >
                <option value="disposed">{{ t('assetsStatusDisposed') }}</option>
                <option value="sold">{{ t('assetsStatusSold') }}</option>
                <option value="lost">{{ t('assetsStatusLost') }}</option>
                <option value="in-service">{{ t('assetsStatusInService') }}</option>
              </select>
            </div>
            <div v-if="formStatus !== 'in-service' || formDisposedAt || formDisposalNotes">
              <label class="text-sm font-medium" for="asset-disposed-at">{{ t('assetsDisposedAt') }}</label>
              <input
                id="asset-disposed-at"
                v-model="formDisposedAt"
                data-testid="asset-disposed-at"
                class="ui-field mt-1 px-3 py-2"
                type="date"
              />
            </div>
            <div v-if="formStatus !== 'in-service' || formDisposedAt || formDisposalNotes" class="sm:col-span-2">
              <label class="text-sm font-medium" for="asset-disposal-notes">{{ t('assetsDisposalNotes') }}</label>
              <input
                id="asset-disposal-notes"
                v-model="formDisposalNotes"
                data-testid="asset-disposal-notes"
                class="ui-field mt-1 px-3 py-2"
                type="text"
              />
            </div>
            <label class="flex items-center gap-2 text-sm font-medium">
              <input v-model="formActive" type="checkbox" data-testid="asset-active" />
              {{ t('assetsActive') }}
            </label>
        </div>
      </fieldset>
      <div class="flex flex-wrap justify-end gap-2">
        <button
          type="submit"
          data-testid="save-asset"
          class="ui-button ui-button-primary"
          :disabled="busy"
        >
          {{ t('assetsSave') }}
        </button>
        <button
          type="button"
          data-testid="cancel-asset"
          class="ui-button ui-button-outline"
          @click="closeForm"
        >
          {{ t('assetsCancel') }}
        </button>
      </div>
    </form>

    <form
      v-if="depreciationAsset"
      class="ui-card mt-6 bg-card p-5"
      data-testid="depreciation-form"
      @submit.prevent="postDepreciation"
    >
      <h2 class="text-lg font-semibold">
        {{ t('assetsDepreciateHeading', { name: depreciationAsset.name }) }}
      </h2>
      <p class="mt-1 text-sm text-muted-foreground">
        {{ t('assetsCost') }}:
        <span class="font-mono tabular-nums">{{ formatCents(depreciationAsset.cost_cents) }}</span>
        · {{ t('assetsColAccumDep') }}:
        <span class="font-mono tabular-nums">
          {{ formatCents(depreciationAsset.accumulated_depreciation_cents) }}
        </span>
      </p>
      <Notice v-if="depreciationError" kind="error" :message="depreciationError" class="mt-3" />
      <div class="mt-4 max-w-xs">
        <label class="text-sm font-medium" for="depreciation-period">{{ t('assetsPeriod') }}</label>
        <input
          id="depreciation-period"
          v-model="depreciationPeriod"
          data-testid="depreciation-period"
          class="ui-field mt-1 px-3 py-2"
          type="month"
        />
      </div>
      <div class="mt-5 flex flex-wrap gap-2">
        <button
          type="submit"
          data-testid="post-depreciation"
          class="ui-button ui-button-primary"
          :disabled="busy"
        >
          {{ t('assetsPostDepreciation') }}
        </button>
        <button
          type="button"
          data-testid="cancel-depreciation"
          class="ui-button ui-button-outline"
          @click="closeDepreciation"
        >
          {{ t('assetsCancel') }}
        </button>
      </div>
    </form>

    <form
      v-if="disposalAsset"
      class="mt-6 rounded-lg border border-destructive bg-card p-5"
      data-testid="disposal-form"
      @submit.prevent="submitDisposal"
    >
      <h2 class="text-lg font-semibold">
        {{ t('assetsDisposeHeading', { name: disposalAsset.name }) }}
      </h2>
      <p class="mt-1 text-sm text-muted-foreground">
        {{ t('assetsColNbv') }}:
        <span class="font-mono tabular-nums">{{ formatCents(netBookValue(disposalAsset)) }}</span>
      </p>
      <Notice v-if="disposalError" kind="error" :message="disposalError" class="mt-3" />
      <div class="mt-4 grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
        <div>
          <label class="text-sm font-medium" for="disposal-date">{{ t('assetsDisposalDate') }}</label>
          <input
            id="disposal-date"
            v-model="disposalDate"
            data-testid="disposal-date"
            class="ui-field mt-1 px-3 py-2"
            type="date"
          />
        </div>
        <div>
          <label class="text-sm font-medium" for="disposal-proceeds">{{ t('assetsProceeds') }}</label>
          <input
            id="disposal-proceeds"
            v-model="disposalProceeds"
            data-testid="disposal-proceeds"
            class="ui-field mt-1 px-3 py-2 text-right font-mono"
            type="text"
            inputmode="decimal"
          />
        </div>
        <div>
          <label class="text-sm font-medium" for="disposal-proceeds-account">
            {{ t('assetsProceedsAccount') }}
          </label>
          <select
            id="disposal-proceeds-account"
            v-model.number="disposalProceedsAccount"
            data-testid="disposal-proceeds-account"
            class="ui-field mt-1 px-3 py-2"
          >
            <option :value="null">{{ t('assetsProceedsAccountNone') }}</option>
            <option v-for="account in assetAccounts" :key="account.id" :value="account.id">
              {{ accountOptionLabel(account) }}
            </option>
          </select>
        </div>
        <div>
          <label class="text-sm font-medium" for="disposal-gainloss-account">
            {{ t('assetsGainLossAccount') }}
          </label>
          <select
            id="disposal-gainloss-account"
            v-model.number="disposalGainLossAccount"
            data-testid="disposal-gainloss-account"
            class="ui-field mt-1 px-3 py-2"
          >
            <option :value="null">{{ t('assetsAccountPlaceholder') }}</option>
            <option v-for="account in expenseAccounts" :key="account.id" :value="account.id">
              {{ accountOptionLabel(account) }}
            </option>
          </select>
        </div>
        <div class="sm:col-span-2">
          <label class="text-sm font-medium" for="disposal-memo">{{ t('assetsDisposalMemo') }}</label>
          <input
            id="disposal-memo"
            v-model="disposalMemo"
            data-testid="disposal-memo"
            class="ui-field mt-1 px-3 py-2"
            type="text"
            autocomplete="off"
          />
        </div>
      </div>
      <div class="mt-5 flex flex-wrap gap-2">
        <button
          type="submit"
          data-testid="confirm-disposal"
          class="ui-button ui-button-danger"
          :disabled="busy"
        >
          {{ t('assetsDispose') }}
        </button>
        <button
          type="button"
          data-testid="cancel-disposal"
          class="ui-button ui-button-outline"
          @click="closeDisposal"
        >
          {{ t('assetsCancel') }}
        </button>
      </div>
    </form>

    <p v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('assetsLoading') }}</p>

    <section v-if="!loading && showMode && detail" class="mt-6 space-y-4" data-testid="asset-detail">
      <dl class="grid grid-cols-2 gap-3 rounded-lg border border-border p-4 text-sm sm:grid-cols-4">
        <div><dt class="text-muted-foreground">{{ t('assetsNumber') }}</dt><dd class="font-mono">{{ detail.asset_no }}</dd></div>
        <div><dt class="text-muted-foreground">{{ t('assetsAcquiredDate') }}</dt><dd>{{ detail.acquired_date }}</dd></div>
        <div><dt class="text-muted-foreground">{{ t('assetsInServiceDate') }}</dt><dd>{{ detail.in_service_date }}</dd></div>
        <div><dt class="text-muted-foreground">{{ t('assetsStatus') }}</dt><dd>{{ statusLabel(detail.status) }}</dd></div>
        <div><dt class="text-muted-foreground">{{ t('assetsCost') }}</dt><dd class="font-mono">{{ formatCents(detail.cost_cents) }}</dd></div>
        <div><dt class="text-muted-foreground">{{ t('assetsSalvage') }}</dt><dd class="font-mono">{{ formatCents(detail.salvage_value_cents) }}</dd></div>
        <div><dt class="text-muted-foreground">{{ t('assetsColAccumDep') }}</dt><dd class="font-mono">{{ formatCents(detail.accumulated_depreciation_cents) }}</dd></div>
        <div><dt class="text-muted-foreground">{{ t('assetsColNbv') }}</dt><dd class="font-mono">{{ formatCents(detail.cost_cents - detail.accumulated_depreciation_cents) }}</dd></div>
      </dl>
      <p v-if="detail.source_type && detail.source_id" class="text-sm">
        Source <RouterLink class="underline" :to="sourceLink(detail.source_type, detail.source_id)">{{ sourceName(detail.source_type) }} #{{ detail.source_id }}</RouterLink>
      </p>
      <p v-if="detail.description" class="text-sm">{{ detail.description }}</p>
      <p v-if="detail.notes" class="whitespace-pre-wrap text-sm text-muted-foreground">{{ detail.notes }}</p>
      <div class="flex flex-wrap gap-2">
        <RouterLink
          :to="{ name: 'accounting-assets-edit', params: { company: slug, id: String(detail.id) } }"
          class="ui-button ui-button-outline"
          data-testid="edit-asset"
        >
          {{ t('assetsEdit') }}
        </RouterLink>
        <button type="button" :class="buttonClass" :disabled="busy" @click="openDepreciation(detail as unknown as AssetSummary)">{{ t('assetsDepreciate') }}</button>
        <button
          v-if="['active', 'in-service'].includes(detail.status) || detail.status === 'fully_depreciated'"
          type="button"
          :class="buttonClass"
          :disabled="busy"
          @click="openDisposal(detail as unknown as AssetSummary)"
        >
          {{ t('assetsDispose') }}
        </button>
        <button type="button" :class="buttonClass" :disabled="busy" data-testid="archive-asset" @click="changeAssetLifecycle(detail.is_active ? 'archive' : 'restore')">
          {{ detail.is_active ? 'Archive' : 'Restore' }}
        </button>
        <button type="button" :class="buttonClass" :disabled="busy" data-testid="delete-asset" @click="changeAssetLifecycle('delete')">Delete</button>
      </div>
      <AttachmentsPanel :slug="slug" document-type="asset" :document-id="detail.id" />
    </section>

    <section v-if="!loading && depreciationDrafts.length" class="ui-card mt-6 p-4" data-testid="depreciation-drafts">
      <h2 class="text-lg font-semibold">{{ t('assetsDraftsHeading') }}</h2>
      <table class="ui-table mt-3">
        <thead class="bg-muted">
          <tr>
            <th class="px-3 py-2">{{ t('assetsPeriod') }}</th>
            <th class="px-3 py-2">{{ t('assetsEntry') }}</th>
            <th class="px-3 py-2 text-right">{{ t('assetsAmount') }}</th>
            <th class="px-3 py-2">{{ t('assetsStatus') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="draft in depreciationDrafts" :key="draft.entry_public_id" class="border-t border-border">
            <td class="px-3 py-2 wrap-anywhere">{{ draft.period }}</td>
            <td class="px-3 py-2 font-mono wrap-anywhere">
              <RouterLink :to="{ name: 'accounting-journals', params: { company: slug, entry: String(draft.entry_public_id) } }" class="underline">
                {{ draft.entry_no }}
              </RouterLink>
            </td>
            <td class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents(draft.amount_cents) }}</td>
            <td class="px-3 py-2 wrap-anywhere">{{ documentStatusLabel(draft.entry_status) }}</td>
          </tr>
        </tbody>
      </table>
    </section>

    <template v-if="!loading && !showMode && !formMode">
      <div class="mt-6 flex flex-wrap items-end gap-3" data-testid="asset-filters">
        <input
          v-model="search"
          type="search"
          data-testid="asset-search"
          :placeholder="t('assetsSearchPlaceholder')"
          class="ui-field max-w-md px-3 py-2 text-sm"
          @change="applyAssetFilters"
        />
        <select v-model="statusFilter" data-testid="asset-status-filter" class="rounded-md border border-border bg-card px-3 py-2 text-sm" @change="applyAssetFilters">
          <option value="">{{ t('assetsAllStatuses') }}</option>
          <option value="disposed">{{ t('assetsStatusDisposed') }}</option>
          <option value="sold">{{ t('assetsStatusSold') }}</option>
          <option value="lost">{{ t('assetsStatusLost') }}</option>
          <option value="in-service">{{ t('assetsStatusInService') }}</option>
        </select>
        <select v-model.number="categoryFilter" data-testid="asset-category-filter" class="rounded-md border border-border bg-card px-3 py-2 text-sm" @change="applyAssetFilters">
          <option :value="0">{{ t('assetsAllCategories') }}</option>
          <option v-for="category in categories" :key="category.id" :value="category.id">{{ category.name }}</option>
        </select>
        <label class="flex items-center gap-2 text-sm">
          <input v-model="showInactive" type="checkbox" data-testid="asset-show-inactive" @change="applyAssetFilters" />
          {{ t('assetsShowInactive') }}
        </label>
      </div>

      <p
        v-if="!assets.length"
        class="mt-6 rounded-lg border border-border bg-card px-4 py-6 text-sm text-muted-foreground"
      >
        {{ t('assetsEmpty') }}
      </p>

      <div v-else class="ui-card mt-6 overflow-x-auto bg-card min-w-0">
        <table class="ui-table min-w-[48rem]" data-testid="asset-table">
          <thead class="bg-muted">
            <tr>
              <th class="px-3 py-2 font-medium">
                <button type="button" data-testid="asset-sort-asset_no" class="underline-offset-2 hover:underline" @click="sortAssets('asset_no')">{{ t('assetsColNumber') }}</button>
              </th>
              <th class="px-3 py-2 font-medium">
                <button type="button" data-testid="asset-sort-name" class="underline-offset-2 hover:underline" @click="sortAssets('name')">{{ t('assetsColName') }}</button>
              </th>
              <th class="px-3 py-2 font-medium">
                <button type="button" data-testid="asset-sort-acquired_date" class="underline-offset-2 hover:underline" @click="sortAssets('acquired_date')">{{ t('assetsColAcquired') }}</button>
              </th>
              <th class="px-3 py-2 font-medium">{{ t('assetsColInService') }}</th>
              <th class="px-3 py-2 text-right font-medium">
                <button type="button" data-testid="asset-sort-cost_cents" class="underline-offset-2 hover:underline" @click="sortAssets('cost_cents')">{{ t('assetsColCost') }}</button>
              </th>
              <th class="px-3 py-2 text-right font-medium">{{ t('assetsColAccumDep') }}</th>
              <th class="px-3 py-2 text-right font-medium">{{ t('assetsColNbv') }}</th>
              <th class="px-3 py-2 font-medium">
                <button type="button" data-testid="asset-sort-status" class="underline-offset-2 hover:underline" @click="sortAssets('status')">{{ t('assetsColStatus') }}</button>
              </th>
              <th class="px-3 py-2 font-medium">{{ t('assetsColActions') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="asset in assets"
              :key="asset.id"
              class="border-t border-border align-top"
              :data-testid="`asset-row-${asset.id}`"
            >
              <td class="max-w-40 truncate px-3 py-2 font-medium" :title="asset.asset_no">{{ asset.asset_no }}</td>
              <td class="px-3 py-2 wrap-anywhere">{{ asset.name }}</td>
              <td class="px-3 py-2 whitespace-nowrap">{{ asset.acquired_date }}</td>
              <td class="px-3 py-2 whitespace-nowrap">{{ asset.in_service_date || '—' }}</td>
              <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">
                {{ formatCents(asset.cost_cents) }}
              </td>
              <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">
                {{ formatCents(asset.accumulated_depreciation_cents) }}
              </td>
              <td
                class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap"
                :data-testid="`asset-nbv-${asset.id}`"
              >
                {{ formatCents(netBookValue(asset)) }}
              </td>
              <td class="px-3 py-2 wrap-anywhere">
                <span
                  :data-testid="`asset-status-${asset.id}`"
                  class="rounded-full px-2 py-0.5 text-xs font-medium"
                  :class="statusClass(asset.status)"
                >
                  {{ statusLabel(asset.status) }}
                </span>
              </td>
              <td class="px-3 py-2 wrap-anywhere">
                <div class="flex flex-wrap gap-2">
                  <RouterLink
                    :to="{ name: 'accounting-assets-edit', params: { company: slug, id: String(asset.id) } }"
                    class="ui-button ui-button-outline h-8 text-xs"
                    :data-testid="`edit-asset-${asset.id}`"
                  >
                    {{ t('assetsEdit') }}
                  </RouterLink>
                  <button
                    v-if="['active', 'in-service'].includes(asset.status) && netBookValue(asset) > asset.salvage_value_cents"
                    type="button"
                    :data-testid="`depreciate-asset-${asset.id}`"
                    class="ui-button ui-button-primary h-8 text-xs"
                    :disabled="busy"
                    @click="openDepreciation(asset)"
                  >
                    {{ t('assetsDepreciate') }}
                  </button>
                  <button
                    v-if="['active', 'in-service'].includes(asset.status) || asset.status === 'fully_depreciated'"
                    type="button"
                    :data-testid="`dispose-asset-${asset.id}`"
                    class="inline-flex h-8 items-center justify-center rounded-md border border-destructive px-3 text-xs font-medium text-destructive disabled:opacity-60"
                    :disabled="busy"
                    @click="openDisposal(asset)"
                  >
                    {{ t('assetsDisposeAction') }}
                  </button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div v-if="listMeta && listMeta.total_pages > 1" class="mt-4 flex items-center justify-between gap-3 text-sm" data-testid="asset-pagination">
        <button
          type="button"
          class="ui-button ui-button-outline"
          :disabled="listMeta.page <= 1 || busy"
          data-testid="asset-previous"
          @click="changeAssetPage(listMeta.page - 1)"
        >
          {{ t('assetsPrevious') }}
        </button>
        <span class="text-muted-foreground">
          {{ t('assetsPageOf', { page: listMeta.page, pages: listMeta.total_pages }) }}
        </span>
        <button
          type="button"
          class="ui-button ui-button-outline"
          :disabled="listMeta.page >= listMeta.total_pages || busy"
          data-testid="asset-next"
          @click="changeAssetPage(listMeta.page + 1)"
        >
          {{ t('assetsNext') }}
        </button>
      </div>
    </template>
  </AppShell>
</template>
