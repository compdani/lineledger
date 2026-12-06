<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { cachedMe } from '@/auth/session'
import type { CompanyMembership } from '@/auth/types'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import SettingsLayout from '@/components/SettingsLayout.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiModal from '@/components/ui/UiModal.vue'
import {
  reportGroupMessage,
  reportGroupsApi,
  type CombinedAccountRef,
  type CombinedLineSetting,
  type ReportGroup,
  type ReportGroupsApi,
} from '@/reports/groups'

const props = defineProps<{
  api?: ReportGroupsApi
  companies?: CompanyMembership[]
}>()
const api = props.api ?? reportGroupsApi
const route = useRoute()
const router = useRouter()
const company = computed(() => String(route.params.company ?? cachedMe('staff')?.current_company ?? ''))

const companyOptions = computed<CompanyMembership[]>(() => props.companies ?? cachedMe('staff')?.companies ?? [])
const editingId = computed(() => (typeof route.params.group === 'string' ? route.params.group : ''))
const isEdit = computed(() => route.name === 'report-groups-edit' && editingId.value !== '')

const groups = ref<ReportGroup[]>([])
const loading = ref(true)
const busy = ref(false)
const error = ref('')
const status = ref('')
const creating = ref(false)

const form = reactive({
  name: '',
  currency: '',
  companies: [] as string[],
  settings: {} as ReportGroup['settings'],
  updated: '',
})
const originalCompanies = ref<string[]>([])
const accountLabels = ref<Record<string, Record<string, string>>>({})
const canEdit = ref(true)

const lineModalOpen = ref(false)
const editingLineIndex = ref<number | null>(null)
const lineForm = reactive({
  name: '',
  type: 'asset',
  subtype: '',
  cash_flow_activity: '',
})

const accountTypeOptions: Array<{ value: string; label: string }> = [
  { value: 'asset', label: 'Asset' },
  { value: 'liability', label: 'Liability' },
  { value: 'equity', label: 'Equity' },
  { value: 'income', label: 'Income' },
  { value: 'expense', label: 'Expense' },
]

const accountSubtypeOptions: Array<{ value: string; label: string }> = [
  { value: 'bank', label: 'Bank' },
  { value: 'accounts_receivable', label: 'Accounts Receivable' },
  { value: 'undeposited_funds', label: 'Undeposited Funds' },
  { value: 'inventory', label: 'Inventory' },
  { value: 'current_asset', label: 'Current Asset' },
  { value: 'fixed_asset', label: 'Fixed Asset' },
  { value: 'other_asset', label: 'Other Asset' },
  { value: 'accounts_payable', label: 'Accounts Payable' },
  { value: 'credit_card', label: 'Credit Card' },
  { value: 'tax_payable', label: 'Tax Payable' },
  { value: 'current_liability', label: 'Current Liability' },
  { value: 'long_term_liability', label: 'Long-Term Liability' },
  { value: 'other_liability', label: 'Other Liability' },
  { value: 'equity', label: 'Equity' },
  { value: 'retained_earnings', label: 'Retained Earnings' },
  { value: 'income', label: 'Income' },
  { value: 'cost_of_goods_sold', label: 'Cost of Goods Sold' },
  { value: 'expense', label: 'Expense' },
]

const cashFlowActivityOptions: Array<{ value: string; label: string }> = [
  { value: '', label: 'Auto (classify by type)' },
  { value: 'operating', label: 'Operating' },
  { value: 'investing', label: 'Investing' },
  { value: 'financing', label: 'Financing' },
]

const lines = computed<CombinedLineSetting[]>(() => form.settings.lines ?? [])

function typeLabel(value: string): string {
  return accountTypeOptions.find((opt) => opt.value === value)?.label ?? value
}

function subtypeLabel(value: string): string {
  return accountSubtypeOptions.find((opt) => opt.value === value)?.label ?? value.replace(/_/g, ' ').replace(/^[a-z]/, (c) => c.toUpperCase())
}

function activityLabel(value: string): string {
  return cashFlowActivityOptions.find((opt) => opt.value === value)?.label ?? value
}

