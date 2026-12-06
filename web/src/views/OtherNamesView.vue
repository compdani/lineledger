<script setup lang="ts">
import UiModal from '@/components/ui/UiModal.vue'
import UiRowActions from '@/components/ui/UiRowActions.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiPageHeader from '@/components/ui/UiPageHeader.vue'
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import SettingsLayout from '@/components/SettingsLayout.vue'
import { editLocks, type EditLocksApi } from '@/editlock/api'
import { useServerEditLock } from '@/editlock/useEditLock'
import {
  otherNamesApi,
  OtherNamesApiError,
  type OtherName,
  type OtherNameRole,
  type OtherNamesApi,
} from '@/otherNames/api'

const props = defineProps<{ api?: OtherNamesApi; locks?: EditLocksApi }>()
const api = props.api ?? otherNamesApi
const lock = useServerEditLock({
  locks: props.locks ?? editLocks,
  onError: (err) => {
    error.value = err instanceof Error ? err.message : t('otherNamesLoadFailed')
  },
})
const { t } = useI18n()
const route = useRoute()
const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))

const rows = ref<OtherName[]>([])
const loading = ref(true)
const busy = ref(false)
const error = ref('')
const status = ref('')
const formOpen = ref(false)
const editing = ref<OtherName | null>(null)
const conversion = ref<{ row: OtherName; role: OtherNameRole }>()
const formError = ref('')
const form = reactive({ displayName: '', notes: '', active: true })
const formDuplicate = computed(() => {
  const name = form.displayName.trim().toLowerCase()
  if (!name) return false
  return rows.value.some(
    (row) => row.id !== editing.value?.id && row.active && row.display_name.trim().toLowerCase() === name,
  )
})

async function load(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    rows.value = await api.list(slug.value)
  } catch (err) {
    error.value = describe(err)
  } finally {
    loading.value = false
  }
}

function describe(err: unknown): string {
  if (err instanceof OtherNamesApiError) {
    return err.message
  }
  return t('otherNamesLoadFailed')
}

function openCreate(): void {
  editing.value = null
  form.displayName = ''
  form.notes = ''
  form.active = true
  formError.value = ''
  formOpen.value = true
}

async function openEdit(row: OtherName): Promise<void> {
  if (!(await lock.begin(slug.value, 'contacts', row.record_id))) {
    return
  }
  editing.value = row
  form.displayName = row.display_name
  form.notes = row.notes
  form.active = row.active
  formError.value = ''
  formOpen.value = true
}

function closeForm(): void {
  formOpen.value = false
  editing.value = null
  formError.value = ''
  void lock.release()
}

async function withLease(row: OtherName, action: (lease: { token?: string; version?: string }) => Promise<void>): Promise<void> {
  if (!(await lock.begin(slug.value, 'contacts', row.record_id))) {
    return
  }
  try {
    await action(lock.credentials.value ?? {})
  } finally {
    await lock.release()
  }
}

