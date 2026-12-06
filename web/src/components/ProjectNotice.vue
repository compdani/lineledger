<script setup lang="ts">
import { useI18n } from 'vue-i18n'

const { t } = useI18n()

const defaultSource = 'https://github.com/compdani/lineledger'

function sourceURL(): string {
  const configured = import.meta.env.VITE_JUNIPER_TALLY_SOURCE_URL
  if (typeof configured === 'string' && configured.length > 0) {
    try {
      const url = new URL(configured)
      if (url.protocol === 'https:' && !url.username && !url.password) {
        return url.href
      }
    } catch {
      // Development builds link to the fork repository.
    }
  }
  return defaultSource
}
</script>

<template>
  <footer class="border-t border-border bg-background px-4 py-4 text-center text-xs text-muted-foreground">
    <p>{{ t('projectNotice') }}</p>
    <p class="mt-1">{{ t('projectCopyright') }}</p>
    <p class="mt-1 flex flex-wrap justify-center gap-x-4 gap-y-1">
      <a :href="sourceURL()" class="underline underline-offset-2">{{ t('projectSource') }}</a>
      <a href="/LICENSE.txt" class="underline underline-offset-2">{{ t('projectLicense') }}</a>
      <a href="https://github.com/lineledger/lineledger" class="underline underline-offset-2">{{ t('projectUpstream') }}</a>
    </p>
  </footer>
</template>
