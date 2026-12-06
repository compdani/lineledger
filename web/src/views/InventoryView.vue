<script setup lang="ts">
import { useLiveSearch } from '@/documents/liveSearch'
import { formAccountOptions, formReferenceOptions } from '@/reference/api'
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { useCompanyFeatures } from '@/companies/features'
import { referenceListsApi, type ClassificationRow, type LocationRow, type ReferenceListsApi, type ListAccountOption } from '@/reference/api'
import {
  centsToDecimalString,
  formatCents,
  parseDecimalToCents,
  todayDateString,
  type AccountingApi,
} from '@/accounting/api'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiModal from '@/components/ui/UiModal.vue'
import {
  InventoryApiError,
  inventoryApi,
  isPositiveQtyChange,
  isValidQtyChange,
  type InventoryApi,
  type InventoryLayerView,
  type InventoryValuationReport,
  type ItemCategoryResult,
  type ItemResult,
  type ItemSavePayload,
  type ItemType,
  type StockAdjustmentLineInput,
  type StockAdjustmentReason,
  type StockAdjustmentResult,
  type StockAdjustmentStatus,
} from '@/inventory/api'
import type { EditLocksApi } from '@/editlock/api'
import { useServerEditLock } from '@/editlock/useEditLock'
import { payrollApi, type PayrollApi, type TaxCodeResult } from '@/payroll/api'

const props = defineProps<{
  catalogOnly?: boolean
  api?: InventoryApi
  accounts?: Pick<AccountingApi, 'listAllAccounts'>
  taxApi?: Pick<PayrollApi, 'listTaxCodes'>
  locks?: EditLocksApi
  lists?: Pick<ReferenceListsApi, 'get'>
}>()

const api = props.api ?? inventoryApi
const taxApi = props.taxApi ?? payrollApi

const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const companyFeatures = useCompanyFeatures(slug)
const trackClasses = computed(() => companyFeatures.features.value.features_classes === true)
const trackLocations = computed(() => companyFeatures.features.value.features_locations === true)
const classes = ref<ClassificationRow[]>([])
const locations = ref<LocationRow[]>([])
const reference = props.lists ?? formReferenceOptions('inventory')

type Tab = 'items' | 'adjustments' | 'valuation'

const adjustmentsRoute = 'inventory-adjustments'
const tab = ref<Tab>(!props.catalogOnly && route.name === adjustmentsRoute ? 'adjustments' : 'items')

const items = ref<ItemResult[]>([])
const trackedItems = ref<ItemResult[]>([])
const visibleItems = computed(() => props.catalogOnly ? items.value : trackedItems.value)
const itemSearch = ref('')
const lowStockOnly = ref(false)
const itemPage = ref(1)
const itemPages = ref(0)
const totalValue = ref(0)
const adjustmentSearch = ref('')
const adjustmentPage = ref(1)
const adjustmentPages = ref(0)
const categories = ref<ItemCategoryResult[]>([])
const adjustments = ref<StockAdjustmentResult[]>([])
const accounts = ref<ListAccountOption[]>([])
const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const statusText = ref('')

const valuationDate = ref(todayDateString())
const valuation = ref<InventoryValuationReport | null>(null)
const valuationLoading = ref(false)
const valuationError = ref('')

const itemTypes: ItemType[] = ['service', 'non_inventory', 'other_charge', 'inventory', 'bundle']
const reasons: StockAdjustmentReason[] = [
  'opening_balance',
  'shrinkage',
  'damage',
  'recount',
  'write_off',
  'other',
]

const selectableAccounts = computed(() =>
  [...accounts.value].sort(
    (a, b) =>
      a.code.localeCompare(b.code, undefined, { numeric: true }) ||
      a.name.localeCompare(b.name) ||
      a.id - b.id,
  ),
)
const activeAccounts = computed(() => selectableAccounts.value.filter((account) => account.active))
const incomeAccounts = computed(() =>
  // Laravel's Lists item form offers every selectable account for both the
  // income and expense fields; the Inventory workspace keeps type filters.
  props.catalogOnly
    ? activeAccounts.value
    : activeAccounts.value.filter((account) => account.type === 'income'),
)
const expenseAccounts = computed(() =>
  props.catalogOnly
    ? activeAccounts.value
    : activeAccounts.value.filter((account) => account.type === 'expense'),
)
const assetAccounts = computed(() =>
  props.catalogOnly
    ? activeAccounts.value.filter((account) => account.subtype === 'inventory')
    : activeAccounts.value.filter((account) => account.type === 'asset'),
)
const cogsAccounts = computed(() =>
  props.catalogOnly
    ? activeAccounts.value.filter(
        (account) => account.subtype === 'cost_of_goods_sold' || account.subtype === 'expense',
      )
    : expenseAccounts.value,
)
const componentItemOptions = computed(() =>
  items.value.filter((row) => row.active && row.type !== 'bundle' && row.id !== editingItem.value?.id),
)

const adjustmentItems = computed(() =>
  [...items.value]
    .filter((item) => item.track_inventory && item.active)
    .sort((a, b) => a.sku.localeCompare(b.sku) || a.name.localeCompare(b.name) || a.id - b.id),
)

function accountLabel(account: ListAccountOption): string {
  return `${account.code} — ${account.name}`
}

function describe(err: unknown): string {
  if (err instanceof InventoryApiError) {
    if (err.status === 0) {
      return t('inventoryNetworkError')
    }
    return err.message || t('inventoryUnexpectedError')
  }
  if (err instanceof Error && err.message) {
    return err.message
  }
  return t('inventoryUnexpectedError')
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

function typeLabel(type: string): string {
  switch (type) {
    case 'inventory':
      return t('inventoryTypeInventory')
    case 'non_inventory':
      return t('inventoryTypeNonInventory')
    case 'service':
      return t('inventoryTypeService')
    case 'other_charge':
      return t('inventoryTypeOtherCharge')
    case 'bundle':
      return t('inventoryTypeBundle')
    default:
      return type
  }
}

function reasonLabel(reason: string): string {
  switch (reason) {
    case 'opening_balance':
      return t('inventoryReasonOpeningBalance')
    case 'recount':
      return t('inventoryReasonRecount')
    case 'write_off':
      return t('inventoryReasonWriteOff')
    case 'damage':
      return t('inventoryReasonDamage')
    case 'shrinkage':
      return t('inventoryReasonShrinkage')
    case 'other':
      return t('inventoryReasonOther')
    default:
      return reason
  }
}

function statusLabel(status: StockAdjustmentStatus): string {
  switch (status) {
    case 'draft':
      return t('inventoryStatusDraft')
    case 'posted':
      return t('inventoryStatusPosted')
    case 'voided':
      return t('inventoryStatusVoided')
    default:
      return '—'
  }
}

function statusClass(status: StockAdjustmentStatus): string {
  switch (status) {
    case 'posted':
      return 'bg-positive-bg text-positive'
    case 'voided':
      return 'bg-muted text-muted-foreground'
    default:
      return 'border border-border bg-card'
  }
}

const costingLabel = computed(() => {
  const method = valuation.value?.costing_method ?? ''
  switch (method) {
    case 'fifo':
      return t('inventoryCostingFIFO')
    case 'weighted_average':
      return t('inventoryCostingWeightedAverage')
    default:
      return method
  }
})

const reconciled = computed(() => valuation.value?.difference_cents === 0)

const searchItems = useLiveSearch(() => {
  if (tab.value === 'items') void perform(() => refreshTrackedItems(1))
})
const searchAdjustments = useLiveSearch(() => {
  if (tab.value === 'adjustments') void perform(() => refreshAdjustments(1))
})

async function refreshItems(): Promise<void> {
  items.value = await api.listAllItems(slug.value)
  if (!props.catalogOnly) await refreshTrackedItems(itemPage.value)
}

async function refreshTrackedItems(page: number): Promise<void> {
  const { items, meta, total_value_cents } = await api.listItems(slug.value, {
    page, q: itemSearch.value.trim(), low: lowStockOnly.value,
  })
  trackedItems.value = items
  itemPage.value = meta?.page ?? page
  itemPages.value = meta?.total_pages ?? 0
  totalValue.value = total_value_cents ?? 0
}

async function refreshAdjustments(page = adjustmentPage.value): Promise<void> {
  const { items, meta } = await api.listStockAdjustments(slug.value, {
    page, q: adjustmentSearch.value.trim(),
  })
  adjustments.value = items
  adjustmentPage.value = meta?.page ?? page
  adjustmentPages.value = meta?.total_pages ?? 0
}

async function loadValuation(): Promise<void> {
  valuationError.value = ''
  const asOf = valuationDate.value.trim()
  if (!/^\d{4}-\d{2}-\d{2}$/.test(asOf)) {
    valuationError.value = t('inventoryValuationRequiredDate')
    valuation.value = null
    return
  }
  valuationLoading.value = true
  try {
    valuation.value = await api.getInventoryValuation(slug.value, asOf)
  } catch (err) {
    valuationError.value = describe(err)
    valuation.value = null
  } finally {
    valuationLoading.value = false
  }
}

async function loadInitial(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    const [itemList, categoryList, accountList] = await Promise.all([
      api.listAllItems(slug.value),
      api.listAllItemCategories(slug.value),
      props.accounts?.listAllAccounts(slug.value) ?? (props.catalogOnly
        ? Promise.resolve([])
        : formAccountOptions(slug.value, 'inventory')),
      ...(props.catalogOnly ? [] : [refreshTrackedItems(1), refreshAdjustments(1)]),
    ])
    items.value = itemList
    categories.value = categoryList
    accounts.value = accountList
  } catch (err) {
    loadError.value = describe(err)
  } finally {
    loading.value = false
  }
  if (!props.catalogOnly) await loadValuation()
}

