<script setup lang="ts">
import { companyBySlug } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { computed } from 'vue'

const { t } = useI18n()
const route = useRoute()

const personal = [
  { path: '/settings/profile', label: 'profileTitle' },
  { path: '/settings/security', label: 'settingsSecurity' },
  { path: '/settings/companies', label: 'companies' },
  { path: '/settings/report-groups', label: 'reportGroupsTitle' },
  { path: '/settings/appearance', label: 'settingsAppearance' },
  { path: '/settings/navigation', label: 'settingsNavigation' },
  { path: '/settings/legal', label: 'settingsLegal' },
  { path: '/settings/inbox-email', label: 'inboxEmailHeading' },
] as const

const companyLinks = [
  { path: 'company', label: 'companySettingsTitle' },
  { path: 'invoices', label: 'invoiceSettingsTitle' },
  { path: 'currencies', label: 'currenciesTitle' },
  { path: 'inventory', label: 'inventorySettingsTitle' },
  { path: 'payroll', label: 'payrollSettingsTitle' },
] as const

const slug = computed(() => typeof route.params.company === 'string' ? route.params.company : '')
const canBackUp = computed(() => {
  const me = cachedMe('staff')
  return !!me && companyBySlug(me, slug.value)?.role === 'owner'
})
</script>

<template>
  <nav class="flex flex-col gap-0.5 border-b border-border pb-4 md:self-start md:border-b-0" aria-label="Settings" data-testid="settings-nav">
    <RouterLink v-for="item in personal" :key="item.path" :to="item.path" class="ui-sidebar-item">
      {{ t(item.label) }}
    </RouterLink>
    <template v-if="slug">
      <p class="mb-1 mt-4 px-3 text-xs font-medium text-muted-foreground">Company</p>
      <RouterLink v-for="item in companyLinks" :key="item.path" :to="`/${slug}/settings/${item.path}`" class="ui-sidebar-item">
        {{ t(item.label) }}
      </RouterLink>
      <RouterLink v-if="canBackUp" :to="`/${slug}/settings/backup-and-export`" class="ui-sidebar-item">
        {{ t('settingsBackupTitle') }}
      </RouterLink>
      <p class="mb-1 mt-4 px-3 text-xs font-medium text-muted-foreground">Lists</p>
      <RouterLink :to="`/${slug}/settings/lists`" class="ui-sidebar-item">{{ t('listsTitle') }}</RouterLink>
      <RouterLink :to="`/${slug}/settings/lists/other-names`" class="ui-sidebar-item">{{ t('otherNamesTitle') }}</RouterLink>
    </template>
  </nav>
</template>
