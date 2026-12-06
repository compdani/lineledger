<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { staffHomePath } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import UiIcon from '@/components/ui/UiIcon.vue'

const { t } = useI18n()
const route = useRoute()
const me = computed(() => cachedMe('staff'))
const unavailable = computed(() => route.query.unavailable === '1')

function href(slug: string): string {
  return staffHomePath(slug) ?? '/companies'
}

function roleLabel(role: string): string {
  switch (role) {
    case 'owner':
      return t('roleOwner')
    case 'admin':
      return t('roleAdmin')
    case 'accountant':
      return t('roleAccountant')
    case 'custom':
      return t('roleCustom')
    default:
      return role
  }
}
</script>

<template>
  <AppShell>
    <section class="mx-auto max-w-2xl sm:p-8">
    <h1 class="text-2xl font-semibold">Select an organization</h1>
    <p class="mt-2 text-sm text-muted-foreground">Choose which organization you want to work in. You can open different organizations in separate tabs.</p>
    <div v-if="unavailable" class="mt-4">
      <Notice kind="error" :message="t('companyUnavailable')" />
    </div>
    <p v-if="me && me.companies.length === 0" class="mt-6 text-sm">{{ t('companiesEmpty') }}</p>
    <ul v-if="me && me.companies.length > 0" class="mt-6 space-y-2">
      <li v-for="company in me.companies" :key="company.id">
        <RouterLink class="flex items-center justify-between gap-4 rounded-lg border border-border bg-card p-4 hover:bg-muted"
          :to="href(company.slug)" data-testid="picker-company">
          <span class="min-w-0">
            <span class="block truncate font-medium">{{ company.name }}</span>
            <span class="block text-sm text-muted-foreground">{{ roleLabel(company.role) }}</span>
          </span>
          <UiIcon name="chevron-right" class="size-5 text-muted-foreground" />
        </RouterLink>
      </li>
    </ul>
    <div class="mt-6 flex flex-wrap gap-2">
      <RouterLink
        class="ui-button ui-button-primary"
        to="/companies/new"
        data-testid="picker-new-company"
      >
        <UiIcon name="plus" class="size-4" /> {{ t('companiesNew') }}
      </RouterLink>
      <RouterLink class="ui-button ui-button-ghost" to="/companies/restore" data-testid="picker-restore-backup">
        <UiIcon name="arrow-up-tray" class="size-4" /> {{ t('companiesRestoreTitle') }}
      </RouterLink>
      <RouterLink class="ui-button ui-button-ghost" to="/settings/profile" data-testid="picker-account-settings">
        {{ t('companiesAccountSettings') }}
      </RouterLink>
    </div>
    </section>
  </AppShell>
</template>