function selectTab(next: Tab): void {
  if (next === 'adjustments' && route.name !== adjustmentsRoute) {
    void router.push(`/${slug.value}/inventory/adjustments`)
  } else if (next !== 'adjustments' && route.name === adjustmentsRoute) {
    void router.push(`/${slug.value}/inventory`)
  }
  if (tab.value === next) {
    return
  }
  tab.value = next
  if (next === 'valuation' && !valuation.value && !valuationLoading.value) {
    void loadValuation()
  }
}

// --- Items & categories -------------------------------------------------

function itemAccounts(options: ListAccountOption[], selected: number | null): ListAccountOption[] {
  const saved = accounts.value.find((account) => account.id === selected)
  return saved && !options.some((account) => account.id === saved.id) ? [...options, saved] : options
}

const itemFormOpen = ref(false)
const editingItem = ref<ItemResult | null>(null)
const formSku = ref('')
const formName = ref('')
const formDescription = ref('')
const formType = ref<ItemType>('service')
const formCategory = ref<number | null>(null)
const formIncomeAccount = ref<number | null>(null)
const formExpenseAccount = ref<number | null>(null)
const formAssetAccount = ref<number | null>(null)
const formCogsAccount = ref<number | null>(null)
const formPrice = ref('')
const formReorder = ref('')
const formActive = ref(true)
const formTaxCode = ref(0)
const formSecondaryTaxCode = ref(0)
const formComponents = ref<Array<{ component_item_id: number | null; quantity: string }>>([])
const formOpeningQty = ref('')
const formOpeningCost = ref('')
const taxCodes = ref<TaxCodeResult[]>([])
const itemFormError = ref('')
const lock = useServerEditLock({
  locks: props.locks,
  onError: (err) => {
    errorText.value = err instanceof Error ? err.message : t('inventoryUnexpectedError')
  },
})
const pendingItem = ref<ItemResult | null>(null)

const activeCategories = computed(() => categories.value
  .filter((row) => row.is_active !== false || row.id === formCategory.value)
  .sort((a, b) => a.name.localeCompare(b.name)))

function resetItemForm(): void {
  formSku.value = ''
  formName.value = ''
  formDescription.value = ''
  formType.value = 'service'
  formCategory.value = null
  formIncomeAccount.value = null
  formExpenseAccount.value = null
  formAssetAccount.value = null
  formCogsAccount.value = null
  formPrice.value = ''
  formReorder.value = ''
  formActive.value = true
  formTaxCode.value = 0
  formSecondaryTaxCode.value = 0
  formComponents.value = []
  formOpeningQty.value = ''
  formOpeningCost.value = ''
  itemFormError.value = ''
}

async function openCreateItem(): Promise<void> {
  await lock.release()
  errorText.value = ''
  statusText.value = ''
  editingItem.value = null
  pendingItem.value = null
  resetItemForm()
  if (!(await loadItemOptions())) return
  itemFormOpen.value = true
}

async function openEditItem(item: ItemResult, leaseHeld = false): Promise<void> {
  errorText.value = ''
  statusText.value = ''
  if (!leaseHeld) {
    pendingItem.value = item
    const claimed = await lock.begin(slug.value, 'items', item.record_id ?? '')
    if (!claimed) {
      return
    }
  }
  pendingItem.value = null
  if (item.type === 'bundle') {
    try {
      item = await api.getItem(slug.value, item.id)
    } catch (err) {
      errorText.value = describe(err)
      await lock.release()
      return
    }
  }
  if (!(await loadItemOptions(item.id))) {
    await lock.release()
    return
  }
  editingItem.value = item
  resetItemForm()
  formSku.value = item.sku
  formName.value = item.name
  formDescription.value = item.description
  formType.value = item.type
  formCategory.value = item.item_category_id || null
  formIncomeAccount.value = item.income_account_id || null
  formExpenseAccount.value = item.expense_account_id || null
  formAssetAccount.value = item.inventory_asset_account_id || null
  formCogsAccount.value = item.cogs_account_id || null
  formPrice.value = centsToDecimalString(item.default_price_cents)
  formReorder.value = item.reorder_point
  formActive.value = item.active
  formTaxCode.value = item.default_tax_code_id ?? 0
  formSecondaryTaxCode.value = item.default_secondary_tax_code_id ?? 0
  formComponents.value = (item.components ?? []).map((row) => ({
    component_item_id: row.component_item_id,
    quantity: row.quantity,
  }))
  itemFormOpen.value = true
}

function closeItemForm(): void {
  itemFormOpen.value = false
  editingItem.value = null
  itemFormError.value = ''
  void lock.release()
}

async function takeOverItemLock(): Promise<void> {
  const item = pendingItem.value
  if (!item) {
    return
  }
  const claimed = await lock.takeOver(slug.value, 'items', item.record_id ?? '')
  if (!claimed) {
    return
  }
  await openEditItem(item, true)
}

function buildItemPayload(): ItemSavePayload | null {
  itemFormError.value = ''
  const name = formName.value.trim()
  if (!name) {
    itemFormError.value = t('inventoryItemRequiredName')
    return null
  }
  const priceRaw = formPrice.value.trim()
  const price = priceRaw === '' ? 0 : parseDecimalToCents(priceRaw)
  if (price === null || price < 0) {
    itemFormError.value = t('inventoryInvalidAmount')
    return null
  }
  const reorder = formReorder.value.trim()
  if (reorder !== '' && !/^(?:0|[1-9][0-9]{0,11})(?:\.[0-9]{1,4})?$/.test(reorder)) {
    itemFormError.value = t('inventoryInvalidReorder')
    return null
  }
  const payload: ItemSavePayload = {
    sku: formSku.value.trim(),
    name,
    description: formDescription.value.trim(),
    type: formType.value,
    track_inventory: formType.value === 'inventory',
    default_price_cents: price,
    reorder_point: reorder,
    active: formActive.value,
    default_tax_code_id: formTaxCode.value || 0,
    default_secondary_tax_code_id: formSecondaryTaxCode.value || 0,
  }
  if (formCategory.value) {
    payload.item_category_id = formCategory.value
  }
  if (formIncomeAccount.value) {
    payload.income_account_id = formIncomeAccount.value
  }
  if (formExpenseAccount.value) {
    payload.expense_account_id = formExpenseAccount.value
  }
  if (formAssetAccount.value) {
    payload.inventory_asset_account_id = formAssetAccount.value
  }
  if (formCogsAccount.value) {
    payload.cogs_account_id = formCogsAccount.value
  }
  if (formType.value === 'bundle') {
    payload.components = formComponents.value
      .filter((row) => row.component_item_id)
      .map((row) => ({
        component_item_id: row.component_item_id as number,
        quantity: row.quantity.trim() || '1',
      }))
    if (payload.components.length === 0) {
      itemFormError.value = t('inventoryBundleNeedsComponent')
      return null
    }
  }
  if (formType.value === 'inventory' && (!editingItem.value || !editingItem.value.track_inventory)) {
    if (formOpeningQty.value.trim() !== '') payload.opening_qty = formOpeningQty.value.trim()
    if (formOpeningCost.value.trim() !== '') {
      const cents = parseDecimalToCents(formOpeningCost.value)
      if (cents === null || cents < 0) {
        itemFormError.value = t('inventoryInvalidAmount')
        return null
      }
      payload.opening_cost_cents = cents
    }
  }
  return payload
}