function accountLabel(refItem: CombinedAccountRef): string {
  return accountLabels.value[refItem.company]?.[String(refItem.account)] ?? `Account #${refItem.account}`
}

function resetForm(): void {
  form.name = ''
  form.currency = ''
  form.companies = []
  form.settings = {}
  form.updated = ''
  originalCompanies.value = []
  accountLabels.value = {}
  canEdit.value = true
}

function setCreateOpen(open: boolean): void {
  resetForm()
  error.value = ''
  creating.value = open
}

function sameCompanies(left: string[], right: string[]): boolean {
  if (left.length !== right.length) return false
  const sortedLeft = [...left].sort()
  const sortedRight = [...right].sort()
  return sortedLeft.every((id, index) => id === sortedRight[index])
}

function companyName(id: string): string {
  return companyOptions.value.find((entry) => entry.id === id)?.name ?? id
}

function describe(err: unknown): string {
  return reportGroupMessage(err)
}

async function loadList(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    groups.value = (await api.list()).items
  } catch (err) {
    error.value = describe(err)
  } finally {
    loading.value = false
  }
}

async function loadGroup(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    const group = await api.get(editingId.value)
    form.name = group.name
    form.currency = group.currency_code ?? ''
    form.companies = [...group.companies]
    form.settings = group.settings ?? {}
    form.updated = group.updated ?? ''
    originalCompanies.value = [...group.companies]
    accountLabels.value = group.account_labels ?? {}
    canEdit.value = group.can_edit !== false
  } catch (err) {
    error.value = describe(err)
  } finally {
    loading.value = false
  }
}

function load(): Promise<void> {
  return isEdit.value ? loadGroup() : loadList()
}

function toggleCompany(id: string): void {
  form.companies = form.companies.includes(id)
    ? form.companies.filter((existing) => existing !== id)
    : [...form.companies, id]
}

