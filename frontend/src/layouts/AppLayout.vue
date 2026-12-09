<template>
  <div class="page-shell">
    <aside
      id="app-sidebar"
      ref="sidebar"
      class="sidebar"
      :class="{ 'sidebar-open': sidebarOpen, 'is-collapsed': isCollapsed }"
      :inert="isMobile && !sidebarOpen"
      :aria-hidden="isMobile && !sidebarOpen ? true : undefined"
      :role="isMobile ? 'dialog' : undefined"
      :aria-modal="isMobile && sidebarOpen ? true : undefined"
      aria-label="导航菜单"
      tabindex="-1"
    >
      <div class="brand">
        <span class="brand-badge">EM</span>
        <div class="brand-text" v-show="!isCollapsed">
          <strong>{{ configStore.config.server.web_title || 'Emos Upload' }}</strong>
          <p>资源转存管理</p>
        </div>
        <button v-if="isMobile" class="menu-toggle sidebar-close" type="button" aria-label="关闭导航菜单" @click="closeSidebar">
          <svg aria-hidden="true" width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="m6 6 12 12M6 18 18 6" /></svg>
        </button>
      </div>

      <nav class="nav-list" aria-label="主导航">
        <div v-for="group in navGroups" :key="group.label" class="nav-group" role="group" :aria-label="group.label">
          <h2 v-show="!isCollapsed" class="nav-group-title">{{ group.label }}</h2>
          <RouterLink v-for="item in group.items" :key="item.to" :to="item.to" class="nav-link" @click="closeSidebar" :aria-label="item.label" :title="isCollapsed ? item.label : ''">
            <span class="nav-icon" aria-hidden="true" v-html="item.icon"></span>
            <span class="nav-label" v-show="!isCollapsed">{{ item.label }}</span>
          </RouterLink>
        </div>
      </nav>
      
      <div class="sidebar-footer">
        <div class="user-row" v-if="authStore.username" :title="authStore.username">
          <span class="nav-icon">
            <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M20 21v-2a4 4 0 0 0-4-4H8a4 4 0 0 0-4 4v2"></path><circle cx="12" cy="7" r="4"></circle></svg>
          </span>
          <span class="nav-label" v-show="!isCollapsed">{{ authStore.username }}</span>
        </div>

        <div v-if="appVersion" class="version-row" :title="'Emos Upload ' + appVersion">
          <span class="nav-icon">
            <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><polygon points="12 2 15.09 8.26 22 9.27 17 14.14 18.18 21.02 12 17.77 5.82 21.02 7 14.14 2 9.27 8.91 8.26 12 2"></polygon></svg>
          </span>
          <span class="nav-label" v-show="!isCollapsed">{{ appVersion }}</span>
        </div>

        <button class="action-btn" @click="toggleTheme" :aria-label="isDark ? '切换浅色模式' : '切换深色模式'" :title="isDark ? '切换浅色模式' : '切换深色模式'">
          <span class="nav-icon">
            <svg v-if="isDark" width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><circle cx="12" cy="12" r="5"></circle><line x1="12" y1="1" x2="12" y2="3"></line><line x1="12" y1="21" x2="12" y2="23"></line><line x1="4.22" y1="4.22" x2="5.64" y2="5.64"></line><line x1="18.36" y1="18.36" x2="19.78" y2="19.78"></line><line x1="1" y1="12" x2="3" y2="12"></line><line x1="21" y1="12" x2="23" y2="12"></line><line x1="4.22" y1="19.78" x2="5.64" y2="18.36"></line><line x1="18.36" y1="5.64" x2="19.78" y2="4.22"></line></svg>
            <svg v-else width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z"></path></svg>
          </span>
          <span class="nav-label" v-show="!isCollapsed">{{ isDark ? '浅色模式' : '深色模式' }}</span>
        </button>

        <button class="action-btn" @click="handleLogout" aria-label="退出登录" title="退出登录">
          <span class="nav-icon">
            <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4"></path><polyline points="16 17 21 12 16 7"></polyline><line x1="21" y1="12" x2="9" y2="12"></line></svg>
          </span>
          <span class="nav-label" v-show="!isCollapsed">退出登录</span>
        </button>

        <button class="action-btn collapse-btn" @click="toggleCollapse" v-if="!isMobile" :aria-label="isCollapsed ? '展开侧边栏' : '收起侧边栏'" :aria-expanded="!isCollapsed" :title="isCollapsed ? '展开' : '收起'">
          <span class="nav-icon">
            <svg v-if="isCollapsed" width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><polyline points="13 17 18 12 13 7"></polyline><polyline points="6 17 11 12 6 7"></polyline></svg>
            <svg v-else width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><polyline points="11 17 6 12 11 7"></polyline><polyline points="18 17 13 12 18 7"></polyline></svg>
          </span>
          <span class="nav-label" v-show="!isCollapsed">收起侧边栏</span>
        </button>
      </div>
    </aside>

    <div v-if="isMobile && sidebarOpen" class="sidebar-overlay" aria-hidden="true" @click="closeSidebar" @touchmove.prevent></div>

    <main class="page-main" :inert="isMobile && sidebarOpen">
      <div class="mobile-bar" v-if="isMobile">
        <button ref="menuToggle" class="menu-toggle" type="button" aria-label="打开导航菜单" aria-controls="app-sidebar" :aria-expanded="sidebarOpen" @click="openSidebar">
          <svg aria-hidden="true" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><line x1="3" y1="12" x2="21" y2="12"></line><line x1="3" y1="6" x2="21" y2="6"></line><line x1="3" y1="18" x2="21" y2="18"></line></svg>
        </button>
        <span class="mobile-title">{{ configStore.config.server.web_title || 'Emos Upload' }}</span>
        <span v-if="appVersion" class="mobile-version">{{ appVersion }}</span>
      </div>
      
      <div class="content-wrapper">
        <RouterView v-slot="{ Component }">
          <transition name="fade" mode="out-in">
            <component :is="Component" />
          </transition>
        </RouterView>
      </div>
    </main>
  </div>
