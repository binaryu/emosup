import { defineStore } from 'pinia'

import type { BatchCreateTasksResponse, ScanItem, ScanSession } from '@/types/api'
import { apiGet, apiSend } from '@/utils/api'

type ScanItemPatch = Pick<ScanItem, 'selected_item_type' | 'selected_item_id' | 'selected_title' | 'confirmed'>
type Enqueue = (scanId: string, itemIds: string[], keepLocalFile: boolean) => Promise<BatchCreateTasksResponse>

function itemPatch(row: ScanItem): ScanItemPatch {
  return {
    selected_item_type: row.selected_item_type,
    selected_item_id: row.selected_item_id,
    selected_title: row.selected_title,
    confirmed: row.confirmed,
  }
}

export function scanItemTaskError(row: ScanItem | undefined, source: string): string {
  if (!row) return '扫描项不存在'
  if (!row.confirmed) return '请先确认匹配结果'
  if (!['ve', 'vl'].includes(row.selected_item_type.trim())) return '目标类型必须为 ve 或 vl'
  if (!Number.isSafeInteger(row.selected_item_id) || row.selected_item_id <= 0) return '目标 ID 必须为正整数'
  if (!row.is_video) return '不是视频文件'
  if (source !== 'local' && source !== 'bt' && !row.raw_url.trim()) return '缺少下载地址'
  return ''
}