async function persistSettings(nextSettings: ReportGroup['settings'], successText: string): Promise<void> {
  busy.value = true
  error.value = ''
  status.value = ''
  try {
    await api.update(editingId.value, {
      name: form.name.trim(),
      companies: form.companies,
      settings: nextSettings,
      ...(form.updated ? { updated: form.updated } : {}),
    })
    status.value = successText
    await loadGroup()
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function save(): Promise<void> {
  if (!form.name.trim()) {
    error.value = 'Enter a group name.'
    return
  }
  if (form.companies.length < 2) {
    error.value = 'Pick at least two companies to combine.'
    return
  }
  if (form.companies.length > 10) {
    error.value = 'A group can combine at most ten companies.'
    return
  }
  busy.value = true
  error.value = ''
  status.value = ''
  // Changing members invalidates the stored account maps: a removed company's
  // accounts would fail validation. Send an empty settings object so the server
  // reseeds default combined lines for the new company set.
  const membershipChanged = isEdit.value && !sameCompanies(form.companies, originalCompanies.value)
  const payload = {
    name: form.name.trim(),
    companies: form.companies,
    settings: membershipChanged ? {} : form.settings,
    ...(form.updated ? { updated: form.updated } : {}),
  }
  try {
    if (isEdit.value) {
      await api.update(editingId.value, payload)
      status.value = 'Report group saved.'
      await loadGroup()
    } else {
      const created = await api.create(payload)
      status.value = 'Report group created.'
      setCreateOpen(false)
      await router.push({ name: 'report-groups-edit', params: { group: created.id } })
    }
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function reseedMappings(): Promise<void> {
  await persistSettings({}, 'Mappings refreshed.')
}

function openNewLine(): void {
  editingLineIndex.value = null
  lineForm.name = ''
  lineForm.type = 'asset'
  lineForm.subtype = ''
  lineForm.cash_flow_activity = ''
  error.value = ''
  lineModalOpen.value = true
}

function openEditLine(index: number): void {
  const line = lines.value[index]
  if (!line) return
  editingLineIndex.value = index
  lineForm.name = line.name
  lineForm.type = line.type
  lineForm.subtype = line.subtype ?? ''
  lineForm.cash_flow_activity = line.cash_flow_activity ?? ''
  error.value = ''
  lineModalOpen.value = true
}

async function saveLine(): Promise<void> {
  const name = lineForm.name.trim()
  if (!name) {
    error.value = 'Enter a line name.'
    return
  }
  const nextLines = lines.value.map((line) => ({ ...line, accounts: [...(line.accounts ?? [])] }))
  const updatedLine: CombinedLineSetting = {
    name,
    type: lineForm.type,
    ...(lineForm.subtype ? { subtype: lineForm.subtype } : {}),
    ...(lineForm.cash_flow_activity ? { cash_flow_activity: lineForm.cash_flow_activity } : {}),
    accounts: editingLineIndex.value !== null ? nextLines[editingLineIndex.value]?.accounts ?? [] : [],
  }
  if (editingLineIndex.value !== null) {
    nextLines[editingLineIndex.value] = updatedLine
  } else {
    nextLines.push(updatedLine)
  }
  lineModalOpen.value = false
  await persistSettings({ ...form.settings, lines: nextLines }, 'Line saved.')
}

async function removeLine(index: number): Promise<void> {
  const target = lines.value[index]
  if (!target) return
  const nextLines = lines.value.map((line) => ({ ...line, accounts: [...(line.accounts ?? [])] }))
  nextLines.splice(index, 1)
  for (const refItem of target.accounts ?? []) {
    nextLines.push({
      name: accountLabel(refItem),
      type: target.type,
      ...(target.subtype ? { subtype: target.subtype } : {}),
      ...(target.cash_flow_activity ? { cash_flow_activity: target.cash_flow_activity } : {}),
      accounts: [refItem],
    })
  }
  await persistSettings({ ...form.settings, lines: nextLines }, 'Line removed; its accounts were split out.')
}

async function moveAccount(fromLineIndex: number, accountIndex: number, toLineIndex: number): Promise<void> {
  if (fromLineIndex === toLineIndex || Number.isNaN(toLineIndex)) return
  const nextLines = lines.value.map((line) => ({ ...line, accounts: [...(line.accounts ?? [])] }))
  const source = nextLines[fromLineIndex]
  const dest = nextLines[toLineIndex]
  if (!source || !dest) return
  const [moved] = source.accounts.splice(accountIndex, 1)
  if (!moved) return
  dest.accounts.push(moved)
  const cleaned = nextLines.filter((line) => line.accounts.length > 0 || line === dest)
  await persistSettings({ ...form.settings, lines: cleaned }, 'Account mapping updated.')
}

async function removeGroup(id: string): Promise<void> {
  busy.value = true
  error.value = ''
  try {
    await api.remove(id)
    status.value = 'Report group deleted.'
    if (isEdit.value) {
      await router.push({ name: 'report-groups-index' })
      return
    }
    await loadList()
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

watch([isEdit, editingId], load, { immediate: true })
</script>

<template>
  <AppShell>
    <SettingsLayout v-if="!isEdit">
      <div class="flex flex-wrap items-end justify-between gap-4">
        <div>
          <h2 class="text-base font-semibold">Combined reports</h2>
          <p class="mt-1 text-sm text-muted-foreground">Combine reports across companies you belong to.</p>
        </div>
        <button type="button" class="ui-button ui-button-primary" data-testid="report-group-new" :disabled="loading" @click="setCreateOpen(true)">
          <UiIcon name="plus" /> New group
        </button>
      </div>

      <Notice v-if="error && !creating" class="mt-4" kind="error" :message="error" />
      <Notice v-else-if="status" class="mt-4" kind="status" :message="status" />
      <p v-if="loading" class="mt-4 text-sm text-muted-foreground" role="status">Loading report groups…</p>

      <ul v-else-if="groups.length" class="mt-6 space-y-3" data-testid="report-groups-table">
        <li v-for="group in groups" :key="group.id" class="ui-card flex flex-wrap items-center justify-between gap-3 bg-card p-4" data-testid="report-group-row">
          <div class="min-w-0">
            <div class="flex flex-wrap items-center gap-2">
              <span class="font-medium">{{ group.name }}</span>
              <UiBadge v-if="group.currency_code">{{ group.currency_code }}</UiBadge>
              <UiBadge v-if="group.can_edit === false" tone="info">Shared</UiBadge>
            </div>
            <p class="mt-1 text-sm text-muted-foreground">
              {{ group.companies.map(companyName).join(', ') }}
            </p>
          </div>
          <div class="flex flex-wrap items-center gap-1 text-sm">
            <template v-if="company">
              <RouterLink :to="`/${company}/report-groups/${group.id}/balance-sheet`" class="ui-button ui-button-ghost ui-button-sm">
                Balance Sheet
              </RouterLink>
              <RouterLink :to="`/${company}/report-groups/${group.id}/income-statement`" class="ui-button ui-button-ghost ui-button-sm" :data-testid="`report-group-income-${group.id}`">
                Income Statement
              </RouterLink>
              <RouterLink :to="`/${company}/report-groups/${group.id}/cash-flow`" class="ui-button ui-button-ghost ui-button-sm">
                Cash Flow
              </RouterLink>
              <RouterLink :to="`/${company}/report-groups/${group.id}/trial-balance`" class="ui-button ui-button-ghost ui-button-sm">
                Trial Balance
              </RouterLink>
            </template>
            <RouterLink v-if="group.can_edit !== false" :to="{ name: 'report-groups-edit', params: { group: group.id } }" class="ui-button ui-button-ghost ui-button-sm" :data-testid="`report-group-edit-${group.id}`">
              <UiIcon name="pencil" /> Edit
            </RouterLink>
            <button v-if="group.can_edit !== false" type="button" class="ui-button ui-button-ghost ui-button-sm text-destructive" :data-testid="`report-group-delete-${group.id}`" @click="removeGroup(group.id)">
              <UiIcon name="trash" /> Delete
            </button>
          </div>
        </li>
      </ul>
      <p v-else class="mt-6 py-8 text-center text-sm text-muted-foreground">No combined report groups yet.</p>

      <UiModal :open="creating" label="New combined report group" class="max-w-lg" @close="setCreateOpen(false)">
        <form v-if="creating" class="space-y-5 p-6" data-testid="report-group-form" @submit.prevent="save">
          <div>
            <h2 class="text-lg font-semibold">New combined report group</h2>
            <p class="mt-1 text-sm text-muted-foreground">Pick two to ten companies that share a currency.</p>
          </div>
          <Notice v-if="error" kind="error" :message="error" />
          <label class="grid gap-1 text-sm font-medium">
            Group name
            <input v-model="form.name" required maxlength="255" autofocus class="ui-field" data-testid="report-group-name" />
          </label>
          <fieldset class="grid gap-2">
            <legend class="text-sm font-medium">Companies</legend>
            <label v-for="option in companyOptions" :key="option.id" class="flex items-center gap-2 text-sm">
              <input
                type="checkbox"
                :checked="form.companies.includes(option.id)"
                :data-testid="`report-group-company-${option.id}`"
                @change="toggleCompany(option.id)"
              />
              {{ option.name }}
            </label>
          </fieldset>
          <div class="flex justify-end gap-2">
            <button type="button" class="ui-button ui-button-outline" data-testid="report-group-cancel" @click="setCreateOpen(false)">Cancel</button>
            <button type="submit" :disabled="busy" class="ui-button ui-button-primary" data-testid="report-group-save">
              Create group
            </button>
          </div>
        </form>
      </UiModal>
    </SettingsLayout>

    <template v-else>
      <div class="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 class="text-2xl font-semibold">Combined report group</h1>
          <p class="mt-1 text-sm text-muted-foreground">Map accounts across companies into combined lines.</p>
        </div>
        <div class="flex items-center gap-2">
          <RouterLink v-if="company" :to="`/${company}/report-groups/${editingId}/balance-sheet`" class="ui-button ui-button-outline">
            <UiIcon name="chart-bar" /> View reports
          </RouterLink>
          <RouterLink :to="{ name: 'report-groups-index' }" class="ui-button ui-button-ghost">
            <UiIcon name="arrow-left" /> Back
          </RouterLink>
        </div>
      </div>

      <Notice v-if="error && !lineModalOpen" class="mt-4" kind="error" :message="error" />
      <Notice v-else-if="status" class="mt-4" kind="status" :message="status" />
      <p v-if="loading" class="mt-4 text-sm text-muted-foreground" role="status">Loading report groups…</p>

      <div v-else class="mt-6 grid grid-cols-1 gap-6 lg:grid-cols-3">
        <div class="space-y-6">
          <p v-if="!canEdit" class="rounded-lg border border-border bg-card p-4 text-sm text-muted-foreground" data-testid="report-group-readonly">
            You can view this combined group, but only its creator can edit it.
          </p>

          <form class="space-y-6" data-testid="report-group-form" @submit.prevent="save">
            <div class="ui-card space-y-3 bg-card p-4">
              <label class="grid gap-1 text-sm font-medium">
                Group name
                <input v-model="form.name" required maxlength="255" :disabled="!canEdit" class="ui-field" data-testid="report-group-name" />
              </label>
              <button v-if="canEdit" type="submit" :disabled="busy" class="ui-button ui-button-primary ui-button-sm" data-testid="report-group-save">
                Save
              </button>
            </div>

            <div class="ui-card space-y-3 bg-card p-4">
              <div class="flex items-center gap-2">
                <h2 class="text-sm font-semibold">Companies</h2>
                <UiBadge v-if="form.currency">{{ form.currency }}</UiBadge>
              </div>
              <fieldset class="space-y-2">
                <legend class="sr-only">Companies</legend>
                <label v-for="option in companyOptions" :key="option.id" class="flex items-center gap-2 rounded-md bg-muted px-3 py-2 text-sm">
                  <input
                    type="checkbox"
                    :disabled="!canEdit"
                    :checked="form.companies.includes(option.id)"
                    :data-testid="`report-group-company-${option.id}`"
                    @change="toggleCompany(option.id)"
                  />
                  <span>{{ option.name }}</span>
                </label>
              </fieldset>
            </div>
          </form>

          <div v-if="canEdit" class="ui-card space-y-3 bg-card p-4">
            <button type="button" :disabled="busy" class="ui-button ui-button-outline ui-button-sm w-full justify-center" data-testid="reseed-button" @click="reseedMappings">
              <UiIcon name="arrow-path" /> Auto-map accounts by code
            </button>
            <p class="text-xs text-muted-foreground">Reseeds combined lines by matching account codes across the selected companies.</p>
            <hr class="border-border" />
            <button type="button" :disabled="busy" class="ui-button ui-button-danger ui-button-sm w-full justify-center" data-testid="report-group-delete-current" @click="removeGroup(editingId)">
              <UiIcon name="trash" /> Delete group
            </button>
          </div>
        </div>

        <div class="lg:col-span-2">
          <div class="mb-3 flex items-center justify-between gap-3">
            <h2 class="text-sm font-semibold">Combined lines</h2>
            <button v-if="canEdit" type="button" class="ui-button ui-button-outline ui-button-sm" data-testid="new-line-button" @click="openNewLine">
              <UiIcon name="plus" /> New line
            </button>
          </div>
          <p class="mb-3 text-xs text-muted-foreground">Lines drive the Income Statement, Balance Sheet, and Cash Flow Statement. The Trial Balance always lists individual accounts.</p>

          <div v-if="lines.length" class="space-y-3" data-testid="combined-lines-list">
            <div v-for="(line, lineIndex) in lines" :key="`${lineIndex}-${line.name}`" class="ui-card bg-card" data-testid="line-row">
              <div class="flex flex-wrap items-center justify-between gap-2 border-b border-border px-4 py-2">
                <div class="flex flex-wrap items-center gap-2">
                  <span class="font-medium">{{ line.name }}</span>
                  <UiBadge>{{ typeLabel(line.type) }}</UiBadge>
                  <UiBadge v-if="line.subtype">{{ subtypeLabel(line.subtype) }}</UiBadge>
                  <UiBadge v-if="line.cash_flow_activity" tone="info">Cash flow: {{ activityLabel(line.cash_flow_activity) }}</UiBadge>
                </div>
                <div v-if="canEdit" class="flex items-center gap-1">
                  <button type="button" class="ui-button ui-button-ghost ui-button-icon" :aria-label="`Edit ${line.name}`" :data-testid="`edit-line-${lineIndex}`" @click="openEditLine(lineIndex)">
                    <UiIcon name="pencil" />
                  </button>
                  <button type="button" class="ui-button ui-button-ghost ui-button-icon text-destructive" :aria-label="`Delete ${line.name}`" :data-testid="`delete-line-${lineIndex}`" @click="removeLine(lineIndex)">
                    <UiIcon name="trash" />
                  </button>
                </div>
              </div>
              <div class="divide-y divide-border">
                <div v-for="(refItem, accIndex) in line.accounts ?? []" :key="`${refItem.company}-${refItem.account}`" class="flex flex-wrap items-center justify-between gap-2 px-4 py-2 text-sm">
                  <span class="min-w-0 truncate">
                    <span class="text-muted-foreground">{{ companyName(refItem.company) }}</span>
                    · {{ accountLabel(refItem) }}
                  </span>
                  <select
                    v-if="canEdit"
                    class="ui-field w-auto py-1 text-xs"
                    :value="lineIndex"
                    :aria-label="`Move ${accountLabel(refItem)} to line`"
                    :data-testid="`move-account-${lineIndex}-${accIndex}`"
                    @change="moveAccount(lineIndex, accIndex, Number(($event.target as HTMLSelectElement).value))"
                  >
                    <option v-for="(target, targetIndex) in lines" :key="`${targetIndex}-${target.name}`" :value="targetIndex">
                      {{ target.name }}
                    </option>
                  </select>
                </div>
                <div v-if="!(line.accounts?.length)" class="px-4 py-2 text-sm text-muted-foreground">No accounts mapped.</div>
              </div>
            </div>
          </div>
          <p v-else class="py-8 text-center text-sm text-muted-foreground">No lines yet. Add companies and save to auto-map accounts.</p>
        </div>
      </div>

      <UiModal :open="lineModalOpen" :label="editingLineIndex !== null ? 'Edit line' : 'New line'" class="max-w-lg" @close="lineModalOpen = false">
        <form v-if="lineModalOpen" class="space-y-4 p-6" data-testid="line-form" @submit.prevent="saveLine">
          <h2 class="text-lg font-semibold">{{ editingLineIndex !== null ? 'Edit line' : 'New line' }}</h2>
          <Notice v-if="error" kind="error" :message="error" />
          <label class="grid gap-1 text-sm font-medium">
            Name
            <input v-model="lineForm.name" required maxlength="255" autofocus class="ui-field" data-testid="line-name-input" />
          </label>
          <label class="grid gap-1 text-sm font-medium">
            Type
            <select v-model="lineForm.type" required class="ui-field" data-testid="line-type-select">
              <option v-for="option in accountTypeOptions" :key="option.value" :value="option.value">{{ option.label }}</option>
            </select>
          </label>
          <label class="grid gap-1 text-sm font-medium">
            Subtype (optional)
            <select v-model="lineForm.subtype" class="ui-field" data-testid="line-subtype-select">
              <option value="">—</option>
              <option v-for="option in accountSubtypeOptions" :key="option.value" :value="option.value">{{ option.label }}</option>
            </select>
          </label>
          <label class="grid gap-1 text-sm font-medium">
            Cash flow activity
            <select v-model="lineForm.cash_flow_activity" class="ui-field" data-testid="line-cash-flow-activity-select">
              <option v-for="option in cashFlowActivityOptions" :key="option.value" :value="option.value">{{ option.label }}</option>
            </select>
            <span class="text-xs font-normal text-muted-foreground">Override which activity this line appears under on the combined Cash Flow Statement. Only applies to balance-sheet lines.</span>
          </label>
          <div class="flex justify-end gap-2 pt-2">
            <button type="button" class="ui-button ui-button-outline" data-testid="line-cancel-button" @click="lineModalOpen = false">Cancel</button>
            <button type="submit" :disabled="busy" class="ui-button ui-button-primary" data-testid="line-save-button">Save</button>
          </div>
        </form>
      </UiModal>
    </template>
  </AppShell>
</template>
