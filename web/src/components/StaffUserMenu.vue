<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiDropdown from '@/components/ui/UiDropdown.vue'
import UiIcon from '@/components/ui/UiIcon.vue'

defineProps<{
  open: boolean
  mobile?: boolean
  name: string
  email: string
  initials: string
  support: boolean
  unread: number
  siteAdmin?: boolean
}>()
const emit = defineEmits<{ toggle: []; close: []; signOut: [] }>()
const { t } = useI18n()
</script>

<template>
  <UiDropdown :open="open" :above="!mobile" :end="mobile" data-shell-menu @toggle="emit('toggle')" @close="emit('close')">
    <template #trigger="{ expanded }">
      <button :id="mobile ? 'shell-menu-mobile-user' : 'shell-menu-user'" type="button" class="ui-button ui-button-ghost w-full justify-start px-0.5 py-1 text-muted-foreground" :aria-label="mobile ? 'Account menu' : undefined" :aria-expanded="expanded" :data-testid="mobile ? 'mobile-user-menu-button' : 'sidebar-menu-button'" @click="emit('toggle')">
        <span class="relative"><span class="ui-avatar">{{ initials }}</span>
          <span v-if="unread" class="absolute -end-0.5 -top-0.5 size-2.5 rounded-full bg-sky-500 ring-2 ring-sidebar" :data-testid="mobile ? 'support-unread-indicator-mobile' : 'support-unread-indicator'" />
        </span>
        <span v-if="!mobile" class="flex-1 truncate text-left">{{ name || 'Account' }}</span>
        <UiIcon :name="mobile ? 'chevron-down' : 'chevrons-up-down'" />
      </button>
    </template>
    <div class="flex items-center gap-2 border-b border-border px-2 py-2 text-sm">
      <span class="ui-avatar">{{ initials }}</span>
      <div class="min-w-0"><p class="truncate font-medium">{{ name }}</p><p class="truncate text-xs text-muted-foreground">{{ email }}</p></div>
    </div>
    <div class="grid gap-0.5 pt-1">
      <RouterLink to="/docs/getting-started" class="ui-menu-item" @click="emit('close')"><UiIcon name="book-open" />{{ t('docsTitle') }}</RouterLink>
      <RouterLink v-if="support" to="/support" class="ui-menu-item" :data-testid="mobile ? 'support-link-mobile' : 'support-link'" @click="emit('close')">
        <UiIcon name="lifebuoy" />{{ t('supportTitle') }}<UiBadge v-if="unread" class="ms-auto">{{ unread }}</UiBadge>
      </RouterLink>
      <RouterLink to="/settings/profile" class="ui-menu-item" @click="emit('close')"><UiIcon name="cog" />Settings</RouterLink>
      <RouterLink v-if="siteAdmin" to="/admin" class="ui-menu-item" :data-testid="mobile ? 'site-admin-link' : 'admin-link'" @click="emit('close')"><UiIcon name="shield-check" />{{ t('adminPortal') }}</RouterLink>
      <button type="button" class="ui-menu-item" data-testid="logout-button" @click="emit('signOut')"><UiIcon name="arrow-right-start-on-rectangle" />Log out</button>
    </div>
  </UiDropdown>
</template>
