<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useRoute } from 'vue-router'
import AppShell from '@/components/AppShell.vue'
import SettingsLayout from '@/components/SettingsLayout.vue'
import Notice from '@/components/Notice.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiModal from '@/components/ui/UiModal.vue'
import type { EditLocksApi } from '@/editlock/api'
import { useServerEditLock } from '@/editlock/useEditLock'
import {
  salesTemplatesApi,
  SalesTemplatesApiError,
  type FormStylePayload,
  type FormStyleRow,
  type SalesTemplatesApi,
} from '@/documents/salesTemplatesApi'

const props = defineProps<{ api?: SalesTemplatesApi; locks?: EditLocksApi }>()
const api = props.api ?? salesTemplatesApi
const route = useRoute()
const slug = computed(() => String(route.params.company ?? ''))
const lock = useServerEditLock({ locks: props.locks })

const rows = ref<FormStyleRow[]>([])
const loading = ref(true)
const busy = ref(false)
const error = ref('')
const notice = ref('')
const editorOpen = ref(false)
const editing = ref<FormStyleRow | null>(null)
const pending = ref<FormStyleRow | null>(null)
const form = reactive<FormStylePayload>({
  name: '',
  layout: 'classic',
  show_logo: true,
  accent_color: '',
  footer_message: '',
  is_default: false,
  is_active: true,
})

const field = 'ui-field mt-1'
const button = 'ui-button ui-button-outline'
const primary = 'ui-button ui-button-primary'

function describe(err: unknown): string {
  if (err instanceof SalesTemplatesApiError) {
    return err.status === 0 ? 'The server could not be reached.' : err.message
  }
  return err instanceof Error ? err.message : 'The form-style request failed.'
}

async function load(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    rows.value = (await api.listFormStyles(slug.value)).items
  } catch (err) {
    error.value = describe(err)
  } finally {
    loading.value = false
  }
}

function reset(): void {
  form.name = ''
  form.layout = 'classic'
  form.show_logo = true
  form.accent_color = ''
  form.footer_message = ''
  form.is_default = false
  form.is_active = true
}

async function openCreate(): Promise<void> {
  await lock.release()
  reset()
  editing.value = null
  error.value = ''
  editorOpen.value = true
}

async function openEdit(row: FormStyleRow): Promise<void> {
  pending.value = row
  if (!await lock.begin(slug.value, 'form_styles', row.record_id ?? '')) {
    return
  }
  pending.value = null
  editing.value = row
  form.name = row.name
  form.layout = row.layout || 'classic'
  form.show_logo = row.show_logo
  form.accent_color = row.accent_color ?? ''
  form.footer_message = row.footer_message ?? ''
  form.is_default = row.is_default
  form.is_active = row.is_active
  error.value = ''
  editorOpen.value = true
}

async function close(): Promise<void> {
  editorOpen.value = false
  editing.value = null
  pending.value = null
  await lock.release()
}

async function takeOver(): Promise<void> {
  const row = pending.value ?? editing.value
  if (!row) return
  if (await lock.takeOver(slug.value, 'form_styles', row.record_id ?? '')) {
    await openEdit(row)
  }
}

