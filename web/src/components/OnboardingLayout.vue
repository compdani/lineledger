<script setup lang="ts">
import { useI18n } from 'vue-i18n'

const { t } = useI18n()
</script>
<template>
  <div class="flex min-h-svh flex-col items-center gap-6 bg-background p-4 text-foreground md:p-8">
    <a class="skip-link" href="#main">{{ t('skip') }}</a>
    <RouterLink to="/" :aria-label="t('appName')"><img src="/juniper-tally.svg" width="40" height="40" alt="" /></RouterLink>
    <main id="main" tabindex="-1" class="w-full max-w-5xl"><slot /></main>
    <footer class="mt-auto pt-4 text-xs text-muted-foreground">{{ t('appName') }}</footer>
  </div>
</template>