async function save(): Promise<void> {
  if (!form.displayName.trim()) {
    formError.value = t('otherNamesNameRequired')
    return
  }
  busy.value = true
  formError.value = ''
  status.value = ''
  try {
    const payload = {
      display_name: form.displayName.trim(),
      notes: form.notes.trim(),
      active: form.active,
      ...(editing.value ? { expected_updated: editing.value.updated } : {}),
    }
    const saved = editing.value
      ? await api.update(slug.value, editing.value.id, payload, lock.credentials.value)
      : await api.create(slug.value, payload)
    if (saved.duplicate_name_warning) {
      status.value = t('otherNamesDuplicateWarning')
    } else {
      status.value = t('otherNamesSaved')
    }
    closeForm()
    await load()
  } catch (err) {
    formError.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function toggleActive(row: OtherName): Promise<void> {
  error.value = ''
  status.value = ''
  try {
    await withLease(row, async (lease) => {
      await api.update(slug.value, row.id, {
        display_name: row.display_name,
        notes: row.notes,
        active: !row.active,
        expected_updated: row.updated,
      }, lease)
    })
    await load()
  } catch (err) {
    error.value = describe(err)
  }
}

function openConversion(row: OtherName, role: OtherNameRole): void {
  error.value = ''
  conversion.value = { row, role }
}

function closeConversion(): void {
  if (!busy.value) conversion.value = undefined
}

const conversionPrompt = computed(() => {
  if (!conversion.value) return ''
  const { row, role } = conversion.value
  const key = role === 'is_vendor' ? 'Vendor' : role === 'is_customer' ? 'Customer' : 'Employee'
  return t(`otherNamesConvertConfirm${key}`, { name: row.display_name })
})

async function confirmConversion(): Promise<void> {
  if (!conversion.value || busy.value) return
  const { row, role } = conversion.value
  busy.value = true
  error.value = ''
  status.value = ''
  try {
    await withLease(row, async (lease) => {
      await api.convert(slug.value, row.id, role, lease)
      conversion.value = undefined
      status.value = t('otherNamesConverted')
      await load()
    })
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

onMounted(load)
</script>

<template>
  <AppShell>
    <SettingsLayout>

    <UiPageHeader :title="t('otherNamesTitle')" :description="t('otherNamesIntro')">
      <button
        type="button"
        data-testid="other-name-new"
        class="ui-button ui-button-primary"
        @click="openCreate"
      >
        <UiIcon name="plus" /> {{ t('otherNamesNew') }}
      </button>
    </UiPageHeader>

    <div class="mt-4 space-y-3">
      <Notice v-if="error" kind="error" :message="error" />
      <Notice v-if="status" kind="status" :message="status" />
    </div>

    <UiModal v-if="formOpen" :open="true" :label="editing ? t('otherNamesEdit') : t('otherNamesNew')" class="max-w-lg" @close="closeForm">
    <form class="p-5 sm:p-6" data-testid="other-name-form" @submit.prevent="save">
      <h2 class="text-lg font-semibold">{{ editing ? t('otherNamesEdit') : t('otherNamesNew') }}</h2>
      <Notice v-if="formError" class="mt-3" kind="error" :message="formError" />
      <label class="mt-4 block text-sm">
        {{ t('otherNamesName') }}
        <input v-model="form.displayName" data-testid="other-name-name" class="ui-field px-3 py-2" required />
      </label>
      <p v-if="formDuplicate" class="mt-1 text-xs text-amber-700" data-testid="other-name-duplicate">
        {{ t('otherNamesDuplicateWarning') }}
      </p>
      <label class="mt-4 block text-sm">
        {{ t('otherNamesNotes') }}
        <textarea v-model="form.notes" data-testid="other-name-notes" rows="3" class="ui-field px-3 py-2" />
      </label>
      <label class="mt-4 flex items-center gap-2 text-sm">
        <input v-model="form.active" data-testid="other-name-active" type="checkbox" />
        {{ t('otherNamesActive') }}
      </label>
      <div class="mt-5 flex gap-2">
        <button type="submit" data-testid="other-name-save" class="ui-button ui-button-primary" :disabled="busy">
          {{ busy ? t('working') : t('save') }}
        </button>
        <button type="button" class="ui-button ui-button-outline" @click="closeForm">
          {{ t('cancel') }}
        </button>
      </div>
    </form>
    </UiModal>

    <p v-if="loading" class="mt-4 text-sm text-muted-foreground" role="status">{{ t('loading') }}</p>
    <div v-else class="mt-6 ui-card">
      <table class="ui-table">
        <thead class="bg-muted">
          <tr>
            <th class="px-4 py-2 text-left font-medium">{{ t('otherNamesName') }}</th>
            <th class="px-4 py-2 text-right font-medium"></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="row in rows" :key="row.id" class="border-t border-border" :class="row.active ? '' : 'opacity-50'" data-testid="other-name-row">
            <td class="px-4 py-2">
              <p class="font-medium">{{ row.display_name }}</p>
              <p v-if="row.notes" class="text-xs text-muted-foreground">{{ row.notes }}</p>
              <span v-if="!row.active" class="text-xs text-muted-foreground">{{ t('otherNamesInactive') }}</span>
            </td>
            <td class="px-4 py-2">
              <UiRowActions :label="`Actions for ${row.display_name}`" testid="other-name-actions">
                <button type="button" class="ui-menu-item" data-testid="other-name-edit" @click="openEdit(row)">
                  {{ t('edit') }}
                </button>
                <button type="button" class="ui-menu-item" data-testid="other-name-toggle" @click="toggleActive(row)">
                  {{ row.active ? t('otherNamesDeactivate') : t('otherNamesActivate') }}
                </button>
                <button type="button" class="ui-menu-item" data-testid="other-name-convert-vendor" @click="openConversion(row, 'is_vendor')">
                  {{ t('otherNamesConvertVendor') }}
                </button>
                <button type="button" class="ui-menu-item" data-testid="other-name-convert-customer" @click="openConversion(row, 'is_customer')">
                  {{ t('otherNamesConvertCustomer') }}
                </button>
                <button type="button" class="ui-menu-item" data-testid="other-name-convert-employee" @click="openConversion(row, 'is_employee')">
                  {{ t('otherNamesConvertEmployee') }}
                </button>
              </UiRowActions>
            </td>
          </tr>
          <tr v-if="rows.length === 0">
            <td colspan="2" class="px-4 py-6 text-center text-sm text-muted-foreground" data-testid="other-name-empty">
              {{ t('otherNamesEmpty') }}
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <UiModal v-if="conversion" :open="true" label="Convert other name" class="max-w-md" @close="closeConversion">
      <form class="space-y-4 p-5 sm:p-6" @submit.prevent="confirmConversion">
        <h2 class="text-lg font-semibold">Convert other name</h2>
        <p class="text-sm">{{ conversionPrompt }}</p>
        <Notice v-if="error" kind="error" :message="error" />
        <div class="flex justify-end gap-2">
          <button type="button" class="ui-button ui-button-ghost" :disabled="busy" @click="closeConversion">Cancel</button>
          <button type="submit" class="ui-button ui-button-primary" :disabled="busy" data-testid="other-name-confirm-convert">Convert</button>
        </div>
      </form>
    </UiModal>
    </SettingsLayout>
  </AppShell>
</template>
