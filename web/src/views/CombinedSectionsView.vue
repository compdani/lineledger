<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import {
  reportGroupMessage,
  reportGroupsApi,
  type CombinedReportApi,
  type CombinedSection,
  type ReportGroup,
} from '@/reports/groups'

interface CombinedLine {
  name: string
  type: string
  subtype?: string
  cash_flow_activity?: string
  accounts?: Array<{ company: string; account: number }>
}

const props = defineProps<{
  statement: 'income-statement' | 'balance-sheet' | 'cash-flow'
  api?: CombinedReportApi
}>()
const api = props.api ?? reportGroupsApi
const route = useRoute()
const company = computed(() => String(route.params.company ?? ''))
const groupId = computed(() => String(route.params.group ?? ''))

const group = ref<ReportGroup>()
const lines = ref<CombinedLine[]>([])
const sections = ref<CombinedSection[]>([])
const loading = ref(true)
const busy = ref(false)
const error = ref('')
const status = ref('')
const canEdit = ref(true)
const newNames = ref<Record<string, string>>({})

const anchorLabels: Record<string, string> = {
  income: 'Income',
  cogs: 'Cost of Goods Sold',
  expense: 'Expenses',
  asset: 'Assets',
  liability: 'Liabilities',
  equity: 'Equity',
  operating: 'Operating Activities',
  investing: 'Investing Activities',
  financing: 'Financing Activities',
}
const anchorOrder: Record<string, string[]> = {
  'income-statement': ['income', 'cogs', 'expense'],
  'balance-sheet': [
    'bank', 'accounts_receivable', 'undeposited_funds', 'inventory', 'current_asset', 'fixed_asset', 'other_asset', 'asset',
    'accounts_payable', 'credit_card', 'tax_payable', 'current_liability', 'long_term_liability', 'other_liability', 'liability',
    'equity', 'retained_earnings', 'unrestricted_net_assets', 'restricted_net_assets', 'endowment_net_assets',
  ],
  'cash-flow': ['operating', 'investing', 'financing'],
}

const title = computed(() => {
  switch (props.statement) {
    case 'income-statement': return 'Combined Income Statement sections'
    case 'balance-sheet': return 'Combined Balance Sheet sections'
    default: return 'Combined Cash Flow sections'
  }
})

function lineBucket(line: CombinedLine): string {
  if (props.statement === 'income-statement') {
    if (line.subtype === 'cost_of_goods_sold' || line.subtype === 'cogs') return 'cogs'
    if (line.type === 'income') return 'income'
    if (line.type === 'expense') return 'expense'
    return ''
  }
  if (props.statement === 'balance-sheet') {
    if (['asset', 'liability', 'equity'].includes(line.type)) return line.subtype || line.type
    return ''
  }
  if (line.subtype === 'bank' || line.type === 'income' || line.type === 'expense') return ''
  if (line.cash_flow_activity) return line.cash_flow_activity
  if (line.subtype === 'fixed_asset' || line.subtype === 'other_asset') return 'investing'
  if ([
    'long_term_liability', 'other_liability', 'equity', 'retained_earnings',
    'unrestricted_net_assets', 'restricted_net_assets', 'endowment_net_assets',
  ].includes(line.subtype ?? '')) return 'financing'
  if (line.type === 'asset' || line.type === 'liability') return 'operating'
  if (line.type === 'equity') return 'financing'
  return ''
}

const lineIndexes = computed(() => lines.value.map((line, index) => ({ line, index })))
const anchors = computed(() => {
  const present = new Set(lineIndexes.value.map(({ line }) => lineBucket(line)).filter(Boolean))
  for (const section of sections.value) present.add(section.bucket)
  const order = anchorOrder[props.statement]
  return [...order.filter((anchor) => present.has(anchor)), ...[...present].filter((anchor) => !order.includes(anchor))]
})

function sectionsFor(anchor: string): CombinedSection[] {
  return sections.value.filter((section) => section.bucket === anchor)
}

function assignedLines(): Set<number> {
  const ids = new Set<number>()
  for (const section of sections.value) {
    for (const line of section.lines) ids.add(line)
  }
  return ids
}

