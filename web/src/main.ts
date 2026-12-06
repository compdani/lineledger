import '@/periodLockInstall'
import { createApp } from 'vue'
import { createWebHistory } from 'vue-router'
import App from '@/App.vue'
import { ensureFragmentCaptured } from '@/auth/fragment'
import { i18n } from '@/i18n'
import { createAppRouter } from '@/router'
import { applyStoredTheme, storedTheme, watchSystemTheme } from '@/settings/theme'
import '@/styles/app.css'

ensureFragmentCaptured(window.location, window.history)
applyStoredTheme()
watchSystemTheme(storedTheme, (theme) => { document.documentElement.dataset.theme = theme })


const router = createAppRouter(createWebHistory())

createApp(App).use(router).use(i18n).mount('#app')
