<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import SettingsLayout from '@/components/SettingsLayout.vue'
import {
  settingsApi,
  SettingsApiError,
  type CalculatorMode,
  type SettingsApi,
} from '@/settings/api'
import { applyTheme, saveTheme, storedTheme, type Theme } from '@/settings/theme'

const props = defineProps<{ api?: SettingsApi }>()
const api = props.api ?? settingsApi
const { t } = useI18n()

const loading = ref(true)
const saving = ref(false)
const error = ref('')
const saved = ref('')
const theme = ref<Theme>(storedTheme())
const calculatorMode = ref<CalculatorMode>('standard')
const escapeGoesBack = ref(true)

onMounted(load)

async function load(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    const appearance = await api.getAppearance()
    calculatorMode.value = appearance.calculator_mode
    escapeGoesBack.value = appearance.escape_goes_back
  } catch {
    error.value = t('settingsLoadFailed')
  } finally {
    loading.value = false
  }
}

function chooseTheme(value: Theme): void {
  theme.value = value
  saveTheme(value)
  applyTheme(value)
}

async function save(input: { calculator_mode?: CalculatorMode; escape_goes_back?: boolean }): Promise<void> {
  saving.value = true
  error.value = ''
  saved.value = ''
  try {
    const appearance = await api.saveAppearance(input)
    calculatorMode.value = appearance.calculator_mode
    escapeGoesBack.value = appearance.escape_goes_back
    saved.value = t('settingsSaved')
  } catch (err) {
    error.value = err instanceof SettingsApiError && Object.keys(err.fields).length
      ? Object.values(err.fields)[0]?.[0] ?? t('settingsSaveFailed')
      : t('settingsSaveFailed')
  } finally {
    saving.value = false
  }
}

function onCalculatorChange(value: CalculatorMode): void {
  calculatorMode.value = value
  void save({ calculator_mode: value })
}

function onEscapeChange(value: boolean): void {
  escapeGoesBack.value = value
  void save({ escape_goes_back: value })
}
</script>

<template>
  <AppShell>
    <SettingsLayout>

    <h2 class="text-base font-semibold">{{ t('settingsAppearance') }}</h2>
    <p class="mt-2 max-w-2xl text-sm text-muted-foreground">{{ t('settingsAppearanceIntro') }}</p>

    <Notice v-if="error" class="mt-4" kind="error" :message="error" />
    <Notice v-if="saved" class="mt-4" kind="status" :message="saved" />
    <p v-if="loading" class="mt-4 text-sm text-muted-foreground" role="status">{{ t('loading') }}</p>

    <div v-if="!loading" class="mt-6 max-w-2xl space-y-6">
      <fieldset data-testid="theme-group">
        <legend class="text-sm font-medium">{{ t('settingsTheme') }}</legend>
        <p class="mt-1 text-sm text-muted-foreground">{{ t('settingsThemeHint') }}</p>
        <div class="mt-3 inline-flex rounded-lg border border-border bg-muted p-1">
          <button
            v-for="option in (['light', 'dark', 'system'] as const)"
            :key="option"
            type="button"
            class="rounded-md border px-3 py-1.5 text-sm font-medium transition-colors"
            :class="theme === option ? 'border-primary bg-card text-foreground shadow-sm' : 'border-transparent text-muted-foreground hover:text-foreground'"
            :aria-pressed="theme === option"
            :data-testid="'theme-' + option"
            @click="chooseTheme(option)"
          >
            {{ t(option === 'light' ? 'settingsThemeLight' : option === 'dark' ? 'settingsThemeDark' : 'settingsThemeSystem') }}
          </button>
        </div>
      </fieldset>

      <fieldset class="border-t border-border pt-6">
        <legend class="text-sm font-medium">{{ t('settingsCalculatorMode') }}</legend>
        <p class="mt-1 text-sm text-muted-foreground">{{ t('settingsCalculatorModeHint') }}</p>
        <label class="mt-3 flex items-start gap-2 text-sm">
          <input
            :checked="calculatorMode === 'standard'"
            type="radio"
            name="calculator-mode"
            value="standard"
            data-testid="calculator-standard"
            :disabled="saving"
            @change="onCalculatorChange('standard')"
          />
          <span>
            <span class="font-medium">{{ t('settingsCalculatorStandard') }}</span>
            <span class="block text-muted-foreground">{{ t('settingsCalculatorStandardHint') }}</span>
          </span>
        </label>
        <label class="mt-3 flex items-start gap-2 text-sm">
          <input
            :checked="calculatorMode === 'adding_machine'"
            type="radio"
            name="calculator-mode"
            value="adding_machine"
            data-testid="calculator-adding"
            :disabled="saving"
            @change="onCalculatorChange('adding_machine')"
          />
          <span>
            <span class="font-medium">{{ t('settingsCalculatorAdding') }}</span>
            <span class="block text-muted-foreground">{{ t('settingsCalculatorAddingHint') }}</span>
          </span>
        </label>
      </fieldset>

      <div class="border-t border-border pt-6">
        <label class="flex items-start gap-3 text-sm">
          <input
            :checked="escapeGoesBack"
            type="checkbox"
            data-testid="escape-goes-back"
            :disabled="saving"
            @change="onEscapeChange(($event.target as HTMLInputElement).checked)"
          />
          <span>
            <span class="font-medium">{{ t('settingsEscapeGoesBack') }}</span>
            <span class="block text-muted-foreground">{{ t('settingsEscapeGoesBackHint') }}</span>
          </span>
        </label>
      </div>
    </div>
    </SettingsLayout>
  </AppShell>
</template>
