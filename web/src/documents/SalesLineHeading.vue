<script setup lang="ts">
const dimensions = {
  item: ['w-44', 120],
  'service-date': ['w-36', 128],
  account: ['w-64', 120],
  qty: ['w-20', 56],
  'unit-price': ['w-28', 88],
  discount: ['w-20', 56],
  markup: ['w-20', 56],
  tax: ['w-32', 128],
  class: ['w-32', 80],
  location: ['w-32', 80],
  amount: ['w-28', 88],
} as const

defineProps<{ column: keyof typeof dimensions; numeric?: boolean }>()
</script>

<template>
  <th scope="col" role="columnheader" class="relative" :class="[dimensions[column][0], numeric ? 'text-right' : 'text-left']"
    :data-col="column" :data-col-min="dimensions[column][1]">
    <span
      :data-col-resize-handle="column === 'item' ? 'end' : 'start'"
      class="group absolute inset-y-0 z-10 hidden w-3 cursor-col-resize touch-none select-none lg:block"
      :class="column === 'item' ? '-right-1.5' : '-left-1.5'"
      aria-hidden="true" title="Drag to resize. Double-click to reset."
    >
      <span class="pointer-events-none absolute inset-y-2 left-1/2 w-px rounded bg-border group-hover:bg-primary group-data-[resizing]:bg-primary"></span>
    </span>
    <slot />
  </th>
</template>
