import { defineStore } from 'pinia'

import type {
  BatchCreateTasksResponse, CreateManualTasksPayload, CreateManualTasksResponse,
  RuntimeStatus, Task, TaskListResponse, TaskLog, TaskStats,
} from '@/types/api'
import { apiGet, apiSend } from '@/utils/api'
import { applyTaskPatch, compareTime, mergeTaskSnapshot, patchFromEvent, isTerminal } from '@/utils/task'
import type { LiveTaskEvent, TaskPatch } from '@/utils/task'

export const useTaskStore = defineStore('tasks', {
  state: () => ({
    tasks: [] as Task[],
    total: 0,
    page: 1,
    pageSize: 20,
    statusFilter: '',
    scanFilter: '',
    idFilter: '',
    activeTaskId: '',
    activeTask: null as Task | null,
    activeTaskLog: null as TaskLog | null,
    detailError: '',
    logError: '',
    stats: null as TaskStats | null,
    runtime: null as RuntimeStatus | null,
    listLoading: false,
    detailLoading: false,
    logLoading: false,
    pendingCreates: 0,
    busyTaskIds: [] as string[],
    listRequest: 0,
    detailRequest: 0,
    logRequest: 0,
    statsRequest: 0,
    runtimeRequest: 0,
    live: {} as Record<string, TaskPatch>,
  }),
  getters: {
    loading: state => state.listLoading || state.detailLoading || state.logLoading || state.pendingCreates > 0 || state.busyTaskIds.length > 0,
  },
  actions: {
    findTask(id: string): Task | undefined {
      const row = this.tasks.find(task => task.id === id)
      const detail = this.activeTask?.id === id ? this.activeTask : undefined
      if (!row) return detail
      if (!detail) return row
      return row.retry_count > detail.retry_count || (row.retry_count === detail.retry_count && compareTime(row.updated_at, detail.updated_at) > 0) ? row : detail
    },
    pruneLive() {
      const visible = new Set(this.tasks.map(task => task.id))
      if (this.activeTaskId) visible.add(this.activeTaskId)
      for (const id of Object.keys(this.live)) if (!visible.has(id)) delete this.live[id]
    },
    resetList() {
      ++this.listRequest
      this.listLoading = false
      this.tasks = []
      this.total = 0
      this.pruneLive()
    },
    async fetchTasks(options?: { status?: string; page?: number; pageSize?: number; scanId?: string; ids?: string }) {
      const request = ++this.listRequest
      const status = options?.status ?? this.statusFilter
      const page = options?.page ?? this.page
      const pageSize = options?.pageSize ?? this.pageSize
      const scanId = options?.scanId ?? this.scanFilter
      const ids = options?.ids ?? this.idFilter
      if (page !== this.page || status !== this.statusFilter || pageSize !== this.pageSize || scanId !== this.scanFilter || ids !== this.idFilter) this.tasks = []
      this.statusFilter = status
      this.scanFilter = scanId
      this.idFilter = ids
      this.page = page
      this.pageSize = pageSize
      this.listLoading = true
      const params = new URLSearchParams({ page: String(page), page_size: String(pageSize) })
      if (status) params.set('status', status)
      if (scanId) params.set('scan_id', scanId)
      if (ids) params.set('ids', ids)
      try {
        const data = await apiGet<TaskListResponse>(`/api/tasks?${params}`)
        if (request !== this.listRequest) return
        // Preserve server ordering, overlay only newer server-stamped live data.
        this.tasks = data.items.map(task => mergeTaskSnapshot(this.findTask(task.id), task, this.live[task.id]))
        this.total = data.total
        this.page = data.page
        this.pageSize = data.page_size
      } catch (error) {
        if (request === this.listRequest) throw error
      } finally {
        if (request === this.listRequest) {
          this.listLoading = false
          this.pruneLive()
        }
      }
    },
    selectTask(taskId: string) {
      if (this.activeTaskId === taskId) return
      ++this.detailRequest
      ++this.logRequest
      this.activeTaskId = taskId
      this.activeTask = null
      this.activeTaskLog = null
      this.detailError = ''
      this.logError = ''
      this.detailLoading = false
      this.logLoading = false
      this.pruneLive()
    },
    async fetchTask(taskId: string) {
      if (this.activeTaskId !== taskId) return
      const request = ++this.detailRequest
      this.detailLoading = true
      try {
        const data = await apiGet<Task>(`/api/tasks/${encodeURIComponent(taskId)}`)
        if (request !== this.detailRequest || this.activeTaskId !== taskId) return
        if (data.id !== taskId) throw new Error('任务响应与当前详情不匹配')
        this.activeTask = mergeTaskSnapshot(this.findTask(taskId), data, this.live[taskId])
        this.detailError = ''
        return this.activeTask
      } catch (error) {
        if (request === this.detailRequest && this.activeTaskId === taskId) {
          this.detailError = error instanceof Error ? error.message : '加载任务详情失败'
        }
      } finally {
        if (request === this.detailRequest) this.detailLoading = false
      }
    },
    async fetchTaskLog(taskId: string) {
      if (this.activeTaskId !== taskId) return
      const request = ++this.logRequest
      this.logLoading = true
      try {
        const data = await apiGet<TaskLog>(`/api/tasks/${encodeURIComponent(taskId)}/logs`)
        if (request !== this.logRequest || this.activeTaskId !== taskId) return
        if (data.task_id !== taskId) throw new Error('日志响应与当前任务不匹配')
        this.activeTaskLog = data
        this.logError = ''
        return data
      } catch (error) {
        if (request === this.logRequest && this.activeTaskId === taskId) {
          this.logError = error instanceof Error ? error.message : '加载任务日志失败'
        }
      } finally {
        if (request === this.logRequest) this.logLoading = false
      }
    },
    async fetchTaskStats() {
      const request = ++this.statsRequest
      const data = await apiGet<TaskStats>('/api/tasks/stats')
      if (request === this.statsRequest) this.stats = data
      return data
    },
    async fetchRuntimeStatus() {
      const request = ++this.runtimeRequest
      const data = await apiGet<RuntimeStatus>('/api/system/runtime')
      if (request === this.runtimeRequest) this.runtime = data
      return data
    },
    async batchCreateTasks(scanSessionId: string, itemIds: string[], keepLocalFile = false) {
      this.pendingCreates++
      try {
        return await apiSend<BatchCreateTasksResponse>('/api/tasks/batch-create', 'POST', {
          scan_session_id: scanSessionId, item_ids: itemIds, keep_local_file: keepLocalFile,
        })
      } finally { this.pendingCreates-- }
    },
    async createManualTasks(payload: CreateManualTasksPayload) {
      this.pendingCreates++
      try {
        return await apiSend<CreateManualTasksResponse>('/api/tasks/manual', 'POST', payload)
      } finally { this.pendingCreates-- }
    },
    async taskAction(taskId: string, action: 'cancel' | 'retry' | 'pause' | 'resume') {
      if (this.busyTaskIds.includes(taskId)) throw new Error('该任务正在执行操作，请稍候')
      this.busyTaskIds.push(taskId)
      try {
        const data = await apiSend<Task>(`/api/tasks/${encodeURIComponent(taskId)}/${action}`, 'POST')
        this.syncTask(data)
        return data
      } finally {
        this.busyTaskIds = this.busyTaskIds.filter(id => id !== taskId)
      }
    },
    cancelTask(taskId: string) { return this.taskAction(taskId, 'cancel') },
    retryTask(taskId: string) { return this.taskAction(taskId, 'retry') },
    pauseTask(taskId: string) { return this.taskAction(taskId, 'pause') },
    resumeTask(taskId: string) { return this.taskAction(taskId, 'resume') },
    async deleteTask(taskId: string) {
      if (this.busyTaskIds.includes(taskId)) throw new Error('该任务正在执行操作，请稍候')
      this.busyTaskIds.push(taskId)
      try {
        await apiSend(`/api/tasks/${encodeURIComponent(taskId)}`, 'DELETE')
        // An already-in-flight list must not resurrect the deleted row.
        ++this.listRequest
        this.listLoading = false
        this.tasks = this.tasks.filter(item => item.id !== taskId)
        this.total = Math.max(0, this.total - 1)
        delete this.live[taskId]
        if (this.activeTaskId === taskId) this.selectTask('')
      } finally {
        this.busyTaskIds = this.busyTaskIds.filter(id => id !== taskId)
      }
    },
    syncTask(task: Task) {
      const merged = mergeTaskSnapshot(this.findTask(task.id), task, this.live[task.id])
      const index = this.tasks.findIndex(item => item.id === task.id)
      if (index >= 0) this.tasks[index] = merged
      if (this.activeTaskId === task.id) this.activeTask = merged
    },
    // Returns true only when a phase/attempt notification needs a full snapshot.
    // Off-page progress never triggers a full-list request storm.
    applyLiveEvent(event: LiveTaskEvent): boolean {
      if (!event?.task_id) return false
      const patch = patchFromEvent(event)
      if (!patch) return ['done', 'download', 'uploading', 'saving'].includes(event.status ?? '')
      const current = this.findTask(event.task_id)
      if (!current && this.activeTaskId !== event.task_id && !this.listLoading) return false
      if (current && (patch.retry < current.retry_count || (patch.retry === current.retry_count && isTerminal(current.status)))) return false
      if (current && patch.retry === current.retry_count && (current.status === 'saving' ||
        (patch.status === 'downloading' && ['download_completed', 'upload_pending', 'uploading'].includes(current.status)))) return false
      const previous = this.live[event.task_id]
      if (previous && (patch.retry < previous.retry || (patch.retry === previous.retry && compareTime(patch.at, previous.at) <= 0))) return false
      this.live[event.task_id] = patch
      if (!current) return false
      const merged = applyTaskPatch(current, patch)
      const index = this.tasks.findIndex(task => task.id === event.task_id)
      if (index >= 0) this.tasks[index] = merged
      // Detail updates do not depend on the task being on the current page.
      if (this.activeTaskId === event.task_id && this.activeTask) this.activeTask = applyTaskPatch(this.activeTask, patch)
      return patch.retry > current.retry_count || merged.status !== current.status
    },
    hasActiveTasks(): boolean {
      return this.tasks.some(task => !isTerminal(task.status))
    },
  },
})
