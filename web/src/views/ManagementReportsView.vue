<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiModal from '@/components/ui/UiModal.vue'
import {
  managementApi,
  managementMessage,
  type ManagementApi,
  type ReportPackage,
} from '@/reports/management'
import { staffReportApi, type CatalogReport, type StaffReportApi } from '@/reports/staff'

const props = defineProps<{
  api?: ManagementApi
  catalogApi?: Pick<StaffReportApi, 'catalog'>
}>()
const api = props.api ?? managementApi
const catalogApi = props.catalogApi ?? staffReportApi
const route = useRoute()
const company = computed(() => String(route.params.company ?? ''))

const packages = ref<ReportPackage[]>([])
const catalog = ref<CatalogReport[]>([])
const loading = ref(true)
const busy = ref(false)
const error = ref('')
const status = ref('')
const modalOpen = ref(false)
const editingId = ref('')
const newItem = ref('')
const MAX_ITEMS = 20

const presets: Record<string, string> = {
  last_month: 'Last Month',
  last_fiscal_quarter: 'Last Fiscal Quarter',
  last_fiscal_year: 'Last Fiscal Year',
  this_month_to_date: 'This Month-to-date',
  this_fiscal_quarter_to_date: 'This Fiscal Quarter-to-date',
  this_fiscal_year_to_date: 'This Fiscal Year-to-date',
}
const comparisons: Record<string, string> = { off: 'Off', prior_period: 'Prior period', prior_year: 'Prior year' }

const form = reactive({
  name: '',
  title: '',
  subtitle: '',
  preset: 'last_month',
  compare: 'off',
  showCover: true,
  showLogo: true,
  showToc: true,
  preliminary: '',
  endNotes: '',
  items: [] as string[],
})

const reportOptions = computed(() => catalog.value.filter((entry) => entry.printable && entry.available))

function reportLabel(key: string): string {
  return catalog.value.find((entry) => entry.key === key)?.label ?? key
}

function periodLabel(pkg: ReportPackage): string {
  const label = presets[pkg.settings.period_preset] ?? pkg.settings.period_preset
  const basis = comparisons[pkg.settings.comparison_basis] ?? ''
  return basis && basis !== 'Off' ? `${label} · vs ${basis.toLowerCase()}` : label
}

function reset(): void {
  editingId.value = ''
  form.name = ''
  form.title = ''
  form.subtitle = ''
  form.preset = 'last_month'
  form.compare = 'off'
  form.showCover = true
  form.showLogo = true
  form.showToc = true
  form.preliminary = ''
  form.endNotes = ''
  form.items = []
  newItem.value = ''
}

function openCreate(): void {
  reset()
  error.value = ''
  status.value = ''
  modalOpen.value = true
}

function closeModal(): void {
  modalOpen.value = false
  reset()
}

function edit(pkg: ReportPackage): void {
  editingId.value = pkg.id
  form.name = pkg.name
  form.title = pkg.settings.title ?? ''
  form.subtitle = pkg.settings.subtitle ?? ''
  form.preset = pkg.settings.period_preset || 'last_month'
  form.compare = pkg.settings.comparison_basis || 'off'
  form.showCover = pkg.settings.show_cover !== false
  form.showLogo = pkg.settings.show_logo !== false
  form.showToc = pkg.settings.show_toc !== false
  form.preliminary = pkg.settings.preliminary_text ?? ''
  form.endNotes = pkg.settings.end_notes ?? ''
  form.items = (pkg.settings.items ?? []).map((item) => item.report_key)
  error.value = ''
  status.value = ''
  modalOpen.value = true
}

function addItem(): void {
  if (!newItem.value || form.items.length >= MAX_ITEMS || form.items.includes(newItem.value)) return
  form.items.push(newItem.value)
  newItem.value = ''
}

function removeItem(index: number): void {
  form.items.splice(index, 1)
}

function moveItem(index: number, direction: -1 | 1): void {
  const next = index + direction
  if (next < 0 || next >= form.items.length) return
  const [item] = form.items.splice(index, 1)
  form.items.splice(next, 0, item)
}

async function save(): Promise<void> {
  if (!form.name.trim()) {
    error.value = 'Enter a package name.'
    return
  }
  busy.value = true
  error.value = ''
  status.value = ''
  const allowed = new Set(reportOptions.value.map((option) => option.key))
  const settings = {
    title: form.title.trim(),
    subtitle: form.subtitle.trim(),
    period_preset: form.preset,
    comparison_basis: form.compare,
    show_cover: form.showCover,
    show_logo: form.showLogo,
    show_toc: form.showToc,
    preliminary_text: form.preliminary,
    end_notes: form.endNotes,
    items: form.items.filter((key) => allowed.has(key)).map((key) => ({ report_key: key })),
  }
  try {
    if (editingId.value) {
      await api.update(company.value, editingId.value, { name: form.name.trim(), settings })
      status.value = 'Package saved.'
    } else {
      await api.create(company.value, { name: form.name.trim(), settings })
      status.value = 'Package created.'
    }
    closeModal()
    await load()
  } catch (err) {
    error.value = managementMessage(err)
  } finally {
    busy.value = false
  }
}

