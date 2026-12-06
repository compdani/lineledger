<script setup lang="ts">
import { useI18n } from 'vue-i18n'

const { t } = useI18n()
</script>

<template>
  <div class="auth-brand flex min-h-svh flex-col items-center justify-center gap-6 bg-background p-6 text-foreground md:p-10">
    <a class="skip-link" href="#main">{{ t('skip') }}</a>
    <div class="flex w-full max-w-sm flex-col gap-6">
      <RouterLink to="/" class="mx-auto" :aria-label="t('appName')">
        <img src="/juniper-tally.svg" width="48" height="48" alt="" />
      </RouterLink>
      <main id="main" tabindex="-1">
        <slot />
      </main>
    </div>
  </div>
</template>