function unassignedFor(anchor: string): Array<{ line: CombinedLine; index: number }> {
  const assigned = assignedLines()
  return lineIndexes.value.filter(({ line, index }) => lineBucket(line) === anchor && !assigned.has(index))
}

function sectionLines(section: CombinedSection): Array<{ line: CombinedLine; index: number }> {
  return section.lines
    .map((index) => lineIndexes.value[index])
    .filter((entry): entry is { line: CombinedLine; index: number } => Boolean(entry))
}

function createSection(anchor: string): void {
  const name = (newNames.value[anchor] ?? '').trim()
  if (!name) {
    error.value = 'Enter a section name.'
    return
  }
  if (sectionsFor(anchor).some((section) => section.name === name)) {
    error.value = 'This group already has a section with that name.'
    return
  }
  sections.value.push({ name, bucket: anchor, lines: [] })
  newNames.value[anchor] = ''
  status.value = 'Section added. Save to keep it.'
}

function renameSection(section: CombinedSection, input: HTMLInputElement): void {
  const name = input.value.trim()
  if (!name || sectionsFor(section.bucket).some((other) => other !== section && other.name === name)) {
    error.value = 'Enter a unique section name.'
    input.value = section.name
    return
  }
  error.value = ''
  section.name = name
  status.value = 'Section renamed. Save to keep it.'
}

function moveSection(section: CombinedSection, offset: number): void {
  const peers = sectionsFor(section.bucket)
  const other = peers[peers.indexOf(section) + offset]
  if (!other) return
  const from = sections.value.indexOf(section)
  const to = sections.value.indexOf(other)
  sections.value.splice(from, 1)
  sections.value.splice(to, 0, section)
  status.value = 'Section order changed. Save to keep it.'
}

function removeSection(index: number): void {
  sections.value.splice(index, 1)
  status.value = 'Section removed; its lines are unassigned until you save.'
}

function moveLine(index: number, target: string): void {
  for (const section of sections.value) {
    section.lines = section.lines.filter((line) => line !== index)
  }
  if (target) {
    const section = sections.value.find((entry) => entry.name === target && entry.bucket === lineBucket(lines.value[index]))
    section?.lines.push(index)
  }
  status.value = 'Assignment changed. Save to keep it.'
}

async function saveSections(): Promise<void> {
  busy.value = true
  error.value = ''
  status.value = ''
  try {
    const response = await api.saveSections(groupId.value, props.statement, sections.value)
    sections.value = response.items
    status.value = 'Section mapping saved.'
  } catch (err) {
    error.value = reportGroupMessage(err)
  } finally {
    busy.value = false
  }
}

async function moveActivity(index: number, activity: string): Promise<void> {
  if (!group.value) return
  busy.value = true
  error.value = ''
  status.value = ''
  try {
    const updated = lines.value.map((line, lineIndex) =>
      lineIndex === index ? { ...line, cash_flow_activity: activity } : line,
    )
    const storedSections = (group.value.settings as { sections?: Record<string, CombinedSection[]> }).sections ?? {}
    const cleaned: Record<string, CombinedSection[]> = {}
    for (const [key, list] of Object.entries(storedSections)) {
      cleaned[key] = key === 'cash-flow'
        ? list.map((section) => ({ ...section, lines: section.lines.filter((line) => line !== index) }))
        : list
    }
    const response = await api.update(groupId.value, {
      name: group.value.name,
      companies: group.value.companies,
      settings: { ...group.value.settings, lines: updated, sections: cleaned },
      ...(group.value.updated ? { updated: group.value.updated } : {}),
    })
    group.value = response
    const settings = response.settings as { lines?: CombinedLine[] }
    lines.value = settings.lines ?? updated
    for (const section of sections.value) {
      section.lines = section.lines.filter((line) => line !== index)
    }
    const current = await api.sections(groupId.value, props.statement)
    sections.value = current.items
    status.value = 'Activity changed; the line left its old section.'
  } catch (err) {
    error.value = reportGroupMessage(err)
  } finally {
    busy.value = false
  }
}