async function handleItemConflict(id: number): Promise<void> {
  itemFormError.value = t('inventoryItemConflict')
  try {
    await refreshItems()
    const fresh = items.value.find((row) => row.id === id)
    if (fresh && editingItem.value && editingItem.value.id === id) {
      editingItem.value = fresh
    }
  } catch {
    // Keep the conflict message even when the refresh fails.
  }
}

async function saveItem(): Promise<void> {
  const payload = buildItemPayload()
  if (!payload) {
    return
  }
  const editing = editingItem.value
  await perform(async () => {
    try {
      if (editing) {
        const saved = await api.updateItem(slug.value, editing.id, {
          ...payload,
          expected_updated: editing.updated,
        }, lock.credentials.value ?? undefined)
        statusText.value = t('inventoryItemUpdated', { name: saved.name })
      } else {
        const saved = await api.createItem(slug.value, payload)
        statusText.value = t('inventoryItemCreated', { name: saved.name })
      }
    } catch (err) {
      if (err instanceof InventoryApiError && err.status === 409 && editing) {
        await handleItemConflict(editing.id)
        return
      }
      throw err
    }
    closeItemForm()
    await refreshItems()
    if (valuation.value) {
      await loadValuation()
    }
  })
}

// --- Stock adjustments --------------------------------------------------

interface AdjustmentLineDraft {
  key: number
  item_id: number | null
  qty_change: string
  unit_cost: string
  class_id: number | null
  location_id: number | null
}

let nextLineKey = 0

function newAdjustmentLine(): AdjustmentLineDraft {
  nextLineKey += 1
  return { key: nextLineKey, item_id: null, qty_change: '', unit_cost: '', class_id: null, location_id: null }
}

const adjustmentFormOpen = ref(false)
const adjustmentDate = ref(todayDateString())
const adjustmentReason = ref<StockAdjustmentReason>('recount')
const adjustmentNotes = ref('')
const adjustmentLines = ref<AdjustmentLineDraft[]>([newAdjustmentLine()])
const adjustmentError = ref('')
const adjustmentOptionsReady = ref(false)

const postTarget = ref<StockAdjustmentResult | null>(null)
const postOffsetAccount = ref<number | null>(null)
const postError = ref('')

async function loadAdjustmentDimensions(companySlug: string): Promise<void> {
  await companyFeatures.load()
  const [classList, locationList] = await Promise.all([
    trackClasses.value ? reference.get<ClassificationRow>(companySlug, 'classifications') : undefined,
    trackLocations.value ? reference.get<LocationRow>(companySlug, 'locations') : undefined,
  ])
  if (slug.value !== companySlug) return
  classes.value = (classList?.items ?? []).filter((row) => row.is_active).sort((a, b) => a.name.localeCompare(b.name))
  locations.value = (locationList?.items ?? []).filter((row) => row.is_active).sort((a, b) => a.name.localeCompare(b.name))
}

function openAdjustmentForm(): void {
  classes.value = []
  locations.value = []
  adjustmentOptionsReady.value = false
  void loadAdjustmentDimensions(slug.value)
    .then(() => { adjustmentOptionsReady.value = true })
    .catch((err) => { adjustmentError.value = describe(err) })
  errorText.value = ''
  statusText.value = ''
  adjustmentDate.value = todayDateString()
  adjustmentReason.value = 'recount'
  adjustmentNotes.value = ''
  adjustmentLines.value = [newAdjustmentLine()]
  adjustmentError.value = ''
  postTarget.value = null
  adjustmentFormOpen.value = true
}

function closeAdjustmentForm(): void {
  adjustmentFormOpen.value = false
  adjustmentError.value = ''
}

function addAdjustmentLine(): void {
  adjustmentLines.value.push(newAdjustmentLine())
}

function removeAdjustmentLine(key: number): void {
  if (adjustmentLines.value.length <= 1) {
    return
  }
  adjustmentLines.value = adjustmentLines.value.filter((line) => line.key !== key)
}

function lineNeedsCost(line: AdjustmentLineDraft): boolean {
  return isPositiveQtyChange(line.qty_change)
}

async function saveAdjustment(): Promise<void> {
  if (!adjustmentOptionsReady.value) return
  adjustmentError.value = ''
  const date = adjustmentDate.value.trim()
  if (!/^\d{4}-\d{2}-\d{2}$/.test(date)) {
    adjustmentError.value = t('inventoryAdjustmentRequiredDate')
    return
  }
  if (adjustmentLines.value.length === 0) {
    adjustmentError.value = t('inventoryAdjustmentRequiredLines')
    return
  }
  const lines: StockAdjustmentLineInput[] = []
  for (const [index, line] of adjustmentLines.value.entries()) {
    const position = { line: index + 1 }
    if (!line.item_id) {
      adjustmentError.value = t('inventoryAdjustmentRequiredItem', position)
      return
    }
    const qty = line.qty_change.trim()
    if (!isValidQtyChange(qty)) {
      adjustmentError.value = t('inventoryAdjustmentRequiredQty', position)
      return
    }
    const dimensions = {
      ...(trackClasses.value && line.class_id ? { class_id: line.class_id } : {}),
      ...(trackLocations.value && line.location_id ? { location_id: line.location_id } : {}),
    }
    if (isPositiveQtyChange(qty)) {
      const cost = line.unit_cost.trim() === '' ? 0 : parseDecimalToCents(line.unit_cost)
      if (cost === null || cost < 0) {
        adjustmentError.value = t('inventoryAdjustmentRequiredCost', position)
        return
      }
      lines.push({ item_id: line.item_id, qty_change: qty, unit_cost_cents: cost, ...dimensions })
    } else {
      lines.push({ item_id: line.item_id, qty_change: qty, unit_cost_cents: null, ...dimensions })
    }
  }
  await perform(async () => {
    const created = await api.createStockAdjustment(slug.value, {
      adjustment_date: date,
      reason: adjustmentReason.value,
      notes: adjustmentNotes.value.trim(),
      lines,
    })
    statusText.value = t('inventoryAdjustmentCreated', { no: created.adjustment_no })
    closeAdjustmentForm()
    await refreshAdjustments()
  })
}


function openPost(adjustment: StockAdjustmentResult): void {
  errorText.value = ''
  statusText.value = ''
  postError.value = ''
  postTarget.value = adjustment
  postOffsetAccount.value = null
}

function closePost(): void {
  postTarget.value = null
  postError.value = ''
}

async function confirmPost(): Promise<void> {
  const target = postTarget.value
  if (!target) {
    return
  }
  postError.value = ''
  if (!postOffsetAccount.value) {
    postError.value = t('inventoryRequiredOffsetAccount')
    return
  }
  const offset = postOffsetAccount.value
  await perform(async () => {
    const result = await api.postStockAdjustment(slug.value, target.id, {
      offset_account_id: offset,
    })
    statusText.value = t('inventoryAdjustmentPosted', { no: result.adjustment_no })
    closePost()
    await refreshAdjustments()
    await refreshItems()
    if (valuation.value) {
      await loadValuation()
    }
  })
}

