import { defineStore } from 'pinia'
import type { CacheListResult } from '@/types/api'
import { apiGet, apiSend } from '@/utils/api'
import { needsLocalFile } from '@/utils/task'

export const useCacheStore = defineStore('cache', {
  state: () => ({
    result: null as CacheListResult | null,
    refreshing: false,
    deleting: false,
    request: 0,
    updatedAt: '',
  }),
  getters: { loading: state => state.refreshing || state.deleting },
  actions: {
    async fetchCache() {
      const request = ++this.request
      this.refreshing = true
      try {
        const data = await apiGet<CacheListResult>('/api/cache')
        if (request === this.request) {
          this.result = data
          this.updatedAt = new Date().toISOString()
        }
        return data
      } catch (error) {
        if (request === this.request) throw error
      } finally { if (request === this.request) this.refreshing = false }
    },
    async deletePaths(paths: string[]) {
      if (this.deleting) throw new Error('缓存删除正在进行中，请稍候')
      this.deleting = true
      try {
        const data = await apiSend<{ deleted: string[]; failed: Record<string, string> }>('/api/cache/delete', 'POST', { paths })
        ++this.request
        this.refreshing = false
        if (this.result) {
          const deleted = new Set(data.deleted)
          const entries = this.result.entries.filter(entry => !deleted.has(entry.path))
          this.result = { ...this.result, entries,
            total_size: entries.reduce((sum, entry) => sum + entry.size, 0),
            orphan_count: entries.filter(entry => !entry.referenced).length,
            active_ref_count: entries.filter(entry => entry.referenced && needsLocalFile(entry.task_status || '')).length,
          }
        }
        return data
      } finally { this.deleting = false }
    },
  },
})
