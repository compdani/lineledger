<script setup lang="ts">
withDefaults(defineProps<{ tone?: 'neutral' | 'positive' | 'warning' | 'danger' | 'info' | 'indigo' | 'purple' }>(), { tone: 'neutral' })
const colors = {
  neutral: 'bg-secondary text-secondary-foreground',
  positive: 'bg-positive-bg text-positive',
  warning: 'bg-warning-bg text-warning-foreground',
  info: 'bg-sky-100 text-sky-800 dark:bg-sky-950 dark:text-sky-200',
  indigo: 'bg-indigo-100 text-indigo-800 dark:bg-indigo-950 dark:text-indigo-200',
  purple: 'bg-purple-100 text-purple-800 dark:bg-purple-950 dark:text-purple-200',
  danger: 'bg-danger-bg text-destructive',
}
</script>

<template>
  <span class="inline-flex items-center rounded-md px-1.5 py-0.5 text-xs font-medium" :class="colors[tone]"><slot /></span>
</template>
