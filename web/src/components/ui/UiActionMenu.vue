<script setup lang="ts">
import { ref, watch } from 'vue'
import UiDropdown from './UiDropdown.vue'
import UiIcon from './UiIcon.vue'

defineProps<{ label: string; caption?: string }>()
const trigger = ref<HTMLButtonElement>()
const open = ref(false)

function close(restoreFocus = false): void {
  if (!open.value) return
  open.value = false
  if (restoreFocus) trigger.value?.focus()
}

watch(open, (visible, _previous, onCleanup) => {
  if (!visible) return
  const closeOutside = (event: PointerEvent) => {
    if (!trigger.value?.parentElement?.contains(event.target as Node)) close()
  }
  document.addEventListener('pointerdown', closeOutside)
  onCleanup(() => document.removeEventListener('pointerdown', closeOutside))
})
</script>

<template>
  <UiDropdown :open="open" end @toggle="open = !open" @close="close()" @keydown.esc.stop.prevent="close(true)">
    <template #trigger>
      <button
        ref="trigger"
        type="button"
        class="ui-button"
        :class="caption ? 'ui-button-outline' : 'ui-button-ghost ui-button-icon'"
        :aria-label="label"
        :aria-expanded="open"
        @click="open = !open"
      >
        {{ caption }}
        <UiIcon :name="caption ? 'chevron-down' : 'ellipsis-horizontal'" />
      </button>
    </template>
    <slot :close="() => close(true)" />
  </UiDropdown>
</template>
