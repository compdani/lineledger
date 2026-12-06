<script setup lang="ts">
import { ref } from 'vue'
import UiDropdown from '@/components/ui/UiDropdown.vue'
import UiIcon from '@/components/ui/UiIcon.vue'

defineProps<{ label: string; primary?: boolean; compact?: boolean }>()
const open = ref(false)
const trigger = ref<HTMLButtonElement | null>(null)

function close(returnFocus = false): void {
  if (!open.value) return
  open.value = false
  if (returnFocus) trigger.value?.focus()
}

function onEscape(event: KeyboardEvent): void {
  if (!open.value) return
  event.preventDefault()
  event.stopPropagation()
  close(true)
}
</script>

<template>
  <UiDropdown :open="open" end @toggle="open = !open" @close="close()" @keydown.esc="onEscape">
    <template #trigger>
      <button
        ref="trigger"
        type="button"
        class="ui-button"
        :class="compact ? 'ui-button-ghost ui-button-icon' : primary ? 'ui-button-primary' : 'ui-button-outline'"
        :aria-expanded="open"
        @click="open = !open"
      >
        <span :class="{ 'sr-only': compact }">{{ label }}</span>
        <UiIcon :name="compact ? 'ellipsis-horizontal' : 'chevron-down'" class="size-4" />
      </button>
    </template>
    <div @click="close(true)"><slot /></div>
  </UiDropdown>
</template>
