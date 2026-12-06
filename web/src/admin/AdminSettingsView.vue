<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import AdminLayout from '@/admin/AdminLayout.vue'
import { adminApi, adminMessage, isStepUpRequired, type AdminApi, type SiteSettings } from '@/admin/api'
import Notice from '@/components/Notice.vue'

const props = defineProps<{ api?: AdminApi }>()
const api = props.api ?? adminApi
const { t } = useI18n()
const router = useRouter()

const settings = ref<SiteSettings | null>(null)
const sections = ref<Array<{ value: string; label: string }>>([])
const loading = ref(true)
const error = ref('')
const saved = ref('')

onMounted(load)

async function load(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    const loaded = await api.settings()
    settings.value = loaded
    sections.value = loaded.sections ?? []
  } catch (err) {
    if (isStepUpRequired(err)) {
      await router.replace({ name: 'admin-confirm-password', query: { from: '/admin/settings' } })
      return
    }
    error.value = adminMessage(err)
  } finally {
    loading.value = false
  }
}

function sectionEnabled(value: string): boolean {
  return !(settings.value?.disabled_sections ?? []).includes(value)
}

function toggleSection(value: string): void {
  if (!settings.value) return
  const disabled = new Set(settings.value.disabled_sections)
  if (disabled.has(value)) disabled.delete(value)
  else disabled.add(value)
  settings.value = { ...settings.value, disabled_sections: [...disabled] }
}

async function save(): Promise<void> {
  if (!settings.value) return
  error.value = ''
  saved.value = ''
  try {
    settings.value = await api.saveSettings({
      registrations_enabled: settings.value.registrations_enabled,
      maintenance_mode: settings.value.maintenance_mode,
      disabled_sections: settings.value.disabled_sections,
    })
    saved.value = t('adminSaved')
  } catch (err) {
    error.value = adminMessage(err)
  }
}
</script>

<template>
  <AdminLayout>
    <h2 class="text-base font-semibold">{{ t('adminFeatureToggles') }}</h2>
    <p class="mt-2 text-sm text-muted-foreground">{{ t('adminFeatureTogglesIntro') }}</p>
    <Notice v-if="error" class="mt-4" kind="error" :message="error" />
    <Notice v-if="saved" class="mt-4" kind="status" :message="saved" />
    <p v-if="loading" class="mt-4 text-sm text-muted-foreground" role="status">{{ t('loading') }}</p>

    <form v-if="settings" class="mt-6 max-w-2xl space-y-6" @submit.prevent="save">
      <section class="space-y-3">
        <h2 class="text-lg font-semibold">{{ t('adminAccess') }}</h2>
        <label class="flex items-start justify-between gap-4 rounded-lg border border-border p-4">
          <span>
            <span class="font-medium">{{ t('adminRegistrations') }}</span>
            <span class="mt-1 block text-sm text-muted-foreground">{{ t('adminRegistrationsIntro') }}</span>
          </span>
          <input v-model="settings.registrations_enabled" type="checkbox" data-testid="toggle-registrations" class="mt-1 size-5" />
        </label>
        <label class="flex items-start justify-between gap-4 rounded-lg border border-border p-4">
          <span>
            <span class="font-medium">{{ t('adminMaintenance') }}</span>
            <span class="mt-1 block text-sm text-muted-foreground">{{ t('adminMaintenanceIntro') }}</span>
          </span>
          <input v-model="settings.maintenance_mode" type="checkbox" data-testid="toggle-maintenance" class="mt-1 size-5" />
        </label>
      </section>

      <section class="space-y-3">
        <h2 class="text-lg font-semibold">{{ t('adminMainSections') }}</h2>
        <p class="text-sm text-muted-foreground">{{ t('adminMainSectionsIntro') }}</p>
        <label v-for="section in sections" :key="section.value" class="flex items-center justify-between gap-4 rounded-lg border border-border p-4">
          <span class="font-medium">{{ section.label }}</span>
          <input :checked="sectionEnabled(section.value)" type="checkbox" :data-testid="`toggle-section-${section.value}`"
            class="size-5" @change="toggleSection(section.value)" />
        </label>
      </section>

      <button type="submit" class="ui-button ui-button-primary" data-testid="settings-save">{{ t('save') }}</button>
    </form>
  </AdminLayout>
</template>