watch([company, groupId, () => props.statement], async ([, id], _, onCleanup) => {
  const request = new AbortController()
  onCleanup(() => request.abort())
  if (!id) return
  loading.value = true
  error.value = ''
  try {
    const [loaded, sectionRows] = await Promise.all([
      api.get(id, request.signal),
      api.sections(id, props.statement, request.signal),
    ])
    if (request.signal.aborted) return
    group.value = loaded
    const settings = loaded.settings as { lines?: CombinedLine[] }
    lines.value = settings.lines ?? []
    sections.value = sectionRows.items
    canEdit.value = sectionRows.can_edit
  } catch (err) {
    if (!request.signal.aborted) error.value = reportGroupMessage(err)
  } finally {
    if (!request.signal.aborted) loading.value = false
  }
}, { immediate: true })
</script>

<template>
  <AppShell>
    <div class="flex flex-wrap items-center justify-between gap-4">
      <div>
        <h1 class="text-2xl font-semibold">{{ title }}</h1>
        <p class="mt-1 text-sm text-muted-foreground">{{ group?.name }} · Group combined lines into custom sections with their own subtotal.</p>
      </div>
      <div class="flex items-center gap-2">
        <RouterLink :to="`/${company}/report-groups/${groupId}/${statement}`" class="ui-button ui-button-ghost">
          <UiIcon name="arrow-left" /> Back to report
        </RouterLink>
        <button v-if="canEdit" type="button" :disabled="busy" class="ui-button ui-button-primary" data-testid="combined-sections-save" @click="saveSections">
          Save sections
        </button>
      </div>
    </div>

    <Notice v-if="error" class="mt-4" kind="error" :message="error" />
    <Notice v-else-if="status" class="mt-4" kind="status" :message="status" />
    <p v-if="loading" class="mt-4 text-sm text-muted-foreground" role="status">Loading combined sections…</p>

    <div v-else class="mt-6 space-y-8">
      <section v-for="anchor in anchors" :key="anchor" :data-testid="`combined-anchor-${anchor}`">
        <div class="mb-3 flex flex-wrap items-end justify-between gap-3">
          <h2 class="text-lg font-semibold">{{ anchorLabels[anchor] ?? anchor.replaceAll('_', ' ').replace(/\b\w/g, (letter) => letter.toUpperCase()) ?? anchor }}</h2>
          <form v-if="canEdit" class="flex items-end gap-2" :data-testid="`combined-section-form-${anchor}`" @submit.prevent="createSection(anchor)">
            <label class="grid gap-1 text-sm font-medium">
              New section
              <input v-model="newNames[anchor]" maxlength="255" placeholder="Section name" class="ui-field py-1.5" :data-testid="`combined-new-section-${anchor}`" />
            </label>
            <button type="submit" class="ui-button ui-button-outline ui-button-sm" :data-testid="`combined-add-section-${anchor}`">
              <UiIcon name="plus" /> New section
            </button>
          </form>
        </div>

        <div class="space-y-3">
          <div v-for="(section, position) in sectionsFor(anchor)" :key="section.name" class="ui-card bg-card" :data-testid="`combined-section-${anchor}-${section.name}`">
            <div class="flex flex-wrap items-center justify-between gap-2 border-b border-border px-4 py-2">
              <input
                v-if="canEdit"
                :value="section.name"
                aria-label="Section name"
                maxlength="255"
                class="ui-field w-auto py-1 font-medium"
                :data-testid="`combined-section-name-${section.name}`"
                @change="renameSection(section, $event.target as HTMLInputElement)"
              />
              <span v-else class="font-medium">{{ section.name }}</span>
              <div v-if="canEdit" class="flex items-center gap-1 text-sm">
                <button type="button" class="ui-button ui-button-ghost ui-button-icon" :disabled="position === 0"
                  aria-label="Move section up" :data-testid="`combined-move-up-${section.name}`" @click="moveSection(section, -1)">↑</button>
                <button type="button" class="ui-button ui-button-ghost ui-button-icon" :disabled="position === sectionsFor(anchor).length - 1"
                  aria-label="Move section down" @click="moveSection(section, 1)">↓</button>
                <button type="button" class="ui-button ui-button-ghost ui-button-icon text-destructive" :aria-label="`Remove ${section.name}`" :data-testid="`combined-remove-section-${section.name}`" @click="removeSection(sections.indexOf(section))">
                  <UiIcon name="trash" />
                </button>
              </div>
            </div>
            <div v-if="sectionLines(section).length === 0" class="px-4 py-2 text-sm text-muted-foreground">No lines yet; move one below.</div>
            <ul v-else class="divide-y divide-border">
              <li v-for="entry in sectionLines(section)" :key="entry.index" class="flex flex-wrap items-center justify-between gap-3 px-4 py-2 text-sm" :data-testid="`combined-assigned-${entry.index}`">
                <span class="min-w-40 font-medium">{{ entry.line.name }}</span>
                <div class="flex flex-wrap items-center gap-2">
                  <select class="ui-field w-auto py-1 text-xs" :value="section.name" :disabled="!canEdit" :data-testid="`combined-move-${entry.index}`"
                    @change="moveLine(entry.index, ($event.target as HTMLSelectElement).value)">
                    <option :value="section.name">{{ section.name }}</option>
                    <option value="">Unassigned</option>
                    <option v-for="candidate in sectionsFor(anchor).filter((item) => item.name !== section.name)" :key="candidate.name" :value="candidate.name">{{ candidate.name }}</option>
                  </select>
                  <select v-if="statement === 'cash-flow'" class="ui-field w-auto py-1 text-xs" :value="entry.line.cash_flow_activity ?? ''"
                    :disabled="!canEdit" :data-testid="`combined-activity-${entry.index}`" @change="moveActivity(entry.index, ($event.target as HTMLSelectElement).value)">
                    <option value="">Default activity</option>
                    <option value="operating">Operating</option>
                    <option value="investing">Investing</option>
                    <option value="financing">Financing</option>
                  </select>
                </div>
              </li>
            </ul>
          </div>

          <div class="rounded-lg border border-dashed border-border bg-card/50" :data-testid="`combined-unassigned-${anchor}`">
            <div class="border-b border-border px-4 py-2 text-sm font-medium text-muted-foreground">Unassigned</div>
            <div v-if="unassignedFor(anchor).length === 0" class="px-4 py-2 text-sm text-muted-foreground">Every line has a section.</div>
            <ul v-else class="divide-y divide-border">
              <li v-for="entry in unassignedFor(anchor)" :key="entry.index" class="flex flex-wrap items-center justify-between gap-3 px-4 py-2 text-sm" :data-testid="`combined-unassigned-line-${entry.index}`">
                <span class="min-w-40">{{ entry.line.name }}</span>
                <div class="flex flex-wrap items-center gap-2">
                  <select class="ui-field w-auto py-1 text-xs" value="" :disabled="!canEdit" :data-testid="`combined-assign-${entry.index}`"
                    @change="moveLine(entry.index, ($event.target as HTMLSelectElement).value)">
                    <option value="">Unassigned</option>
                    <option v-for="section in sectionsFor(anchor)" :key="section.name" :value="section.name">{{ section.name }}</option>
                  </select>
                  <select v-if="statement === 'cash-flow'" class="ui-field w-auto py-1 text-xs" :value="entry.line.cash_flow_activity ?? ''"
                    :disabled="!canEdit" :data-testid="`combined-unassigned-activity-${entry.index}`" @change="moveActivity(entry.index, ($event.target as HTMLSelectElement).value)">
                    <option value="">Default activity</option>
                    <option value="operating">Operating</option>
                    <option value="investing">Investing</option>
                    <option value="financing">Financing</option>
                  </select>
                </div>
              </li>
            </ul>
          </div>
        </div>
      </section>
      <p v-if="anchors.length === 0" class="mt-6 text-sm text-muted-foreground">This group has no combined lines to group yet.</p>
    </div>
  </AppShell>
</template>
