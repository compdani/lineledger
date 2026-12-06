<script setup lang="ts">
import { nextTick, ref } from 'vue'

const props = defineProps<{ open: boolean; above?: boolean; end?: boolean }>()
const emit = defineEmits<{ toggle: []; close: [] }>()
const root = ref<HTMLElement | null>(null)
const panel = ref<HTMLElement | null>(null)

async function move(event: KeyboardEvent): Promise<void> {
  const direction = event.key === 'ArrowUp' ? -1 : 1
  if (!props.open) {
    emit('toggle')
    await nextTick()
  }
  const items = [...panel.value?.querySelectorAll<HTMLElement>('a[href], button:not(:disabled), input[type=checkbox]:not(:disabled)') ?? []]
  if (!items.length) return
  const index = items.findIndex((item) => item === document.activeElement)
  items[index < 0 ? (direction > 0 ? 0 : items.length - 1) : (index + direction + items.length) % items.length]?.focus()
}

function onFocusOut(event: FocusEvent): void {
  if (event.relatedTarget && !root.value?.contains(event.relatedTarget as Node)) emit('close')
}
</script>

<template>
  <div ref="root" class="relative min-w-0" @keydown.up.prevent="move" @keydown.down.prevent="move" @focusout="onFocusOut">
    <slot name="trigger" :expanded="open" />
    <div
      v-if="open"
      ref="panel"
      class="absolute z-40 w-full min-w-52 rounded-lg border border-border bg-card p-1.5 text-foreground shadow-lg"
      :class="[above ? 'bottom-full mb-2' : 'top-full mt-2', end ? 'right-0' : 'left-0']"
    >
      <slot />
    </div>
  </div>
</template>
