<script setup lang="ts">
import { navigationUpdatedEvent } from '@/workspace/api'
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import SettingsLayout from '@/components/SettingsLayout.vue'
import {
  settingsApi,
  SettingsApiError,
  type NavigationSettings,
  type SettingsApi,
} from '@/settings/api'

const props = defineProps<{ api?: SettingsApi }>()
const api = props.api ?? settingsApi
const { t } = useI18n()

const settings = ref<NavigationSettings | null>(null)
const loading = ref(true)
const saving = ref(false)
const error = ref('')
const saved = ref('')
const visible = reactive<Record<string, boolean>>({})

const hasGroups = computed(() => (settings.value?.groups.length ?? 0) > 0)

onMounted(load)

async function load(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    apply(await api.getNavigation())
  } catch {
    error.value = t('settingsLoadFailed')
  } finally {
    loading.value = false
  }
}

function apply(next: NavigationSettings): void {
  settings.value = next
  const hidden = new Set(next.hidden)
  for (const key of Object.keys(visible)) delete visible[key]
  for (const group of next.groups) {
    visible[group.key] = !hidden.has(group.key)
    for (const item of group.items) visible[item.key] = !hidden.has(item.key)
  }
}

function toggleGroup(key: string, on: boolean): void {
  visible[key] = on
}

function hiddenKeys(): string[] {
  return Object.entries(visible)
    .filter(([, shown]) => !shown)
    .map(([key]) => key)
}

async function save(): Promise<void> {
  saving.value = true
  error.value = ''
  saved.value = ''
  try {
    apply(await api.saveNavigation(hiddenKeys(), false, settings.value?.company?.id))
    window.dispatchEvent(new Event(navigationUpdatedEvent))
    saved.value = t('settingsSidebarSaved')
  } catch (err) {
    error.value = err instanceof SettingsApiError && Object.keys(err.fields).length
      ? Object.values(err.fields)[0]?.[0] ?? t('settingsSaveFailed')
      : t('settingsSaveFailed')
  } finally {
    saving.value = false
  }
}

async function reset(): Promise<void> {
  saving.value = true
  error.value = ''
  saved.value = ''
  try {
    apply(await api.saveNavigation([], true, settings.value?.company?.id))
    window.dispatchEvent(new Event(navigationUpdatedEvent))
    saved.value = t('settingsSidebarReset')
  } catch {
    error.value = t('settingsSaveFailed')
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <AppShell>
    <SettingsLayout>

    <h2 class="text-base font-semibold">{{ t('settingsNavigation') }}</h2>
    <p class="mt-2 max-w-2xl text-sm text-muted-foreground">{{ t('settingsNavigationIntro') }}</p>

    <Notice v-if="error" class="mt-4" kind="error" :message="error" />
    <Notice v-if="saved" class="mt-4" kind="status" :message="saved" />
    <p v-if="loading" class="mt-4 text-sm text-muted-foreground" role="status">{{ t('loading') }}</p>
    <p v-else-if="settings && !settings.company" class="mt-4 text-sm text-muted-foreground" data-testid="navigation-no-company">
      {{ t('settingsNavigationNoCompany') }}
    </p>

    <form v-else-if="hasGroups" class="mt-6 max-w-2xl space-y-8" data-testid="navigation-form" @submit.prevent="save">
      <div v-for="group in settings?.groups ?? []" :key="group.key" class="space-y-3">
        <label class="flex items-center gap-2 text-sm font-medium">
          <input
            :checked="visible[group.key] ?? true"
            type="checkbox"
            :data-testid="'navigation-group-' + group.key.replaceAll('.', '-')"
            @change="toggleGroup(group.key, ($event.target as HTMLInputElement).checked)"
          />
          {{ group.label }}
        </label>
        <div class="ms-6 space-y-2 border-s border-border ps-4">
          <label v-for="item in group.items" :key="item.key" class="flex items-center gap-2 text-sm">
            <input
              :checked="visible[item.key] ?? true"
              type="checkbox"
              :data-testid="'navigation-item-' + item.key.replaceAll('.', '-')"
              @change="visible[item.key] = ($event.target as HTMLInputElement).checked"
            />
            {{ item.label }}
          </label>
        </div>
      </div>
      <p class="text-sm text-muted-foreground">{{ t('settingsNavigationGroupHint') }}</p>
      <div class="flex flex-wrap gap-3">
        <button
          type="submit"
          class="ui-button ui-button-primary"
          data-testid="navigation-save"
          :disabled="saving"
        >
          {{ saving ? t('working') : t('save') }}
        </button>
        <button
          type="button"
          class="ui-button ui-button-outline"
          data-testid="navigation-reset"
          :disabled="saving"
          @click="reset"
        >
          {{ t('settingsNavigationReset') }}
        </button>
      </div>
    </form>
    </SettingsLayout>
  </AppShell>
</template>