export const useScanStore = defineStore('scans', {
  state: () => ({
    scans: [] as ScanSession[],
    loading: false,
    deleting: false,
    submitting: false,
    fetchVersion: 0,
  }),
  getters: {
    // ponytail: serialize scan operations; use per-scan locks only if parallel editing is needed.
    busy: (state): boolean => state.loading || state.deleting || state.submitting,
  },
  actions: {
    async fetchScans() {
      if (this.busy) return
      this.loading = true
      const version = ++this.fetchVersion
      try {
        const scans = await apiGet<ScanSession[]>('/api/scans')
        if (version === this.fetchVersion) this.scans = scans
      } finally {
        this.loading = false
      }
    },
    // BT scans may finish after navigation, while another scan list is loading.
    // Do not lose the result or overwrite an existing unsaved editor draft.
    receiveScan(scan: ScanSession) {
      ++this.fetchVersion
      if (!this.scans.some(item => item.id === scan.id)) this.scans.unshift(scan)
    },
    async createScan(path: string, tmdbId: number, videoType = '', filePath = '', source = '', filePaths: string[] = []) {
      if (this.busy) throw new Error('扫描操作进行中，请稍候')
      this.loading = true
      try {
        const data = await apiSend<ScanSession>('/api/scans', 'POST', {
          path,
          file_path: filePath || undefined,
          file_paths: filePaths.length > 0 ? filePaths : undefined,
          source: source || undefined,
          tmdb_id: tmdbId,
          video_type: videoType || undefined,
        })
        this.scans = [data, ...this.scans.filter((item) => item.id !== data.id)]
        return data
      } finally {
        this.loading = false
      }
    },
    async updateScanItem(scanId: string, itemId: string, patch: Partial<ScanItemPatch>) {
      if (this.busy) throw new Error('扫描操作进行中，请稍候')
      this.loading = true
      const scan = this.scans.find((item) => item.id === scanId)
      const row = scan?.items.find((item) => item.id === itemId)
      const before = row && itemPatch(row)
      try {
        const data = await apiSend<ScanItem>(`/api/scans/${scanId}/items/${itemId}`, 'PATCH', { ...patch })
        if (scan && row && before) {
          // Keep row identity (table selection/editor) and any edits made while the request was pending.
          const changed = Object.fromEntries(Object.entries(itemPatch(row)).filter(([key, value]) => value !== before[key as keyof ScanItemPatch]))
          Object.assign(row, data, changed)
          scan.updated_at = data.updated_at
        }
        return data
      } finally {
        this.loading = false
      }
    },
    async saveAndEnqueue(scanId: string, itemIds: string[], enqueue: Enqueue, keepLocalFile = false): Promise<BatchCreateTasksResponse> {
      if (this.busy) throw new Error('扫描操作进行中，请勿重复提交')
      const scan = this.scans.find((item) => item.id === scanId)
      if (!scan) throw new Error('扫描结果不存在')
      this.submitting = true
      try {
        // Capture every edit before the first request; never enqueue an old server-side match after a failed save.
        const rows = new Map(scan.items.map((row) => [row.id, row]))
        const snapshots = [...new Set(itemIds)].map((id) => {
          const row = rows.get(id)
          return { id, error: scanItemTaskError(row, scan.source), patch: row && itemPatch(row) }
        })
        const result: BatchCreateTasksResponse = { created: [], failed: [] }
        const savedIds: string[] = []
        for (const { id, error, patch } of snapshots) {
          if (error || !patch) {
            result.failed.push({ item_id: id, reason: `校验失败：${error}` })
            continue
          }
          try {
            await apiSend<ScanItem>(`/api/scans/${scanId}/items/${id}`, 'PATCH', patch)
            savedIds.push(id)
          } catch (error) {
            result.failed.push({ item_id: id, reason: `保存失败：${error instanceof Error ? error.message : '请求失败'}` })
          }
        }
        if (savedIds.length) {
          try {
            const queued = await enqueue(scanId, savedIds, keepLocalFile)
            result.created = queued.created.filter((item) => savedIds.includes(item.item_id))
            const createdIds = new Set(result.created.map((item) => item.item_id))
            for (const id of savedIds) {
              if (!createdIds.has(id)) {
                const failure = queued.failed.find((item) => item.item_id === id)
                result.failed.push({ item_id: id, reason: `入队失败：${failure?.reason || '服务端未返回该项结果，请先检查任务队列'}` })
              }
            }
          } catch (error) {
            const reason = `入队结果未确认：${error instanceof Error ? error.message : '请求失败'}；请先检查任务队列再重试`
            result.failed.push(...savedIds.map((item_id) => ({ item_id, reason })))
          }
        }
        const createdIds = new Set(result.created.map((item) => item.item_id))
        scan.items = scan.items.filter((item) => !createdIds.has(item.id))
        scan.total_count = scan.items.length
        scan.matched_count = scan.items.filter((item) => item.match_status === 'matched').length
        scan.unmatched_count = scan.total_count - scan.matched_count
        if (!scan.total_count) this.scans = this.scans.filter((item) => item.id !== scanId)
        return result
      } finally {
        this.submitting = false
      }
    },
    async deleteScan(scanId: string) {
      if (this.busy) throw new Error('扫描操作进行中，请稍候')
      this.deleting = true
      try {
        await apiSend(`/api/scans/${scanId}`, 'DELETE')
        this.scans = this.scans.filter((item) => item.id !== scanId)
      } finally {
        this.deleting = false
      }
    },
    async deleteScanItem(scanId: string, itemId: string) {
      return this.deleteScanItems(scanId, [itemId])
    },
    /** Batch-delete scan items in one request; returns the refreshed scan. */
    async deleteScanItems(scanId: string, itemIds: string[]) {
      if (this.busy) throw new Error('扫描操作进行中，请稍候')
      this.deleting = true
      try {
        const data = await apiSend<ScanSession>(`/api/scans/${scanId}/items`, 'DELETE', {
          item_ids: itemIds,
        })
        this.applyScan(scanId, data)
        return data
      } finally {
        this.deleting = false
      }
    },
    /** Apply deletion results without replacing the remaining editors' drafts. */
    applyScan(scanId: string, data: ScanSession) {
      const scan = this.scans.find((item) => item.id === scanId)
      if (!scan) return
      if (data.total_count === 0) {
        this.scans = this.scans.filter((item) => item.id !== scanId)
        return
      }
      const drafts = new Map(scan.items.map((item) => [item.id, item]))
      scan.items = data.items.map((item) => drafts.get(item.id) ?? item)
      scan.total_count = data.total_count
      scan.matched_count = data.matched_count
      scan.unmatched_count = data.unmatched_count
      scan.updated_at = data.updated_at
    },
  },
})