async function voidAdjustment(adjustment: StockAdjustmentResult): Promise<void> {
  await perform(async () => {
    const result = await api.voidStockAdjustment(slug.value, adjustment.id)
    statusText.value = t('inventoryAdjustmentVoided', { no: result.adjustment_no })
    await refreshAdjustments()
    await refreshItems()
    if (valuation.value) {
      await loadValuation()
    }
  })
}

function layerSummary(layer: InventoryLayerView): string {
  return `${layer.layer_date} · ${layer.qty_remaining}/${layer.qty_initial} · ${formatCents(
    layer.unit_cost_cents,
  )}`
}

watch(
  () => route.params.company,
  () => {
    tab.value = route.name === adjustmentsRoute ? 'adjustments' : 'items'
    itemSearch.value = ''
    lowStockOnly.value = false
    adjustmentSearch.value = ''
    closeItemForm()
    closeAdjustmentForm()
    closePost()
    void loadInitial()
  },
)

watch(() => route.name, (name, previous) => {
  if (props.catalogOnly) return
  if (name === adjustmentsRoute) tab.value = 'adjustments'
  if (previous === adjustmentsRoute && name === 'inventory' && tab.value === 'adjustments') {
    tab.value = 'items'
  }
})

onMounted(() => {
  void loadInitial()
})

async function loadItemOptions(editingID?: number): Promise<boolean> {
  if (!props.catalogOnly) return true
  try {
    const [accountList, response] = await Promise.all([
      props.accounts?.listAllAccounts(slug.value) ?? referenceListsApi.accountOptions(slug.value, 'items', editingID),
      taxApi.listTaxCodes(slug.value),
    ])
    accounts.value = accountList
    taxCodes.value = response.items
    return true
  } catch (err) {
    errorText.value = describe(err)
    return false
  }
}
</script>