async function remove(pkg: ReportPackage): Promise<void> {
  busy.value = true
  error.value = ''
  try {
    await api.remove(company.value, pkg.id)
    if (editingId.value === pkg.id) closeModal()
    status.value = 'Package deleted.'
    await load()
  } catch (err) {
    error.value = managementMessage(err)
  } finally {
    busy.value = false
  }
}

async function download(pkg: ReportPackage): Promise<void> {
  busy.value = true
  error.value = ''
  status.value = ''
  try {
    const file = await api.download(company.value, pkg.id)
    const url = URL.createObjectURL(file.blob)
    const anchor = document.createElement('a')
    anchor.href = url
    anchor.download = file.name
    anchor.click()
    window.setTimeout(() => URL.revokeObjectURL(url), 1000)
    status.value = `Downloaded ${file.name}.`
  } catch (err) {
    error.value = managementMessage(err)
  } finally {
    busy.value = false
  }
}

async function load(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    const [rows, catalogResponse] = await Promise.all([
      api.list(company.value),
      catalogApi.catalog(company.value),
    ])
    packages.value = rows.items
    catalog.value = catalogResponse.categories.flatMap((category) => category.reports)
  } catch (err) {
    error.value = managementMessage(err)
  } finally {
    loading.value = false
  }
}

watch(company, (slug) => {
  if (slug) void load()
}, { immediate: true })
</script>

