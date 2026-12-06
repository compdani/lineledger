<script setup lang="ts">
import { computed, ref } from 'vue'
import { type DashboardOnboarding, type OnboardingAction } from '@/workspace/api'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiNotice from '@/components/ui/UiNotice.vue'
import UiPagination from '@/components/ui/UiPagination.vue'

const props = defineProps<{
  onboarding: DashboardOnboarding
  update: (action: OnboardingAction) => Promise<void>
}>()

const index = ref(0)
const busy = ref(false)
const error = ref('')
const tip = computed(() => props.onboarding.tips[index.value])
const visible = computed(() => props.onboarding.enabled && !props.onboarding.dismissed &&
  props.onboarding.tips.some((entry) => !props.onboarding.completed.includes(entry.key)))

const icons: Record<string, string> = {
  'customize-sidebar': 'bars-3', 'bank-register': 'building-library', members: 'users', 'membership-levels': 'identification',
}

async function update(action: OnboardingAction): Promise<void> {
  busy.value = true
  error.value = ''
  try {
    await props.update(action)
  } catch {
    error.value = 'Could not save getting-started tips.'
  } finally {
    busy.value = false
  }
}

function dismiss(): void {
  if (window.confirm('Close getting-started tips? You can bring them back from company settings.')) {
    void update({ dismiss: true })
  }
}

function mark(event: Event): void {
  const field = event.target as HTMLInputElement
  const current = tip.value
  if (!current) return
  const completed = field.checked
  field.checked = props.onboarding.completed.includes(current.key)
  void update({ tip: current.key, completed })
}
</script>

<template>
  <section v-if="visible && tip" class="mb-5 flex items-start gap-3 rounded-lg border border-sky-300 bg-sky-50 p-4 dark:border-sky-500/40 dark:bg-sky-500/10" data-testid="onboarding-tips">
    <UiIcon name="light-bulb" class="mt-0.5 size-5 text-sky-600 dark:text-sky-400" />
    <div class="min-w-0 flex-1">
      <div class="flex items-center gap-2">
        <UiIcon :name="icons[tip.key] ?? 'light-bulb'" class="text-sky-700 dark:text-sky-300" />
        <h2 class="font-medium text-sky-900 dark:text-sky-100">{{ tip.title }}</h2>
      </div>
      <p class="mt-1 text-sm text-sky-800/80 dark:text-sky-200/80">{{ tip.body }}</p>
      <RouterLink v-if="tip.link" :to="tip.link" class="ui-button ui-button-sm ui-button-primary mt-3" data-testid="onboarding-cta">
        {{ tip.link_label }}
      </RouterLink>
      <UiNotice v-if="error" class="mt-3" kind="error" :message="error" />
      <div class="mt-4 flex flex-wrap items-center gap-x-4 gap-y-2">
        <label class="flex items-center gap-2 text-sm font-medium">
          <input type="checkbox" :checked="onboarding.completed.includes(tip.key)" :disabled="busy" data-testid="onboarding-check" @change="mark" />
          Mark as done
        </label>
        <UiPagination v-if="onboarding.tips.length > 1" :page="index + 1" :pages="onboarding.tips.length" :disabled="busy" label="Getting-started tips" class="ms-auto text-sky-800/80 dark:text-sky-200/80" @change="index = $event - 1" />
      </div>
    </div>
    <button type="button" aria-label="Close getting-started tips" :disabled="busy" class="ui-button ui-button-icon ui-button-ghost size-8 min-h-0" data-testid="onboarding-dismiss" @click="dismiss">
      <UiIcon name="x-mark" />
    </button>
  </section>
</template>
