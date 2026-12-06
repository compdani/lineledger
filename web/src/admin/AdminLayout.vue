<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import AppShell from '@/components/AppShell.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiPageHeader from '@/components/ui/UiPageHeader.vue'

const { t } = useI18n()
const route = useRoute()

const items = [
  { name: 'admin-dashboard', label: 'adminOverview', icon: 'home' },
  { name: 'admin-security', label: 'adminSecurity', icon: 'shield-check' },
  { name: 'admin-settings', label: 'adminFeatureToggles', icon: 'adjustments-horizontal' },
  { name: 'admin-mail', label: 'adminMail', icon: 'envelope' },
  { name: 'admin-users', label: 'adminUsers', icon: 'users' },
  { name: 'admin-support', label: 'adminSupport', icon: 'lifebuoy' },
  { name: 'admin-companies', label: 'adminCompanies', icon: 'building-office-2' },
] as const
</script>

<template>
  <AppShell>
    <div class="mb-6 border-b border-border">
      <UiPageHeader :title="t('adminPortal')" />
      <p class="mb-6 text-sm text-muted-foreground">Platform-wide controls and directory. Visible only to site admins.</p>
    </div>
    <div class="ui-layout-grid">
      <nav class="grid gap-0.5 self-start border-b border-border pb-4 md:border-b-0" :aria-label="t('adminPortal')" data-testid="admin-nav">
        <RouterLink v-for="item in items" :key="item.name" :to="{ name: item.name }" custom v-slot="{ href, navigate, isExactActive }">
          <a :href="href" :aria-current="isExactActive || (item.name === 'admin-support' && route.name === 'admin-support-ticket') ? 'page' : undefined" class="ui-sidebar-item" @click="navigate">
            <UiIcon :name="item.icon" />{{ t(item.label) }}
          </a>
        </RouterLink>
      </nav>
      <div class="min-w-0 max-w-4xl"><slot /></div>
    </div>
  </AppShell>
</template>