<template>
  <AppShell>
    <div class="flex flex-wrap items-end justify-between gap-4">
      <div>
        <h1 class="text-2xl font-semibold">Management Reports</h1>
        <p class="mt-1 text-sm text-muted-foreground">Bundle reports into a single professional PDF with a cover page and table of contents.</p>
      </div>
      <div class="flex items-center gap-2">
        <RouterLink :to="`/${company}/reports`" class="ui-button ui-button-ghost">
          <UiIcon name="arrow-left" /> Report Center
        </RouterLink>
        <button type="button" class="ui-button ui-button-primary" data-testid="new-package" @click="openCreate">
          <UiIcon name="plus" /> New package
        </button>
      </div>
    </div>

    <Notice v-if="error && !modalOpen" class="mt-4" kind="error" :message="error" />
    <Notice v-else-if="status" class="mt-4" kind="status" :message="status" />
    <p v-if="loading" class="mt-4 text-sm text-muted-foreground" role="status">Loading packages…</p>

    <template v-else>
      <div v-if="packages.length === 0" class="ui-card mt-6 flex items-start gap-3 bg-card p-5" data-testid="packages-empty">
        <UiIcon name="document-duplicate" class="mt-0.5 text-muted-foreground" />
        <div>
          <h2 class="text-sm font-semibold">No report packages yet</h2>
          <p class="mt-1 text-sm text-muted-foreground">Create a package to combine several reports for a period into one polished PDF — ideal for board meetings and month-end reviews.</p>
        </div>
      </div>

      <div v-else class="mt-6 overflow-x-auto rounded-lg border border-border bg-card">
        <table class="ui-table w-full text-left text-sm" data-testid="packages-table">
          <thead class="bg-muted">
            <tr>
              <th class="px-4 py-2 font-medium">Name</th>
              <th class="px-4 py-2 font-medium">Period</th>
              <th class="px-4 py-2 font-medium">Reports</th>
              <th class="px-4 py-2"></th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-for="pkg in packages" :key="pkg.id" data-testid="package-row">
              <td class="px-4 py-2.5 font-medium">{{ pkg.name }}</td>
              <td class="whitespace-nowrap px-4 py-2.5 text-muted-foreground">{{ periodLabel(pkg) }}</td>
              <td class="px-4 py-2.5 text-muted-foreground">
                {{ (pkg.settings.items ?? []).map((item) => reportLabel(item.report_key)).join(', ') || 'No reports' }}
              </td>
              <td class="whitespace-nowrap px-4 py-2.5">
                <div class="flex justify-end gap-1">
                  <button type="button" :disabled="busy" class="ui-button ui-button-ghost ui-button-sm"
                    :data-testid="`download-package-${pkg.id}`" @click="download(pkg)">
                    <UiIcon name="arrow-down-tray" /> Download
                  </button>
                  <button type="button" class="ui-button ui-button-ghost ui-button-sm" :data-testid="`edit-package-${pkg.id}`" @click="edit(pkg)">
                    <UiIcon name="pencil" /> Edit
                  </button>
                  <button type="button" class="ui-button ui-button-ghost ui-button-sm text-destructive" :data-testid="`delete-package-${pkg.id}`" @click="remove(pkg)">
                    <UiIcon name="trash" /> Delete
                  </button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>

    <UiModal :open="modalOpen" :label="editingId ? 'Edit package' : 'New package'" class="max-w-xl" @close="closeModal">
      <form v-if="modalOpen" class="space-y-4 p-6" data-testid="package-form" @submit.prevent="save">
        <div>
          <h2 class="text-lg font-semibold">{{ editingId ? 'Edit package' : 'New package' }}</h2>
          <p class="mt-1 text-sm text-muted-foreground">The period re-resolves each time you download, so "Last Month" always covers the most recent month.</p>
        </div>
        <Notice v-if="error" kind="error" :message="error" />
        <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <label class="grid gap-1 text-sm font-medium">
            Package name
            <input v-model="form.name" required maxlength="255" autofocus class="ui-field" data-testid="package-name" />
          </label>
          <label class="grid gap-1 text-sm font-medium">
            Period
            <select v-model="form.preset" class="ui-field" data-testid="package-period">
              <option v-for="(label, value) in presets" :key="value" :value="value">{{ label }}</option>
            </select>
          </label>
        </div>
        <label class="grid gap-1 text-sm font-medium">
          Compare to
          <select v-model="form.compare" class="ui-field" data-testid="package-comparison">
            <option v-for="(label, value) in comparisons" :key="value" :value="value">{{ label }}</option>
          </select>
          <span class="text-xs font-normal text-muted-foreground">Prior period compares to the immediately preceding period of the same length (December for a January package); prior year compares to the same period one year earlier.</span>
        </label>
        <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <label class="grid gap-1 text-sm font-medium">
            Cover title (optional)
            <input v-model="form.title" maxlength="255" placeholder="Defaults to the package name" class="ui-field" data-testid="package-title" />
          </label>
          <label class="grid gap-1 text-sm font-medium">
            Cover subtitle (optional)
            <input v-model="form.subtitle" maxlength="255" class="ui-field" data-testid="package-subtitle" />
          </label>
        </div>
        <div class="flex flex-wrap gap-6 text-sm">
          <label class="flex items-center gap-2"><input v-model="form.showCover" type="checkbox" data-testid="package-show-cover" /> Cover page</label>
          <label class="flex items-center gap-2"><input v-model="form.showLogo" type="checkbox" data-testid="package-show-logo" /> Logo on cover</label>
          <label class="flex items-center gap-2"><input v-model="form.showToc" type="checkbox" data-testid="package-show-toc" /> Table of contents</label>
        </div>

        <fieldset class="space-y-2">
          <legend class="text-sm font-medium">Reports</legend>
          <p v-if="form.items.length === 0" class="text-sm text-muted-foreground">No reports added yet.</p>
          <ul v-else class="divide-y divide-border rounded-lg border border-border">
            <li v-for="(key, index) in form.items" :key="`${index}-${key}`" class="flex items-center justify-between gap-2 px-3 py-1.5" data-testid="package-item">
              <span class="text-sm">{{ index + 1 }}. {{ reportLabel(key) }}</span>
              <span class="flex gap-1 text-xs">
                <button type="button" :disabled="index === 0" class="ui-button ui-button-ghost ui-button-sm" :data-testid="`item-up-${index}`" @click="moveItem(index, -1)">↑</button>
                <button type="button" :disabled="index === form.items.length - 1" class="ui-button ui-button-ghost ui-button-sm" :data-testid="`item-down-${index}`" @click="moveItem(index, 1)">↓</button>
                <button type="button" class="ui-button ui-button-ghost ui-button-sm text-destructive" :data-testid="`item-remove-${index}`" @click="removeItem(index)">
                  <UiIcon name="x-mark" />
                </button>
              </span>
            </li>
          </ul>
          <div v-if="form.items.length < MAX_ITEMS" class="flex items-end gap-2">
            <label class="grid flex-1 gap-1 text-sm font-medium">
              Add a report
              <select v-model="newItem" class="ui-field" data-testid="package-new-item">
                <option value="">Choose a report…</option>
                <option v-for="option in reportOptions" :key="option.key" :value="option.key">{{ option.label }}</option>
              </select>
            </label>
            <button type="button" class="ui-button ui-button-outline" data-testid="package-add-item" @click="addItem">
              <UiIcon name="plus" /> Add
            </button>
          </div>
          <p v-else class="text-sm text-muted-foreground">A package can include at most {{ MAX_ITEMS }} reports.</p>
        </fieldset>

        <label class="grid gap-1 text-sm font-medium">
          Preliminary text (optional)
          <textarea v-model="form.preliminary" rows="3" maxlength="10000" class="ui-field" data-testid="package-preliminary" />
          <span class="text-xs font-normal text-muted-foreground">Appears on its own page after the cover, before the table of contents.</span>
        </label>
        <label class="grid gap-1 text-sm font-medium">
          End notes (optional)
          <textarea v-model="form.endNotes" rows="3" maxlength="10000" class="ui-field" data-testid="package-end-notes" />
          <span class="text-xs font-normal text-muted-foreground">Appears on its own page after the last report.</span>
        </label>

        <div class="flex justify-end gap-2 pt-2">
          <button type="button" class="ui-button ui-button-ghost" data-testid="package-cancel" @click="closeModal">Cancel</button>
          <button type="submit" :disabled="busy" class="ui-button ui-button-primary" data-testid="package-save">
            Save package
          </button>
        </div>
      </form>
    </UiModal>
  </AppShell>
</template>