<template>
  <component :is="catalogOnly ? 'div' : AppShell">
    <header v-if="!catalogOnly" class="mb-5 flex flex-wrap items-start justify-between gap-4">
      <div>
        <h1 class="text-2xl leading-tight font-semibold tracking-tight">
          {{ t(tab === 'adjustments' ? 'inventoryAdjustmentsHeading' : tab === 'valuation' ? 'inventoryTabValuation' : 'inventoryTitle') }}
        </h1>
        <p v-if="tab === 'items'" class="mt-1 text-sm text-muted-foreground">
          {{ t('inventoryStockIntro') }}
          <span class="ml-2 font-mono">{{ t('inventoryTotalValue') }}: {{ formatCents(totalValue) }}</span>
        </p>
        <p v-else-if="tab === 'adjustments'" class="mt-1 text-sm text-muted-foreground">{{ t('inventoryAdjustmentsIntro') }}</p>
      </div>
      <div v-if="tab === 'items'" class="flex flex-wrap gap-2">
        <button type="button" data-testid="tab-adjustments" class="ui-button ui-button-outline" @click="selectTab('adjustments')">
          <UiIcon name="adjustments-horizontal" /> Adjustments
        </button>
        <RouterLink :to="`/${slug}/settings/lists/items`" class="ui-button ui-button-primary">
          <UiIcon name="plus" /> Manage items
        </RouterLink>
      </div>
      <button
        v-else-if="tab === 'adjustments'"
        type="button"
        data-testid="new-adjustment"
        class="ui-button ui-button-primary"
        :disabled="busy || !adjustmentItems.length"
        @click="openAdjustmentForm"
      >
        <UiIcon name="plus" /> {{ t('inventoryNewAdjustment') }}
      </button>
    </header>

    <div class="mt-4 space-y-3">
      <Notice v-if="loadError" kind="error" :message="loadError" />
      <Notice v-if="errorText" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />
      <div
        v-if="lock.blocked.value || lock.state.value === 'lost'"
        class="rounded-lg border border-amber-300 bg-amber-50 px-4 py-3 text-sm text-amber-900"
        data-testid="item-lock-banner"
      >
        <p class="font-medium">{{ t('editLockHeldTitle') }}</p>
        <p class="mt-1">{{ lock.message.value || t('editLockExpired') }}</p>
        <button
          v-if="lock.blocked.value"
          type="button"
          class="mt-3 inline-flex h-9 items-center rounded-md border border-amber-400 px-3 text-sm font-medium"
          data-testid="item-take-over"
          @click="takeOverItemLock"
        >
          {{ t('editLockTakeOver') }}
        </button>
      </div>
    </div>

    <div v-if="!catalogOnly" class="mb-3 flex flex-wrap gap-2 border-b border-border" role="tablist" data-testid="inventory-tabs">
      <button type="button" role="tab" data-testid="tab-items" class="ui-tab" :aria-selected="tab === 'items'" @click="selectTab('items')">
        Stock on hand
      </button>
      <button v-if="tab !== 'items'" type="button" role="tab" class="ui-tab" :aria-selected="tab === 'adjustments'" @click="selectTab('adjustments')">
        Adjustments
      </button>
      <button type="button" role="tab" data-testid="tab-valuation" class="ui-tab" :aria-selected="tab === 'valuation'" @click="selectTab('valuation')">
        {{ t('inventoryTabValuation') }}
      </button>
    </div>

    <section v-if="tab === 'items'" class="mt-4" data-testid="items-panel">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <h2 v-if="catalogOnly" class="text-lg font-semibold">{{ t('inventoryItemsHeading') }}</h2>
        <button
          type="button"
          v-if="catalogOnly"
          data-testid="new-item"
          class="inline-flex h-10 items-center justify-center rounded-md bg-primary px-4 text-sm font-medium text-primary-foreground disabled:opacity-60"
          :disabled="busy"
          @click="openCreateItem"
        >
          {{ t('inventoryNewItem') }}
        </button>
      </div>

      <form
        v-if="itemFormOpen"
        class="mt-4 rounded-lg border border-border bg-card p-5"
        data-testid="item-form"
        @submit.prevent="saveItem"
      >
        <h3 class="text-lg font-semibold">
          {{ editingItem ? t('inventoryItemFormEdit') : t('inventoryItemFormCreate') }}
        </h3>
        <Notice v-if="itemFormError" kind="error" :message="itemFormError" class="mt-3" />
        <div class="mt-4 grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          <div>
            <label class="text-sm font-medium" for="item-sku">{{ t('inventorySku') }}</label>
            <input
              id="item-sku"
              v-model="formSku"
              data-testid="item-sku"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
              type="text"
              autocomplete="off"
            />
          </div>
          <div>
            <label class="text-sm font-medium" for="item-name">{{ t('inventoryName') }}</label>
            <input
              id="item-name"
              v-model="formName"
              data-testid="item-name"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
              type="text"
              autocomplete="off"
            />
          </div>
          <div>
            <label class="text-sm font-medium" for="item-category">{{ t('inventoryCategory') }}</label>
            <select
              id="item-category"
              v-model.number="formCategory"
              data-testid="item-category"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
            >
              <option :value="null">{{ t('inventoryCategoryNone') }}</option>
              <option v-for="category in activeCategories" :key="category.id" :value="category.id">
                {{ category.name }}
              </option>
            </select>
          </div>
          <div>
            <label class="text-sm font-medium" for="item-type">{{ t('inventoryType') }}</label>
            <select
              id="item-type"
              v-model="formType"
              data-testid="item-type"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
            >
              <option v-for="type in itemTypes" :key="type" :value="type">
                {{ typeLabel(type) }}
              </option>
            </select>
          </div>
          <div class="sm:col-span-2">
            <label class="text-sm font-medium" for="item-description">
              {{ t('inventoryDescription') }}
            </label>
            <input
              id="item-description"
              v-model="formDescription"
              data-testid="item-description"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
              type="text"
              autocomplete="off"
            />
          </div>
          <div>
            <label class="text-sm font-medium" for="item-price">{{ t('inventoryDefaultPrice') }}</label>
            <input
              id="item-price"
              v-model="formPrice"
              data-testid="item-price"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2 text-right font-mono"
              type="text"
              inputmode="decimal"
            />
          </div>
          <div v-if="formType === 'inventory'">
            <label class="text-sm font-medium" for="item-reorder">
              {{ t('inventoryReorderPoint') }}
            </label>
            <input
              id="item-reorder"
              v-model="formReorder"
              data-testid="item-reorder"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2 text-right font-mono"
              type="text"
              inputmode="decimal"
            />
          </div>
          <div>
            <label class="text-sm font-medium" for="item-tax-code">
              {{ t('inventoryDefaultTaxCode') }}
            </label>
            <select
              id="item-tax-code"
              v-model.number="formTaxCode"
              data-testid="item-tax-code"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
            >
              <option :value="0">{{ t('inventoryTaxCodeNone') }}</option>
              <option v-for="code in taxCodes.filter((row) => row.is_active)" :key="code.id" :value="code.id">
                {{ code.code }} — {{ code.name }} ({{ code.rate }}%)
              </option>
            </select>
          </div>
          <div>
            <label class="text-sm font-medium" for="item-secondary-tax-code">
              {{ t('inventoryDefaultSecondaryTaxCode') }}
            </label>
            <select
              id="item-secondary-tax-code"
              v-model.number="formSecondaryTaxCode"
              data-testid="item-secondary-tax-code"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
            >
              <option :value="0">{{ t('inventoryTaxCodeNone') }}</option>
              <option v-for="code in taxCodes.filter((row) => row.is_active)" :key="code.id" :value="code.id">
                {{ code.code }} — {{ code.name }} ({{ code.rate }}%)
              </option>
            </select>
          </div>
          <div>
            <label class="text-sm font-medium" for="item-income-account">
              {{ t('inventoryIncomeAccount') }}
            </label>
            <select
              id="item-income-account"
              v-model.number="formIncomeAccount"
              data-testid="item-income-account"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
            >
              <option :value="null">{{ t('inventoryAccountNone') }}</option>
              <option v-for="account in itemAccounts(incomeAccounts, formIncomeAccount)" :key="account.id" :value="account.id">
                {{ accountLabel(account) }}
              </option>
            </select>
          </div>
          <div>
            <label class="text-sm font-medium" for="item-expense-account">
              {{ t('inventoryExpenseAccount') }}
            </label>
            <select
              id="item-expense-account"
              v-model.number="formExpenseAccount"
              data-testid="item-expense-account"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
            >
              <option :value="null">{{ t('inventoryAccountNone') }}</option>
              <option v-for="account in itemAccounts(expenseAccounts, formExpenseAccount)" :key="account.id" :value="account.id">
                {{ accountLabel(account) }}
              </option>
            </select>
          </div>
          <div v-if="formType === 'inventory'">
            <label class="text-sm font-medium" for="item-asset-account">
              {{ t('inventoryInventoryAssetAccount') }}
            </label>
            <select
              id="item-asset-account"
              v-model.number="formAssetAccount"
              data-testid="item-asset-account"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
            >
              <option :value="null">{{ t('inventoryAccountNone') }}</option>
              <option v-for="account in itemAccounts(assetAccounts, formAssetAccount)" :key="account.id" :value="account.id">
                {{ accountLabel(account) }}
              </option>
            </select>
          </div>
          <div v-if="formType === 'inventory'">
            <label class="text-sm font-medium" for="item-cogs-account">
              {{ t('inventoryCogsAccount') }}
            </label>
            <select
              id="item-cogs-account"
              v-model.number="formCogsAccount"
              data-testid="item-cogs-account"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
            >
              <option :value="null">{{ t('inventoryAccountNone') }}</option>
              <option v-for="account in itemAccounts(cogsAccounts, formCogsAccount)" :key="account.id" :value="account.id">
                {{ accountLabel(account) }}
              </option>
            </select>
          </div>
          <div class="flex items-end gap-4 sm:col-span-2">
            <label class="flex items-center gap-2 text-sm font-medium">
              <input v-model="formActive" data-testid="item-active" type="checkbox" />
              {{ t('inventoryActive') }}
            </label>
          </div>
        </div>
        <div v-if="formType === 'bundle'" class="mt-5 rounded-md border border-border p-4" data-testid="item-components">
          <div class="flex items-center justify-between">
            <h4 class="text-sm font-semibold">{{ t('inventoryBundleComponents') }}</h4>
            <button type="button" class="rounded-md border border-border px-2 py-1 text-xs" data-testid="add-component" @click="formComponents.push({ component_item_id: null, quantity: '1' })">
              {{ t('inventoryAddComponent') }}
            </button>
          </div>
          <div v-for="(row, index) in formComponents" :key="index" class="mt-2 flex items-end gap-2">
            <label class="flex-1 text-sm">
              {{ t('inventoryComponentItem') }}
              <select v-model.number="row.component_item_id" class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2" data-testid="component-item">
                <option :value="null">{{ t('inventoryAccountNone') }}</option>
                <option v-for="option in componentItemOptions" :key="option.id" :value="option.id">{{ option.name }}</option>
              </select>
            </label>
            <label class="w-24 text-sm">
              {{ t('inventoryQty') }}
              <input v-model="row.quantity" inputmode="decimal" class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2" data-testid="component-qty" />
            </label>
            <button type="button" class="pb-2 text-sm" @click="formComponents.splice(index, 1)">×</button>
          </div>
        </div>
        <div v-if="formType === 'inventory' && (!editingItem || !editingItem.track_inventory)" class="mt-5 grid gap-4 sm:grid-cols-2" data-testid="item-opening">
          <label class="text-sm">
            {{ t('inventoryOpeningQty') }}
            <input v-model="formOpeningQty" inputmode="decimal" class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2" data-testid="opening-qty" />
          </label>
          <label class="text-sm">
            {{ t('inventoryOpeningCost') }}
            <input v-model="formOpeningCost" inputmode="decimal" class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2" data-testid="opening-cost" />
          </label>
        </div>
        <div class="mt-5 flex flex-wrap gap-2">
          <button
            type="submit"
            data-testid="save-item"
            class="inline-flex h-10 items-center justify-center rounded-md bg-primary px-4 text-sm font-medium text-primary-foreground disabled:opacity-60"
            :disabled="busy"
          >
            {{ t('inventorySaveItem') }}
          </button>
          <button
            type="button"
            data-testid="cancel-item"
            class="inline-flex h-10 items-center justify-center rounded-md border border-border bg-card px-4 text-sm font-medium"
            @click="closeItemForm"
          >
            {{ t('inventoryCancel') }}
          </button>
        </div>
      </form>



      <form v-if="!catalogOnly" class="mt-4 flex flex-wrap items-center gap-3" @submit.prevent="perform(() => refreshTrackedItems(1))">
        <input v-model="itemSearch" type="search" @input="searchItems" :aria-label="t('inventoryItemSearch')" :placeholder="t('inventoryItemSearch')" class="ui-field max-w-sm">
        <button class="ui-button ui-button-outline" :disabled="busy"><UiIcon name="magnifying-glass" /> {{ t('inventorySearch') }}</button>
        <label class="flex items-center gap-2">
          <input v-model="lowStockOnly" type="checkbox" :disabled="busy" @change="perform(() => refreshTrackedItems(1))">
          {{ t('inventoryLowStockOnly') }}
        </label>
      </form>

      <p v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('inventoryLoading') }}</p>

      <template v-else>
        <p
          v-if="!visibleItems.length"
          class="mt-6 rounded-lg border border-border bg-card px-4 py-6 text-sm text-muted-foreground"
          data-testid="items-empty"
        >
          {{ t(catalogOnly ? 'inventoryItemsEmpty' : 'inventoryTrackedEmpty') }}
        </p>

        <div v-if="!catalogOnly && visibleItems.length" class="mt-4 space-y-3 lg:hidden">
          <RouterLink v-for="item in visibleItems" :key="item.id" :to="`/${slug}/inventory/items/${item.id}`" class="ui-card block p-4">
            <div class="flex items-center justify-between gap-2">
              <span class="min-w-0 break-words font-medium">{{ item.name }}</span>
              <UiBadge v-if="item.low_stock" tone="warning">{{ t('inventoryLow') }}</UiBadge>
            </div>
            <p class="mt-1 text-sm font-mono text-muted-foreground">{{ item.sku || '—' }}</p>
            <div class="mt-3 flex justify-between gap-2">
              <span class="text-sm text-muted-foreground">{{ t('inventoryOnHand') }}: {{ item.qty_on_hand }}</span>
              <span class="font-mono font-semibold">{{ formatCents(item.value_cents ?? 0) }}</span>
            </div>
          </RouterLink>
        </div>
        <div v-if="visibleItems.length" class="ui-card mt-4 overflow-x-auto" :class="{ 'hidden lg:block': !catalogOnly }">
          <table class="ui-table" data-testid="item-table">
            <thead class="bg-muted">
              <tr>
                <th v-if="!catalogOnly">{{ t('inventoryColName') }}</th>
                <th>{{ t('inventoryColSku') }}</th>
                <th v-if="catalogOnly">{{ t('inventoryColName') }}</th>
                <th v-if="catalogOnly">{{ t('inventoryColType') }}</th>
                <th v-if="catalogOnly">{{ t('inventoryColTracked') }}</th>
                <th class="text-right">{{ t(catalogOnly ? 'inventoryColQty' : 'inventoryOnHand') }}</th>
                <th v-if="!catalogOnly" class="text-right">{{ t('inventoryAverageUnitCost') }}</th>
                <th v-if="!catalogOnly" class="text-right">{{ t('inventoryAssetValue') }}</th>
                <th v-else class="text-right">{{ t('inventoryColPrice') }}</th>
                <th v-if="!catalogOnly" class="text-right">{{ t('inventoryReorderAt') }}</th>
                <th v-if="catalogOnly">{{ t('inventoryColActive') }}</th>
                <th><span :class="{ 'sr-only': !catalogOnly }">{{ t('inventoryColActions') }}</span></th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="item in visibleItems"
                :key="item.id"
                class="border-t border-border align-top"
                :data-testid="`item-row-${item.id}`"
              >
                <td v-if="!catalogOnly" class="min-w-32 break-words">
                  <RouterLink :to="`/${slug}/inventory/items/${item.id}`" class="font-medium hover:underline">{{ item.name }}</RouterLink>
                  <UiBadge v-if="item.low_stock" tone="warning" class="ml-2">{{ t('inventoryLow') }}</UiBadge>
                </td>
                <td class="font-mono text-muted-foreground">{{ item.sku || '—' }}</td>
                <td v-if="catalogOnly" class="font-medium">{{ item.name }}</td>
                <td v-if="catalogOnly">{{ typeLabel(item.type) }}</td>
                <td v-if="catalogOnly">
                  {{ item.track_inventory ? t('inventoryTrackedYes') : t('inventoryTrackedNo') }}
                </td>
                <td
                  class="px-3 py-2 text-right font-mono tabular-nums"
                  :data-testid="`item-qty-${item.id}`"
                >
                  {{ item.qty_on_hand }}
                </td>
                <td v-if="!catalogOnly"
                  class="px-3 py-2 text-right font-mono tabular-nums"
                  :data-testid="`item-avg-cost-${item.id}`"
                >
                  {{ formatCents(item.avg_cost_cents) }}
                </td>
                <td class="px-3 py-2 text-right font-mono tabular-nums">
                  {{ formatCents(catalogOnly ? item.default_price_cents : item.value_cents ?? 0) }}
                </td>
                <td v-if="!catalogOnly" class="text-right font-mono tabular-nums whitespace-nowrap">{{ item.reorder_point || '—' }}</td>
                <td v-if="catalogOnly">
                  <span
                    :data-testid="`item-status-${item.id}`"
                    class="rounded-full px-2 py-0.5 text-xs font-medium"
                    :class="
                      item.active ? 'bg-positive-bg text-positive' : 'bg-muted text-muted-foreground'
                    "
                  >
                    {{ item.active ? t('inventoryActive') : t('inventoryInactive') }}
                  </span>
                </td>
                <td class="px-3 py-2">
                  <button
                    type="button"
                    v-if="catalogOnly"
                    :data-testid="`edit-item-${item.id}`"
                    class="inline-flex h-8 items-center justify-center rounded-md border border-border bg-card px-3 text-xs font-medium disabled:opacity-60"
                    :disabled="busy"
                    @click="openEditItem(item)"
                  >
                    {{ t('inventoryEdit') }}
                  </button>
                  <RouterLink v-else :to="`/${slug}/inventory/items/${item.id}`" class="ui-button ui-button-ghost ui-button-icon" :aria-label="item.name">
                    <UiIcon name="arrow-right" />
                  </RouterLink>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <nav v-if="itemPages > 1" :aria-label="t('inventoryItemsHeading')" class="mt-4 flex items-center justify-end gap-3 text-sm">
          <button type="button" class="rounded-md border border-border px-3 py-2 disabled:opacity-50" :disabled="busy || itemPage <= 1" @click="perform(() => refreshTrackedItems(itemPage - 1))">{{ t('inventoryPreviousPage') }}</button>
          <span>{{ itemPage }} / {{ itemPages }}</span>
          <button type="button" class="rounded-md border border-border px-3 py-2 disabled:opacity-50" :disabled="busy || itemPage >= itemPages" @click="perform(() => refreshTrackedItems(itemPage + 1))">{{ t('inventoryNextPage') }}</button>
        </nav>
      </template>
      <section v-if="!catalogOnly" class="mt-4 text-sm text-muted-foreground">
        <details>
          <summary class="w-fit">{{ t('inventoryCategoriesHeading') }}</summary>
          <p
          v-if="!categories.length"
          class="mt-3 text-sm text-muted-foreground"
          data-testid="categories-empty"
        >
          {{ t('inventoryCategoriesEmpty') }}
          </p>
          <ul v-else class="mt-3 flex flex-wrap gap-2" data-testid="category-list">
          <li
            v-for="category in categories"
            :key="category.id"
            class="rounded-full border border-border bg-muted px-3 py-1 text-sm"
          >
            {{ category.name }}
            <span v-if="category.parent_id"> · {{ categories.find((row) => row.id === category.parent_id)?.name }}</span>
            <span v-if="category.is_active === false"> · Inactive</span>
          </li>
          </ul>
        </details>
      </section>
    </section>

    <section v-else-if="tab === 'adjustments'" class="mt-4" data-testid="adjustments-panel">


      <p v-if="!adjustmentItems.length" class="mt-3 text-sm text-muted-foreground">
        {{ t('inventoryNoTrackedItems') }}
      </p>

      <UiModal :open="adjustmentFormOpen" :label="t('inventoryAdjustmentFormHeading')" class="max-w-3xl" @close="closeAdjustmentForm">
        <form
          v-if="adjustmentFormOpen"
          class="p-5"
          data-testid="adjustment-form"
          @submit.prevent="saveAdjustment"
        >
          <h3 class="text-lg font-semibold">{{ t('inventoryAdjustmentFormHeading') }}</h3>
          <Notice v-if="adjustmentError" kind="error" :message="adjustmentError" class="mt-3" />
          <div class="mt-4 grid gap-4 sm:grid-cols-3">
            <div>
              <label class="text-sm font-medium" for="adjustment-date">
                {{ t('inventoryAdjustmentDate') }}
              </label>
              <input
                id="adjustment-date"
                v-model="adjustmentDate"
                data-testid="adjustment-date"
                class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
                type="date"
              />
            </div>
            <div>
              <label class="text-sm font-medium" for="adjustment-reason">
                {{ t('inventoryAdjustmentReason') }}
              </label>
              <select
                id="adjustment-reason"
                v-model="adjustmentReason"
                data-testid="adjustment-reason"
                class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
              >
                <option v-for="reason in reasons" :key="reason" :value="reason">
                  {{ reasonLabel(reason) }}
                </option>
              </select>
            </div>
            <div>
              <label class="text-sm font-medium" for="adjustment-notes">
                {{ t('inventoryAdjustmentNotes') }}
              </label>
              <input
                id="adjustment-notes"
                v-model="adjustmentNotes"
                data-testid="adjustment-notes"
                class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
                type="text"
                autocomplete="off"
              />
            </div>
          </div>

          <h4 class="mt-5 text-sm font-semibold">{{ t('inventoryAdjustmentLines') }}</h4>
          <div class="mt-2 space-y-3">
            <div
              v-for="(line, index) in adjustmentLines"
              :key="line.key"
              class="grid items-end gap-3 rounded-md border border-border p-3 sm:grid-cols-4"
              :data-testid="`adjustment-line-${index}`"
            >
              <div>
                <label class="text-xs font-medium" :for="`line-item-${index}`">
                  {{ t('inventoryLineItem') }}
                </label>
                <select
                  :id="`line-item-${index}`"
                  v-model.number="line.item_id"
                  :data-testid="`line-item-${index}`"
                  class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
                >
                  <option :value="null">{{ t('inventoryLineItemPlaceholder') }}</option>
                  <option v-for="item in adjustmentItems" :key="item.id" :value="item.id">
                    {{ item.sku ? `${item.sku} — ${item.name}` : item.name }}
                  </option>
                </select>
              </div>
              <div>
                <label class="text-xs font-medium" :for="`line-qty-${index}`">
                  {{ t('inventoryLineQty') }}
                </label>
                <input
                  :id="`line-qty-${index}`"
                  v-model="line.qty_change"
                  :data-testid="`line-qty-${index}`"
                  class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2 text-right font-mono"
                  type="text"
                  inputmode="decimal"
                />
              </div>
              <div v-if="lineNeedsCost(line)">
                <label class="text-xs font-medium" :for="`line-cost-${index}`">
                  {{ t('inventoryLineUnitCost') }}
                </label>
                <input
                  :id="`line-cost-${index}`"
                  v-model="line.unit_cost"
                  :data-testid="`line-cost-${index}`"
                  class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2 text-right font-mono"
                  type="text"
                  inputmode="decimal"
                />
              </div>
              <div v-else class="text-xs text-muted-foreground">
                {{ t('inventoryLineCostHint') }}
              </div>
              <label v-if="trackClasses" class="text-xs font-medium">
                Class
                <select v-model.number="line.class_id" :data-testid="`line-class-${index}`" class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2">
                  <option :value="null">No class</option>
                  <option v-for="row in classes" :key="row.id" :value="row.id">{{ row.name }}</option>
                </select>
              </label>
              <label v-if="trackLocations" class="text-xs font-medium">
                Location
                <select v-model.number="line.location_id" :data-testid="`line-location-${index}`" class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2">
                  <option :value="null">No location</option>
                  <option v-for="row in locations" :key="row.id" :value="row.id">{{ row.name }}</option>
                </select>
              </label>
              <div>
                <button
                  type="button"
                  :data-testid="`remove-line-${index}`"
                  class="inline-flex h-9 items-center justify-center rounded-md border border-destructive px-3 text-xs font-medium text-destructive disabled:opacity-40"
                  :disabled="adjustmentLines.length === 1"
                  @click="removeAdjustmentLine(line.key)"
                >
                  {{ t('inventoryRemoveLine') }}
                </button>
              </div>
            </div>
          </div>
          <div class="mt-4 flex flex-wrap gap-2">
            <button
              type="button"
              data-testid="add-line"
              class="inline-flex h-9 items-center justify-center rounded-md border border-border bg-card px-3 text-sm font-medium"
              @click="addAdjustmentLine"
            >
              {{ t('inventoryAddLine') }}
            </button>
          </div>
          <div class="mt-5 flex flex-wrap gap-2">
            <button
              type="submit"
              data-testid="save-adjustment"
              class="inline-flex h-10 items-center justify-center rounded-md bg-primary px-4 text-sm font-medium text-primary-foreground disabled:opacity-60"
              :disabled="busy"
            >
              {{ t('inventoryAdjustmentSave') }}
            </button>
            <button
              type="button"
              data-testid="cancel-adjustment"
              class="inline-flex h-10 items-center justify-center rounded-md border border-border bg-card px-4 text-sm font-medium"
              @click="closeAdjustmentForm"
            >
              {{ t('inventoryCancel') }}
            </button>
          </div>
        </form>
      </UiModal>

      <UiModal :open="!!postTarget" :label="t('inventoryConfirmPost')" class="max-w-lg" @close="closePost">
        <form
          v-if="postTarget"
          class="p-5"
          data-testid="post-form"
          @submit.prevent="confirmPost"
        >
          <h3 class="text-lg font-semibold">
            {{ t('inventoryPostHeading', { no: postTarget.adjustment_no }) }}
          </h3>
          <Notice v-if="postError || errorText" kind="error" :message="postError || errorText" class="mt-3" />
          <div class="mt-4 max-w-md">
            <label class="text-sm font-medium" for="post-offset-account">
              {{ t('inventoryOffsetAccount') }}
            </label>
            <select
              id="post-offset-account"
              v-model.number="postOffsetAccount"
              data-testid="post-offset-account"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
            >
              <option :value="null">{{ t('inventoryAccountNone') }}</option>
              <option v-for="account in activeAccounts" :key="account.id" :value="account.id">
                {{ accountLabel(account) }}
              </option>
            </select>
          </div>
          <div class="mt-5 flex flex-wrap gap-2">
            <button
              type="submit"
              data-testid="confirm-post"
              class="inline-flex h-10 items-center justify-center rounded-md bg-primary px-4 text-sm font-medium text-primary-foreground disabled:opacity-60"
              :disabled="busy"
            >
              {{ t('inventoryConfirmPost') }}
            </button>
            <button
              type="button"
              data-testid="cancel-post"
              class="inline-flex h-10 items-center justify-center rounded-md border border-border bg-card px-4 text-sm font-medium"
              @click="closePost"
            >
              {{ t('inventoryCancel') }}
            </button>
          </div>
        </form>
      </UiModal>

      <form class="mt-4 flex flex-wrap items-center gap-3" @submit.prevent="perform(() => refreshAdjustments(1))">
        <input v-model="adjustmentSearch" type="search" @input="searchAdjustments" :aria-label="t('inventoryAdjustmentSearch')" :placeholder="t('inventoryAdjustmentSearch')" class="ui-field max-w-sm">
        <button class="ui-button ui-button-outline" :disabled="busy"><UiIcon name="magnifying-glass" /> {{ t('inventorySearch') }}</button>
      </form>

      <p v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('inventoryLoading') }}</p>

      <template v-else>
        <p
          v-if="!adjustments.length"
          class="mt-6 rounded-lg border border-border bg-card px-4 py-6 text-sm text-muted-foreground"
          data-testid="adjustments-empty"
        >
          {{ t('inventoryAdjustmentsEmpty') }}
        </p>

        <div v-else class="mt-6 overflow-x-auto rounded-lg border border-border bg-card">
          <table class="ui-table" data-testid="adjustment-table">
            <thead class="bg-muted">
              <tr>
                <th class="px-3 py-2 font-medium">{{ t('inventoryColAdjustmentNo') }}</th>
                <th class="px-3 py-2 font-medium">{{ t('inventoryColDate') }}</th>
                <th class="px-3 py-2 font-medium">{{ t('inventoryColReason') }}</th>
                <th class="text-right">{{ t('inventoryAdjustmentLines') }}</th>
                <th>{{ t('inventoryColStatus') }}</th>
                <th class="px-3 py-2 font-medium">{{ t('inventoryColActions') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="adjustment in adjustments"
                :key="adjustment.id"
                class="border-t border-border align-top"
                :data-testid="`adjustment-row-${adjustment.id}`"
              >
                <td class="px-3 py-2 font-mono font-medium whitespace-nowrap">{{ adjustment.adjustment_no }}</td>
                <td class="px-3 py-2 whitespace-nowrap">{{ adjustment.adjustment_date }}</td>
                <td>
                  {{ reasonLabel(adjustment.reason) }}
                  <p v-if="adjustment.notes" class="mt-0.5 text-xs text-muted-foreground">{{ adjustment.notes }}</p>
                </td>
                <td class="text-right font-mono tabular-nums">{{ adjustment.line_count ?? adjustment.lines.length }}</td>
                <td class="px-3 py-2">
                  <span
                    :data-testid="`adjustment-status-${adjustment.id}`"
                    class="rounded-full px-2 py-0.5 text-xs font-medium"
                    :class="statusClass(adjustment.status)"
                  >
                    {{ statusLabel(adjustment.status) }}
                  </span>
                </td>
                <td class="px-3 py-2">
                  <div class="flex flex-wrap gap-2">
                    <button
                      v-if="adjustment.status === 'draft'"
                      type="button"
                      :data-testid="`post-adjustment-${adjustment.id}`"
                      class="inline-flex h-8 items-center justify-center rounded-md bg-primary px-3 text-xs font-medium text-primary-foreground disabled:opacity-60"
                      :disabled="busy"
                      @click="openPost(adjustment)"
                    >
                      {{ t('inventoryPost') }}
                    </button>
                    <button
                      v-if="adjustment.status === 'posted'"
                      type="button"
                      :data-testid="`void-adjustment-${adjustment.id}`"
                      class="inline-flex h-8 items-center justify-center rounded-md border border-destructive px-3 text-xs font-medium text-destructive disabled:opacity-60"
                      :disabled="busy"
                      @click="voidAdjustment(adjustment)"
                    >
                      {{ t('inventoryVoid') }}
                    </button>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <nav v-if="adjustmentPages > 1" :aria-label="t('inventoryAdjustmentsHeading')" class="mt-4 flex items-center justify-end gap-3 text-sm">
          <button type="button" class="rounded-md border border-border px-3 py-2 disabled:opacity-50" :disabled="busy || adjustmentPage <= 1" @click="perform(() => refreshAdjustments(adjustmentPage - 1))">{{ t('inventoryPreviousPage') }}</button>
          <span>{{ adjustmentPage }} / {{ adjustmentPages }}</span>
          <button type="button" class="rounded-md border border-border px-3 py-2 disabled:opacity-50" :disabled="busy || adjustmentPage >= adjustmentPages" @click="perform(() => refreshAdjustments(adjustmentPage + 1))">{{ t('inventoryNextPage') }}</button>
        </nav>
      </template>
    </section>

    <section v-else class="mt-6" data-testid="valuation-panel">
      <form class="flex flex-wrap items-end gap-3" @submit.prevent="loadValuation">
        <div>
          <label class="text-sm font-medium" for="valuation-date">
            {{ t('inventoryValuationAsOf') }}
          </label>
          <input
            id="valuation-date"
            v-model="valuationDate"
            data-testid="valuation-date"
            class="mt-1 rounded-md border border-border bg-card px-3 py-2"
            type="date"
            required
          />
        </div>
        <button
          type="submit"
          data-testid="valuation-refresh"
          class="inline-flex h-10 items-center justify-center rounded-md bg-primary px-4 text-sm font-medium text-primary-foreground disabled:opacity-60"
          :disabled="valuationLoading"
        >
          {{ t('inventoryValuationShow') }}
        </button>
        <span
          v-if="valuation"
          data-testid="costing-method"
          class="rounded-full border border-border bg-muted px-3 py-1 text-sm font-medium"
        >
          {{ costingLabel }}
        </span>
      </form>

      <Notice v-if="valuationError" kind="error" :message="valuationError" class="mt-4" />

      <p v-if="valuationLoading" class="mt-6 text-sm text-muted-foreground">
        {{ t('inventoryValuationLoading') }}
      </p>

      <template v-else-if="valuation">
        <div class="mt-6 grid gap-3 sm:grid-cols-3">
          <div class="rounded-lg border border-border bg-card px-4 py-4">
            <p class="text-sm text-muted-foreground">{{ t('inventoryValuationTotal') }}</p>
            <p
              class="mt-1 font-mono text-xl font-semibold tabular-nums"
              data-testid="valuation-total"
            >
              {{ formatCents(valuation.total_valuation_cents) }}
            </p>
          </div>
          <div class="rounded-lg border border-border bg-card px-4 py-4">
            <p class="text-sm text-muted-foreground">{{ t('inventoryValuationLedger') }}</p>
            <p
              class="mt-1 font-mono text-xl font-semibold tabular-nums"
              data-testid="valuation-ledger"
            >
              {{ formatCents(valuation.ledger_inventory_balance_cents) }}
            </p>
          </div>
          <div class="rounded-lg border border-border bg-card px-4 py-4">
            <p class="text-sm text-muted-foreground">{{ t('inventoryValuationDifference') }}</p>
            <p
              class="mt-1 font-mono text-xl font-semibold tabular-nums"
              data-testid="valuation-difference"
            >
              {{ formatCents(valuation.difference_cents) }}
            </p>
            <span
              data-testid="valuation-status"
              class="mt-2 inline-block rounded-full px-2 py-0.5 text-xs font-medium"
              :class="
                reconciled ? 'bg-positive-bg text-positive' : 'bg-danger-bg text-destructive'
              "
            >
              {{
                reconciled
                  ? t('inventoryValuationReconciled')
                  : t('inventoryValuationVariance')
              }}
            </span>
          </div>
        </div>

        <p
          v-if="!valuation.items.length"
          class="mt-6 rounded-lg border border-border bg-card px-4 py-6 text-sm text-muted-foreground"
          data-testid="valuation-empty"
        >
          {{ t('inventoryValuationEmpty') }}
        </p>

        <div v-else class="mt-6 overflow-x-auto rounded-lg border border-border bg-card">
          <table class="w-full text-left text-sm" data-testid="valuation-table">
            <thead class="bg-muted">
              <tr>
                <th class="px-3 py-2 font-medium">{{ t('inventoryColSku') }}</th>
                <th class="px-3 py-2 font-medium">{{ t('inventoryColName') }}</th>
                <th class="px-3 py-2 text-right font-medium">{{ t('inventoryValuationColQty') }}</th>
                <th class="px-3 py-2 text-right font-medium">
                  {{ t('inventoryValuationColAvgCost') }}
                </th>
                <th class="px-3 py-2 text-right font-medium">
                  {{ t('inventoryValuationColValue') }}
                </th>
                <th class="px-3 py-2 font-medium">{{ t('inventoryValuationColLayers') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="item in valuation.items"
                :key="item.id"
                class="border-t border-border align-top"
                :data-testid="`valuation-row-${item.id}`"
              >
                <td class="px-3 py-2 font-mono">{{ item.sku || '—' }}</td>
                <td class="px-3 py-2 font-medium">{{ item.name }}</td>
                <td class="px-3 py-2 text-right font-mono tabular-nums">
                  {{ item.qty_on_hand }}
                </td>
                <td class="px-3 py-2 text-right font-mono tabular-nums">
                  {{ formatCents(item.avg_cost_cents) }}
                </td>
                <td
                  class="px-3 py-2 text-right font-mono tabular-nums"
                  :data-testid="`valuation-value-${item.id}`"
                >
                  {{ formatCents(item.total_value_cents) }}
                </td>
                <td class="px-3 py-2">
                  <ul
                    v-if="item.layers.length"
                    class="space-y-1 text-xs"
                    :data-testid="`valuation-layers-${item.id}`"
                  >
                    <li
                      v-for="layer in item.layers"
                      :key="layer.id"
                      class="font-mono tabular-nums"
                      :data-testid="`valuation-layer-${layer.id}`"
                    >
                      {{ layerSummary(layer) }}
                    </li>
                  </ul>
                  <span v-else class="text-xs text-muted-foreground">
                    {{ t('inventoryValuationNoLayers') }}
                  </span>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </template>
    </section>
  </component>
</template>
