<script setup lang="ts" generic="Key extends string">
import { computed, ref } from 'vue'
import UiDropdown from '@/components/ui/UiDropdown.vue'
import UiIcon from '@/components/ui/UiIcon.vue'

const props = defineProps<{
  options: readonly (readonly [Key, string])[]
  visible: (key: Key) => boolean
  prefix: string
  disabled?: boolean
  readOnly?: boolean
}>()
const emit = defineEmits<{ change: [key: Key, event: Event] }>()
const open = ref(false)
const trigger = ref<HTMLButtonElement | null>(null)
const groups = computed(() => [
  { title: 'Header fields', options: props.options.filter(([key]) => !key.endsWith('_column')) },
  { title: 'Line columns', options: props.options.filter(([key]) => key.endsWith('_column')) },
])

function dismiss(): void {
  if (!open.value) return
  open.value = false
  trigger.value?.focus()
}
</script>

<template>
  <div :data-testid="`${prefix}-field-visibility`" @keydown.esc.stop="dismiss">
    <UiDropdown :open="open" end @toggle="open = !open" @close="open = false">
      <template #trigger="{ expanded }">
        <button ref="trigger" type="button" class="ui-button ui-button-ghost" :aria-expanded="expanded"
          :disabled="disabled" @click="open = !open">
          <UiIcon name="adjustments-horizontal" /> Fields <UiIcon name="chevron-down" />
        </button>
      </template>
      <div role="dialog" aria-label="Fields" class="max-h-[60dvh] overflow-auto">
        <fieldset v-for="group in groups" :key="group.title" class="mb-1 space-y-1 p-2">
          <legend class="text-xs font-semibold text-muted-foreground">{{ group.title }}</legend>
          <label v-for="option in group.options" :key="option[0]" class="flex items-center gap-2 text-sm">
            <input type="checkbox" :checked="visible(option[0])" :disabled="disabled || readOnly"
              :data-testid="`${prefix}-field-${option[0]}`" @change="emit('change', option[0], $event)">
            <span>{{ option[1] }}</span>
          </label>
        </fieldset>
      </div>
    </UiDropdown>
  </div>
</template>
