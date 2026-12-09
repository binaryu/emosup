import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useTaskStore } from '@/stores/tasks'
import { getToken } from '@/utils/api'
import type { LiveTaskEvent } from '@/utils/task'

// All callers await the full drain, including a refresh requested while a
// previous request was in flight. Reset inside finally, not a later callback.
export function createSerialRefresh(run: () => Promise<unknown>) {
  let active: Promise<void> | undefined
  let again = false
  return function refresh(): Promise<void> {
    if (active) {
      again = true
      return active
    }
    active = (async () => {
      try {
        do {
          again = false
          await Promise.resolve().then(run)
        } while (again)
      } finally { active = undefined }
    })()
    return active
  }
}

// Queue and detail use the same reconnect/reconciliation policy. SSE has no
// replay cursor, so every open/re-open needs an authoritative HTTP snapshot.
export function useTaskEvents(refresh: () => Promise<unknown>, options: {
  taskId?: () => string
  shouldPoll?: () => boolean
} = {}) {
  const store = useTaskStore()
  const connection = ref<'connecting' | 'live' | 'reconnecting' | 'hidden'>('connecting')
  const refreshError = ref('')
  const lastSyncedAt = ref('')
  let source: EventSource | undefined
  let refreshTimer: number | undefined
  let flushTimer: number | undefined
  let pollTimer: number | undefined
  let events: LiveTaskEvent[] = []
  let disposed = false
  let visible = true
  let refreshing = false
  let refreshNeeded = false
  let lastRefresh = 0

  function requestRefresh() {
    refreshNeeded = true
    if (disposed || !visible || refreshing || refreshTimer !== undefined) return
    // Trailing refresh is retained, not dropped during the cooldown window.
    refreshTimer = window.setTimeout(async () => {
      refreshTimer = undefined
      if (disposed || !visible) return
      refreshing = true
      refreshNeeded = false
      lastRefresh = Date.now()
      try {
        await refresh()
        if (!disposed) {
          refreshError.value = ''
          lastSyncedAt.value = new Date().toISOString()
        }
      } catch (error) {
        if (!disposed) refreshError.value = error instanceof Error ? error.message : '同步失败'
      } finally {
        refreshing = false
        if (refreshNeeded && !disposed) requestRefresh()
      }
    }, Math.max(0, 3000 - (Date.now() - lastRefresh)))
  }

  function connect() {
    if (disposed || !visible || source) return
    const token = getToken()
    const current = new EventSource(`/api/tasks/events${token ? `?token=${encodeURIComponent(token)}` : ''}`)
    source = current
    connection.value = 'connecting'
    current.onopen = () => {
      if (source !== current || disposed) return
      connection.value = 'live'
      requestRefresh()
    }
    // Native EventSource handles retries. Its next onopen reconciles all
    // state missed during the disconnect, even when the queue looked idle.
    current.onerror = () => {
      if (source === current && !disposed) connection.value = 'reconnecting'
    }
    current.onmessage = message => {
      if (source !== current || disposed) return
      try {
        const event = JSON.parse(message.data) as LiveTaskEvent
        if (!event?.task_id || (options.taskId && event.task_id !== options.taskId())) return
        events.push(event)
        if (flushTimer !== undefined) return
        flushTimer = window.setTimeout(() => {
          flushTimer = undefined
          const batch = events.splice(0)
          for (const item of batch) if (store.applyLiveEvent(item)) requestRefresh()
        }, 250)
      } catch { /* Ignore malformed events; periodic snapshots still reconcile. */ }
    }
  }

  function disconnect() {
    source?.close()
    source = undefined
    if (flushTimer !== undefined) window.clearTimeout(flushTimer)
    if (refreshTimer !== undefined) window.clearTimeout(refreshTimer)
    flushTimer = refreshTimer = undefined
    events = []
  }

  function visibilityChanged() {
    visible = !document.hidden
    if (visible) {
      connect()
      requestRefresh()
    } else {
      connection.value = 'hidden'
      disconnect()
    }
  }

  onMounted(() => {
    visibilityChanged()
    document.addEventListener('visibilitychange', visibilityChanged)
    pollTimer = window.setInterval(() => {
      if (!options.shouldPoll || options.shouldPoll()) requestRefresh()
    }, 12000)
  })
  onUnmounted(() => {
    disposed = true
    disconnect()
    if (pollTimer !== undefined) window.clearInterval(pollTimer)
    document.removeEventListener('visibilitychange', visibilityChanged)
  })

  const connectionLabel = computed(() => ({
    connecting: '正在连接', live: '实时连接', reconnecting: '重连中 · 定时同步兜底', hidden: '后台暂停同步',
  })[connection.value])
  return { connection, connectionLabel, refreshError, lastSyncedAt, requestRefresh }
}