</template>

<script setup lang="ts">
import { ref, watch, nextTick, onMounted, onUnmounted } from 'vue'
import { useAuthStore } from '@/stores/auth'
import { useConfigStore } from '@/stores/config'
import { apiFetch } from '@/utils/api'

const authStore = useAuthStore()
const configStore = useConfigStore()

const appVersion = ref('')

const navItems = [
  { group: '资源来源', label: '影片扫描', to: '/browse', icon: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z"></path></svg>' },
  { group: '资源来源', label: 'BT 下载', to: '/bt', icon: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"></path><polyline points="7 10 12 15 17 10"></polyline><line x1="12" y1="15" x2="12" y2="3"></line></svg>' },
  { group: '管理', label: '缓存管理', to: '/cache', icon: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><polyline points="3 6 5 6 21 6"/><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6m3 0V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"/></svg>' },
  { group: '转存处理', label: '匹配确认', to: '/scans', icon: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><polyline points="22 12 18 12 15 21 9 3 6 12 2 12"></polyline></svg>' },
  { group: '转存处理', label: '传输任务', to: '/tasks', icon: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><line x1="8" y1="6" x2="21" y2="6"></line><line x1="8" y1="12" x2="21" y2="12"></line><line x1="8" y1="18" x2="21" y2="18"></line><line x1="3" y1="6" x2="3.01" y2="6"></line><line x1="3" y1="12" x2="3.01" y2="12"></line><line x1="3" y1="18" x2="3.01" y2="18"></line></svg>' },
  { group: '管理', label: '系统设置', to: '/config', icon: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><circle cx="12" cy="12" r="3"></circle><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 0 1 0 2.83 2 2 0 0 1-2.83 0l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-2 2 2 2 0 0 1-2-2v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 0 1-2.83 0 2 2 0 0 1 0-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1-2-2 2 2 0 0 1 2-2h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 0 1 0-2.83 2 2 0 0 1 2.83 0l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 2-2 2 2 0 0 1 2 2v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 0 1 2.83 0 2 2 0 0 1 0 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 0 1 2 2 2 2 0 0 1-2 2h-.09a1.65 1.65 0 0 0-1.51 1z"></path></svg>' },
]

const navGroups = ['资源来源', '转存处理', '管理'].map((label) => ({
  label,
  items: navItems.filter((item) => item.group === label),
}))

const sidebar = ref<HTMLElement | null>(null)
const menuToggle = ref<HTMLButtonElement | null>(null)
const sidebarOpen = ref(false)
const isCollapsed = ref(false)
const isMobile = ref(window.innerWidth <= 960)
const isDark = ref(false)
watch([isMobile, sidebarOpen], ([mobile, open]) => {
  document.documentElement.classList.toggle('navigation-open', mobile && open)
})

function focusNavigation() {
  const link = sidebar.value?.querySelector<HTMLElement>('.router-link-active')
    || sidebar.value?.querySelector<HTMLElement>('.nav-link')
  const target = link || sidebar.value
  target?.focus()
}

function checkMobile() {
  const wasMobile = isMobile.value
  const sidebarHadFocus = sidebar.value?.contains(document.activeElement)
  isMobile.value = window.innerWidth <= 960
  if (!isMobile.value) {
    sidebarOpen.value = false
  } else {
    isCollapsed.value = false // mobile sidebar is never collapsed
  }
  if (wasMobile !== isMobile.value && sidebarHadFocus) {
    void nextTick(() => {
      if (isMobile.value) menuToggle.value?.focus()
      else focusNavigation()
    })
  }
}

async function openSidebar() {
  if (!isMobile.value) return
  sidebarOpen.value = true
  await nextTick()
  if (sidebarOpen.value) focusNavigation()
}

async function closeSidebar() {
  if (!sidebarOpen.value) return
  sidebarOpen.value = false
  await nextTick()
  if (isMobile.value) menuToggle.value?.focus()
}

function handleSidebarKeydown(event: KeyboardEvent) {
  if (!isMobile.value || !sidebarOpen.value) return
  if (event.key === 'Escape') {
    event.preventDefault()
    void closeSidebar()
    return
  }
  if (event.key !== 'Tab') return
  const focusable = Array.from(sidebar.value?.querySelectorAll<HTMLElement>('a[href], button:not([disabled])') || [])
    .filter((element) => element.getClientRects().length > 0)
  const first = focusable[0]
  const last = focusable[focusable.length - 1]
  if (!first || !last) return
  const active = document.activeElement
  if (!sidebar.value?.contains(active) || (event.shiftKey ? active === first : active === last)) {
    event.preventDefault()
    const target = event.shiftKey ? last : first
    target.focus()
  }
}

function toggleCollapse() {
  isCollapsed.value = !isCollapsed.value
}

function toggleTheme() {
  isDark.value = !isDark.value
  if (isDark.value) {
    document.documentElement.classList.add('dark')
    localStorage.setItem('theme', 'dark')
  } else {
    document.documentElement.classList.remove('dark')
    localStorage.setItem('theme', 'light')
  }
}

function handleLogout() {
  authStore.logout(true)
}

async function fetchVersion() {
  try {
    const resp = await apiFetch('/api/system/version')
    const data = await resp.json()
    if (data.success && data.data?.version) {
      appVersion.value = String(data.data.version).startsWith('v')
        ? data.data.version
        : `v${data.data.version}`
    }
  } catch {
    appVersion.value = ''
  }
}

onMounted(() => {
  checkMobile()
  fetchVersion()
  window.addEventListener('resize', checkMobile)
  document.addEventListener('keydown', handleSidebarKeydown)
  if (!authStore.username) {
    authStore.fetchMe()
  }
  configStore.fetchConfig()

  const savedTheme = localStorage.getItem('theme')
  if (savedTheme === 'dark' || (!savedTheme && window.matchMedia('(prefers-color-scheme: dark)').matches)) {
    isDark.value = true
    document.documentElement.classList.add('dark')
  }
})

watch(
  () => configStore.config.server.web_title,
  (title) => {
    const value = (title || '').trim()
    document.title = value || 'Emos Upload Panel'
  },
  { immediate: true },
)

onUnmounted(() => {
  document.documentElement.classList.remove('navigation-open')
  window.removeEventListener('resize', checkMobile)
  document.removeEventListener('keydown', handleSidebarKeydown)
})
</script>

<style scoped>
.sidebar {
  width: 232px;
  min-width: 232px;
  height: 100vh;
  height: 100dvh;
  position: sticky;
  top: 0;
  overflow-y: auto;
  overscroll-behavior: contain;
  padding: 16px 12px;
  background: var(--bg-sidebar);
  border-right: 1px solid var(--line-soft);
  display: flex;
  flex-direction: column;
  transition: width 0.2s ease, min-width 0.2s ease, transform 0.2s ease;
  z-index: 20;
}

.sidebar.is-collapsed {
  width: 72px;
  min-width: 72px;
  padding: 16px 12px;
}

.brand {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  gap: 12px;
  margin-bottom: 24px;
  padding: 0 4px;
  overflow: hidden;
  white-space: nowrap;
}

.brand-text {
  flex: 1;
  min-width: 0;
}

.brand strong {
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  font-size: 16px;
  font-weight: 700;
  color: var(--text-main);
  letter-spacing: -0.02em;
}

.brand p {
  margin: 2px 0 0;
  color: var(--text-subtle);
  font-size: 13px;
}

.brand-badge {
  display: grid;
  place-items: center;
  width: 36px;
  height: 36px;
  border-radius: 10px;
  background: var(--brand-soft);
  color: var(--brand);
  font-weight: 700;
  font-size: 16px;
  flex-shrink: 0;
}

.nav-list {
  display: flex;
  flex-direction: column;
  gap: 16px;
  flex: 1;
  padding-bottom: 16px;
}

.nav-group {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.nav-group-title {
  margin: 0 0 4px;
  padding: 0 12px;
  color: var(--text-muted);
  font-size: 12px;
  font-weight: 600;
  line-height: 1.5;
}

.nav-link {
  padding: 10px 12px;
  border-radius: 8px;
  color: var(--text-subtle);
  font-weight: 500;
  font-size: 14px;
  transition: background-color 0.2s ease, color 0.2s ease;
  display: flex;
  align-items: center;
  gap: 12px;
  text-decoration: none;
  overflow: hidden;
  white-space: nowrap;
}

.sidebar.is-collapsed .nav-link {
  justify-content: center;
  padding: 10px;
}

.nav-icon {
  display: flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
}

.nav-link.router-link-active {
  background: var(--brand-soft);
  color: var(--brand);
  font-weight: 600;
}

.nav-link:hover:not(.router-link-active) {
  background: var(--bg-hover);
  color: var(--text-main);
}

.sidebar-footer {
  margin-top: auto;
  padding-top: 16px;
  border-top: 1px solid var(--line-soft);
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.user-row {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 8px 12px;
  color: var(--text-subtle);
  font-size: 14px;
  font-weight: 500;
  overflow: hidden;
  white-space: nowrap;
}

.sidebar.is-collapsed .user-row {
  justify-content: center;
  padding: 10px;
}

.user-row .nav-label {
  overflow: hidden;
  text-overflow: ellipsis;
}

.version-row {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 8px 12px;
  color: var(--text-muted);
  font-size: 13px;
  font-family: monospace;
  overflow: hidden;
  white-space: nowrap;
}

.sidebar.is-collapsed .version-row {
  justify-content: center;
  padding: 10px;
}

.version-row .nav-label {
  overflow: hidden;
  text-overflow: ellipsis;
}

.action-btn {
  width: 100%;
  padding: 8px 12px;
  border-radius: 8px;
  background: transparent;
  border: none;
  color: var(--text-subtle);
  cursor: pointer;
  font-weight: 500;
  font-size: 14px;
  font-family: inherit;
  transition: background-color 0.2s ease, color 0.2s ease;
  display: flex;
  align-items: center;
  gap: 12px;
  overflow: hidden;
  white-space: nowrap;
}

.sidebar.is-collapsed .action-btn {
  justify-content: center;
  padding: 10px;
}

.action-btn:hover {
  background: var(--bg-hover);
  color: var(--text-main);
}

.nav-link:focus-visible,
.action-btn:focus-visible,
.menu-toggle:focus-visible {
  outline: 2px solid var(--brand);
  outline-offset: 2px;
}

.sidebar-close {
  margin-left: auto;
}

.sidebar-close:focus-visible {
  outline-offset: -2px;
}

.sidebar-overlay {
  position: fixed;
  inset: 0;
  background: rgba(0, 0, 0, 0.4);
  z-index: 15;
  backdrop-filter: blur(2px);
  animation: fadeIn 0.3s ease;
}

@keyframes fadeIn {
  from { opacity: 0; }
  to { opacity: 1; }
}

.mobile-bar {
  display: none;
  align-items: center;
  gap: 16px;
  padding: 12px 16px;
  background: var(--bg-sidebar);
  border-bottom: 1px solid var(--line-soft);
  position: sticky;
  top: 0;
  z-index: 10;
  backdrop-filter: blur(8px);
  -webkit-backdrop-filter: blur(8px);
}

.menu-toggle {
  background: none;
  border: none;
  padding: 8px;
  min-width: 40px;
  min-height: 40px;
  flex-shrink: 0;
  cursor: pointer;
  color: var(--text-main);
  display: flex;
  align-items: center;
  justify-content: center;
  border-radius: 8px;
  transition: background 0.15s;
}
.menu-toggle:active { background: var(--bg-hover); }

.mobile-title {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-weight: 700;
  font-size: 16px;
  color: var(--text-main);
}

.mobile-version {
  font-size: 12px;
  color: var(--text-muted);
  font-family: monospace;
  margin-left: auto;
  min-width: 0;
  max-width: 30%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.content-wrapper {
  width: 100%;
  max-width: 1440px;
  min-width: 0;
  margin: 0 auto;
}

.content-wrapper > * {
  min-width: 0;
  max-width: 100%;
}

/* Page Transitions */
.fade-enter-active,
.fade-leave-active {
  transition: opacity 0.25s ease, transform 0.25s ease;
}

.fade-enter-from {
  opacity: 0;
  transform: translateY(10px);
}

.fade-leave-to {
  opacity: 0;
  transform: translateY(-10px);
}

@media (max-width: 960px) {
  .page-shell {
    flex-direction: column;
  }

  .sidebar {
    position: fixed;
    top: 0;
    left: 0;
    width: min(280px, calc(100vw - 48px));
    min-width: 0;
    transform: translateX(-100%);
    visibility: hidden;
    transition: transform 0.2s ease, visibility 0.2s;
  }

  .sidebar-open {
    transform: translateX(0);
    visibility: visible;
  }

  .mobile-bar {
    display: flex;
  }
  
  .page-main {
    padding: 0;
  }
  
  .content-wrapper {
    padding: 16px;
  }
}
</style>