async function submit(): Promise<void> {
  if (busy.value) return
  busy.value = true
  error.value = ''
  const payload: FormStylePayload = {
    name: form.name,
    layout: form.layout,
    show_logo: form.show_logo,
    accent_color: form.accent_color,
    footer_message: form.footer_message,
    is_default: form.is_default,
    is_active: form.is_active,
  }
  try {
    if (editing.value) {
      await api.updateFormStyle(slug.value, editing.value.id, payload, lock.credentials.value)
    } else {
      await api.createFormStyle(slug.value, payload)
    }
    notice.value = 'Form style saved.'
    await close()
    await load()
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

function layoutLabel(layout: string): string {
  return layout === 'airy' ? 'Airy' : 'Classic'
}

onMounted(load)
</script>

<template>
  <AppShell>
    <SettingsLayout>
    <div class="flex flex-wrap items-start justify-between gap-4">
      <div>
        <h2 class="text-base font-semibold">Form styles</h2>
        <p class="mt-2 max-w-2xl text-sm text-muted-foreground">
          Named invoice templates. Each style picks a layout and can override your logo, accent color and footer
          message; choose one on each invoice, or make one the default.
        </p>
      </div>
      <button type="button" :class="primary" data-testid="new-form-style" :disabled="loading || busy" @click="openCreate">
        <UiIcon name="plus" /> New style
      </button>
    </div>

    <div class="mt-4 space-y-3">
      <Notice v-if="error && !editorOpen" kind="error" :message="error" />
      <Notice v-if="notice" kind="status" :message="notice" />
      <div v-if="!editorOpen && (lock.blocked.value || lock.state.value === 'lost')" class="rounded-lg border border-amber-300 bg-amber-50 p-4 text-sm text-amber-900">
        <p class="font-medium">This style is being edited elsewhere.</p>
        <p class="mt-1">{{ lock.message.value }}</p>
        <button v-if="lock.blocked.value" type="button" :class="button" class="mt-3" data-testid="form-style-take-over" @click="takeOver">
          Take over editing
        </button>
      </div>
    </div>

    <UiModal :open="editorOpen" :label="editing ? 'Edit form style' : 'New form style'" class="max-w-lg" @close="close">
    <form v-if="editorOpen" class="space-y-5 p-6" data-testid="form-style-editor" @submit.prevent="submit">
      <h2 class="text-lg font-semibold">{{ editing ? 'Edit form style' : 'New form style' }}</h2>
      <Notice v-if="error" kind="error" :message="error" />
      <div v-if="lock.blocked.value || lock.state.value === 'lost'" class="rounded-lg border border-amber-300 bg-amber-50 p-4 text-sm text-amber-900">
        <p class="font-medium">This style is being edited elsewhere.</p>
        <p class="mt-1">{{ lock.message.value }}</p>
        <button v-if="lock.blocked.value" type="button" :class="button" class="mt-3" data-testid="form-style-take-over" @click="takeOver">
          Take over editing
        </button>
      </div>
      <div class="grid gap-4">
        <label class="text-sm">Name
          <input v-model="form.name" :class="field" required maxlength="255" autofocus data-testid="form-style-name">
        </label>
        <label class="text-sm">Layout
          <select v-model="form.layout" :class="field" data-testid="form-style-layout">
            <option value="classic">Classic — boxed header, bill-to and ship-to side by side</option>
            <option value="airy">Airy — open layout, logo top right, balance due</option>
          </select>
        </label>
        <label class="text-sm">Accent color
          <input v-model="form.accent_color" :class="field" placeholder="#2563eb" maxlength="7" data-testid="form-style-accent">
          <span class="text-xs text-muted-foreground">Tints the invoice title, table headers and total. Leave blank for the standard look.</span>
        </label>
        <label class="text-sm">Footer message
          <textarea v-model="form.footer_message" :class="field" rows="2" data-testid="form-style-footer" />
          <span class="text-xs text-muted-foreground">Overrides the footer message from invoice settings.</span>
        </label>
      </div>
      <div class="grid gap-3 text-sm">
        <label class="flex items-center gap-2"><input v-model="form.show_logo" type="checkbox" data-testid="form-style-show-logo"> Show logo</label>
        <label class="flex items-center gap-2"><input v-model="form.is_default" type="checkbox" data-testid="form-style-default"> Default style</label>
        <label class="flex items-center gap-2"><input v-model="form.is_active" type="checkbox" data-testid="form-style-active"> Active</label>
      </div>
      <div class="flex justify-end gap-2">
        <button type="button" :class="button" data-testid="form-style-cancel" @click="close">Cancel</button>
        <button type="submit" :class="primary" :disabled="busy || lock.blocked.value" data-testid="form-style-save">Save</button>
      </div>
    </form>
    </UiModal>

    <p v-if="loading" class="mt-5 text-sm text-muted-foreground">Loading form styles…</p>
    <div v-else-if="rows.length" class="mt-6 overflow-x-auto rounded-lg border border-border">
      <table class="ui-table" data-testid="form-style-table">
        <thead class="bg-muted"><tr>
          <th class="p-3">Name</th><th class="p-3">Layout</th><th class="p-3 text-center">Default</th>
          <th class="p-3 text-center">Accent</th><th class="p-3"><span class="sr-only">Actions</span></th>
        </tr></thead>
        <tbody>
          <tr v-for="row in rows" :key="row.id" class="border-t border-border" :class="{ 'opacity-60': !row.is_active }" :data-testid="`form-style-row-${row.id}`">
            <td class="p-3 font-medium">{{ row.name }}<span v-if="!row.is_active" class="ml-2 text-xs text-muted-foreground">Inactive</span></td>
            <td class="p-3" data-testid="form-style-layout-cell">{{ layoutLabel(row.layout) }}</td>
            <td class="p-3 text-center">
              <UiBadge v-if="row.is_default" tone="positive">Default</UiBadge>
            </td>
            <td class="p-3 text-center">
              <span v-if="row.accent_color" class="inline-block h-4 w-4 rounded-full border border-border align-middle" :style="{ background: row.accent_color }" :title="row.accent_color" />
              <span v-else>—</span>
            </td>
            <td class="p-3 text-right">
              <button type="button" :class="button" :data-testid="`edit-form-style-${row.id}`" @click="openEdit(row)">Edit</button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <p v-else class="mt-6 text-sm text-muted-foreground">No form styles yet. Invoices use your invoice settings until you add one.</p>
    </SettingsLayout>
  </AppShell>
</template>
