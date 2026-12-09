<template>
  <div class="task-queue-view page-stack">
    <PageHeaderCard eyebrow="03 · 传输任务" title="传输任务" subtitle="下载、上传和转存确认分阶段展示；失败任务可在原处重试，不需要重新创建。">
      <el-button :loading="taskStore.listLoading" @click="refreshManually">刷新</el-button>
      <el-button type="primary" @click="router.push('/browse')">选择资源</el-button>
    </PageHeaderCard>

    <div class="queue-health" role="status">
      <span><i class="connection-dot" :class="{ connected: connection === 'live' }" />{{ connectionLabel }}<span v-if="lastSyncedAt"> · 对账 {{ formatTime(lastSyncedAt) }}</span></span>
      <span v-if="taskStore.runtime">{{ taskStore.runtime.scheduler_running ? '调度运行中' : '调度未运行' }} · {{ taskStore.runtime.current_task_ids?.length || 0 }} 个执行中 · 基础并发 {{ taskStore.runtime.max_concurrency }}</span>
      <span v-if="diskInfo">磁盘剩余 {{ formatBytes(diskInfo.free_bytes) }}</span>
    </div>
    <el-alert v-if="refreshError" :title="refreshError" description="当前可能是旧数据，将自动重试同步。" type="warning" :closable="false" />
    <el-alert v-if="context.error" :title="context.error" type="error" :closable="false">
      <el-button link @click="router.replace('/tasks')">重置筛选</el-button>
    </el-alert>

    <section v-if="taskStore.stats" aria-label="全部任务统计" class="queue-stats">
      <button v-for="item in stats" :key="item.filter" type="button" class="stat-tile" :class="{ selected: context.status === item.filter }" :aria-pressed="context.status === item.filter" @click="setFilter(item.filter)">
        <span>{{ item.label }}</span><strong>{{ item.count }}</strong>
      </button>
    </section>

    <el-card class="queue-panel" :body-style="{ padding: '0' }">
      <div class="page-toolbar queue-toolbar">
        <el-select :model-value="context.status" aria-label="筛选任务状态" placeholder="全部状态" clearable class="status-filter" @update:model-value="setFilter">
          <el-option v-for="item in filterOptions" :key="item.value" :label="item.label" :value="item.value" />
        </el-select>
        <span class="list-count">当前列表 {{ taskStore.total }} 项</span>
        <el-button v-if="!isMobile" text @click="changeView">{{ viewMode === 'table' ? '卡片视图' : '表格视图' }}</el-button>
        <el-button v-if="taskStore.total && !context.error" link type="primary" @click="selectAllTasks">{{ allSelected ? '取消全选' : '全选当前筛选' }}</el-button>
      </div>
      <div v-if="context.scan || context.ids.length" class="batch-scope">
        <span>{{ context.scan ? `扫描批次：${context.scan}` : `指定任务：${context.ids.length} 项` }}</span>
        <el-button link type="primary" @click="clearBatch">查看全部批次</el-button>
      </div>
      <div v-if="selectedTaskIds.length" class="selection-toolbar">
        <strong>已选 {{ selectedTaskIds.length }} 项</strong>
        <el-button size="small" :loading="batchBusy" @click="runBatch('pause', 'paused', '已暂停后续调度')">暂停调度</el-button>
        <el-button size="small" :loading="batchBusy" @click="runBatch('resume', 'resumed', '已恢复调度')">恢复调度</el-button>
        <el-button size="small" type="danger" plain :loading="batchBusy" @click="runBatch('delete', 'deleted', '已删除')">删除任务</el-button>
        <el-button size="small" text :disabled="batchBusy" @click="clearSelection">清空选择</el-button>
      </div>
      <p class="queue-hint">暂停调度不打断当前执行。上方统计为全部任务，筛选只影响当前列表与批量操作。</p>

      <el-table v-if="viewMode === 'table'" ref="tableRef" :data="taskStore.tasks" row-key="id" stripe @select="onSelectionChange" @select-all="onSelectionChange">
        <el-table-column type="selection" width="44" :selectable="() => !batchBusy" />
        <el-table-column label="文件 / 目标" min-width="250">
          <template #default="{ row }">
            <router-link class="task-title page-link" :to="taskDetailLocation(row.id, route.fullPath)">{{ row.source.file_name }}</router-link>
            <div class="task-meta">{{ row.target.title || '未命名目标' }}<span v-if="row.parsed.season != null"> · S{{ row.parsed.season }}E{{ row.parsed.episode ?? '?' }}</span></div>
            <code class="task-id">{{ row.id }}</code>
          </template>
        </el-table-column>
        <el-table-column label="状态与进度" min-width="340">
          <template #default="{ row }">
            <div class="task-state"><TaskStatusBadges :task="row" /><TaskProgress :task="row" /></div>
          </template>
        </el-table-column>
        <el-table-column label="异常 / 更新时间" min-width="190">
          <template #default="{ row }">
            <div v-if="row.result.error_message || row.upload.last_save_error" class="task-error">{{ row.upload.last_save_error || row.result.error_message }}</div>
            <span v-else class="task-meta">暂无异常</span>
            <div class="task-meta">{{ formatTime(row.updated_at) }}</div>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="136" fixed="right">
          <template #default="{ row }"><TaskActions :task="row" :busy="batchBusy || taskStore.busyTaskIds.includes(row.id)" @action="action => handleAction(action, row)" /></template>
        </el-table-column>
        <template #empty><span>{{ taskStore.listLoading ? '正在加载任务…' : '当前筛选下没有任务' }}</span></template>
      </el-table>

      <div v-else class="task-cards">
        <el-empty v-if="!taskStore.tasks.length" :description="taskStore.listLoading ? '正在加载任务…' : '当前筛选下没有任务'" />
        <article v-for="row in taskStore.tasks" :key="row.id" class="task-card">
          <div class="task-card__heading">
            <el-checkbox :model-value="selectedTaskIds.includes(row.id)" :disabled="batchBusy" :aria-label="`选择任务 ${row.source.file_name}`" @change="toggleCardSelection(row.id)" />
            <router-link class="task-title page-link" :to="taskDetailLocation(row.id, route.fullPath)">{{ row.source.file_name }}</router-link>
          </div>
          <p class="task-meta">{{ row.target.title || '未命名目标' }}</p>
          <TaskStatusBadges :task="row" />
          <TaskProgress :task="row" />
          <p v-if="row.result.error_message || row.upload.last_save_error" class="task-error">{{ row.upload.last_save_error || row.result.error_message }}</p>
          <div class="task-card__footer"><span class="task-meta">{{ formatTime(row.updated_at) }}</span><TaskActions :task="row" :busy="batchBusy || taskStore.busyTaskIds.includes(row.id)" @action="action => handleAction(action, row)" /></div>
        </article>
      </div>
      <div class="pagination-container">
        <el-pagination :small="isMobile" background layout="total, prev, pager, next" :current-page="taskStore.page" :page-size="taskStore.pageSize" :total="taskStore.total" @current-change="(page: number) => setContext({ page })" />
      </div>
    </el-card>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage, ElMessageBox, type TableInstance } from 'element-plus'
import PageHeaderCard from '@/components/PageHeaderCard.vue'
import TaskProgress from '@/components/TaskProgress.vue'
import TaskStatusBadges from '@/components/TaskStatusBadges.vue'
import TaskActions from '@/components/TaskActions.vue'
import { useTaskStore } from '@/stores/tasks'
import type { Task } from '@/types/api'
import type { TaskAction } from '@/utils/task-presentation'
import { apiGet, apiSend } from '@/utils/api'
import { formatBytes, formatTime } from '@/utils/format'
import { parseQueueQuery, taskDetailLocation, taskQueueLocation, type QueueContext } from '@/utils/navigation'
import { useTaskEvents } from '@/utils/task-events'

const router = useRouter()
const route = useRoute()
const taskStore = useTaskStore()
const context = computed(() => parseQueueQuery(route.query))
const isMobile = ref(window.innerWidth < 768)
const viewMode = computed(() => isMobile.value ? 'card' : context.value.view ?? 'table')
const tableRef = ref<TableInstance>()
const selectedTaskIds = ref<string[]>([])
const allSelected = ref(false)
const batchBusy = ref(false)
const diskInfo = ref<{ free_bytes: number } | null>(null)
let selectionRequest = 0
let disposed = false
let mounted = false
const { connection, connectionLabel, refreshError, lastSyncedAt } = useTaskEvents(refreshData)
const stats = computed(() => [
  { label: '全部任务', count: taskStore.stats?.total ?? 0, filter: '' },
  { label: '排队中', count: taskStore.stats?.queued ?? 0, filter: 'queued' },
  { label: '执行中', count: taskStore.stats?.active ?? 0, filter: 'downloading,uploading,saving' },
  { label: '需处理', count: taskStore.stats?.failed ?? 0, filter: 'download_failed,upload_failed' },
  { label: '已完成', count: taskStore.stats?.completed ?? 0, filter: 'completed' },
  { label: '已取消', count: taskStore.stats?.canceled ?? 0, filter: 'canceled' },
])
const filterOptions = [
  { value: 'queued', label: '排队中' }, { value: 'downloading,uploading,saving', label: '执行中' },
  { value: 'download_failed,upload_failed', label: '需处理' }, { value: 'completed', label: '已完成' },
  { value: 'canceled', label: '已取消' }, { value: 'downloading', label: '下载中' },
  { value: 'uploading', label: '上传中' }, { value: 'saving', label: '转存确认' },
  { value: 'upload_pending', label: '等待上传' }, { value: 'download_completed', label: '下载完成' },
]
function setContext(patch: QueueContext) {
  const current = context.value
  void router.replace(taskQueueLocation({ status: current.status, page: current.page, scan: current.scan, ids: current.ids, view: current.view, ...patch }))
}
function setFilter(status: string | undefined) { setContext({ status: status || '', page: 1 }) }
function changeView() { setContext({ view: viewMode.value === 'table' ? 'card' : 'table' }) }
function clearBatch() { setContext({ scan: '', ids: [], page: 1 }) }
function clearSelection() { ++selectionRequest; selectedTaskIds.value = []; allSelected.value = false }
function syncViewMode() { isMobile.value = window.innerWidth < 768 }
watch(() => `${context.value.status}|${context.value.scan}|${context.value.ids.join(',')}|${context.value.error}`, clearSelection)
watch(() => route.fullPath, () => {
  const c = context.value
  if (c.error || c.status !== taskStore.statusFilter || c.scan !== taskStore.scanFilter || c.ids.join(',') !== taskStore.idFilter || c.page !== taskStore.page) taskStore.resetList()
  if (!c.error && mounted) void refreshManually()
}, { immediate: true })
watch([() => taskStore.tasks, selectedTaskIds, viewMode], () => {
  void nextTick(() => { for (const row of taskStore.tasks) tableRef.value?.toggleRowSelection(row, selectedTaskIds.value.includes(row.id)) })
})
function onSelectionChange(rows: Task[]) {
  ++selectionRequest
  const pageIds = new Set(taskStore.tasks.map(task => task.id))
  selectedTaskIds.value = [...selectedTaskIds.value.filter(id => !pageIds.has(id)), ...rows.map(row => row.id)]
  allSelected.value = false
}
function toggleCardSelection(id: string) {
  ++selectionRequest
  selectedTaskIds.value = selectedTaskIds.value.includes(id) ? selectedTaskIds.value.filter(value => value !== id) : [...selectedTaskIds.value, id]
  allSelected.value = false
}
async function selectAllTasks() {
  if (context.value.error || batchBusy.value) return
  if (allSelected.value) { clearSelection(); return }
  const request = ++selectionRequest
  const c = context.value
  const query = new URLSearchParams({ status: c.status, scan_id: c.scan, ids: c.ids.join(',') })
  try {
    const ids = await apiGet<string[]>(`/api/tasks/ids?${query}`)
    if (disposed || request !== selectionRequest) return
    selectedTaskIds.value = ids
    allSelected.value = true
  } catch (error) { if (!disposed) ElMessage.error(error instanceof Error ? error.message : '获取任务列表失败') }
}
async function fetchDiskInfo() {
  try { const data = await apiGet<{ free_bytes: number }>('/api/system/disk'); if (!disposed) diskInfo.value = data } catch { /* optional telemetry */ }
}
async function refreshData() {
  if (disposed || context.value.error) return
  const c = context.value
  await Promise.all([
    taskStore.fetchTasks({ status: c.status, page: c.page, scanId: c.scan, ids: c.ids.join(',') }),
    taskStore.fetchTaskStats(), taskStore.fetchRuntimeStatus(), fetchDiskInfo(),
  ])
}
async function refreshManually() {
  try { await refreshData() } catch (error) { if (!disposed) ElMessage.error(error instanceof Error ? error.message : '刷新失败') }
}
async function refreshAfterAction() {
  if (disposed) return
  try { await refreshData() } catch { if (!disposed) ElMessage.warning('操作已完成，但刷新失败，请手动刷新确认') }
}
async function handleAction(action: TaskAction, task: Task) {
  if (disposed || batchBusy.value || context.value.error) return
  if (action === 'detail') { await router.push(taskDetailLocation(task.id, route.fullPath)); return }
  if (action === 'delete' || (action === 'retry' && task.status === 'completed')) {
    try {
      await ElMessageBox.confirm(action === 'delete' ? '删除任务及允许清理的本地文件？保留文件和 BT 做种数据不会被删除。' : '将重新上传此文件，可能产生新的远端媒体记录。是否继续？', action === 'delete' ? '删除任务' : '重新上传', { type: 'warning', confirmButtonText: '继续', cancelButtonText: '取消' })
    } catch { return }
    if (disposed) return
  }
  try {
    if (action === 'delete') await taskStore.deleteTask(task.id)
    else await taskStore.taskAction(task.id, action)
    if (disposed) return
    if (action === 'delete') selectedTaskIds.value = selectedTaskIds.value.filter(id => id !== task.id)
    const messages = { pause: '后续调度已暂停，当前执行不中断', resume: '已恢复调度', cancel: '任务已取消', retry: '任务已重新入队', delete: '任务已删除' }
    ElMessage.success(messages[action])
    await refreshAfterAction()
  } catch (error) { if (!disposed) ElMessage.error(error instanceof Error ? error.message : '任务操作失败') }
}
async function runBatch(action: string, resultKey: string, label: string) {
  const ids = [...selectedTaskIds.value]
  if (!ids.length || batchBusy.value || context.value.error) return
  batchBusy.value = true
  const selection = selectionRequest
  try {
    if (action === 'delete') {
      try { await ElMessageBox.confirm(`删除选中的 ${ids.length} 个任务及允许清理的本地文件？BT/保留文件不会删除。`, '批量删除', { confirmButtonText: '删除', cancelButtonText: '取消', type: 'warning' }) } catch { return }
      if (disposed) return
    }
    const result = await apiSend<Record<string, string[] | null>>(`/api/tasks/batch-${action}`, 'POST', { ids })
    if (disposed) return
    const succeeded = result[resultKey] ?? []
    const failed = result.failed ?? []
    selectedTaskIds.value = selection === selectionRequest ? failed : selectedTaskIds.value.filter(id => !succeeded.includes(id))
    allSelected.value = false
    if (failed.length) ElMessage.warning(`${label} ${succeeded.length} 项；${failed.length} 项未成功，失败项保留选中`)
    else ElMessage.success(`${label} ${succeeded.length} 项`)
    await refreshAfterAction()
  } catch (error) { if (!disposed) ElMessage.error(error instanceof Error ? error.message : '批量操作失败') }
  finally { batchBusy.value = false }
}
onMounted(() => { mounted = true; syncViewMode(); window.addEventListener('resize', syncViewMode) })
onUnmounted(() => { disposed = true; ++selectionRequest; window.removeEventListener('resize', syncViewMode) })
</script>

<style scoped>
.queue-health { display: flex; flex-wrap: wrap; justify-content: space-between; gap: 8px 16px; color: var(--text-subtle); font-size: 12px; }
.connection-dot { display: inline-block; width: 7px; height: 7px; border-radius: 50%; background: var(--color-warning); margin-right: 6px; }
.connection-dot.connected { background: var(--color-success); }
.queue-stats { display: grid; grid-template-columns: repeat(6, minmax(0, 1fr)); gap: 10px; }
.stat-tile { border: 1px solid var(--line-soft); border-radius: 12px; padding: 12px 14px; background: var(--bg-panel); color: var(--text-subtle); text-align: left; cursor: pointer; font: inherit; }
.stat-tile strong { display: block; margin-top: 5px; color: var(--text-main); font-size: 24px; font-variant-numeric: tabular-nums; }
.stat-tile span { font-size: 12px; }
.stat-tile.selected { border-color: var(--brand); background: var(--brand-soft); }
.queue-toolbar { padding: 16px 18px 8px; }
.status-filter { width: 160px; }
.list-count, .task-meta, .task-id, .queue-hint { font-size: 12px; color: var(--text-subtle); }
.queue-hint { margin: 0; padding: 4px 18px 12px; line-height: 1.5; }
.batch-scope, .selection-toolbar { display: flex; align-items: center; flex-wrap: wrap; gap: 8px 12px; padding: 10px 18px; border-top: 1px solid var(--line-soft); background: var(--brand-soft); font-size: 13px; overflow-wrap: anywhere; }
.batch-scope span { min-width: 0; }
.task-title { display: block; font-weight: 600; font-size: 14px; overflow-wrap: anywhere; line-height: 1.5; }
.task-meta { margin: 3px 0; overflow-wrap: anywhere; }
.task-id { display: inline-block; margin-top: 3px; font-size: 11px; overflow-wrap: anywhere; }
.task-state { display: grid; gap: 10px; padding-block: 4px; }
.task-error { color: var(--color-danger); font-size: 12px; line-height: 1.5; overflow-wrap: anywhere; }
.task-cards { display: grid; gap: 12px; padding: 12px; }
.task-card { display: grid; gap: 10px; min-width: 0; padding: 14px; border: 1px solid var(--line-soft); border-radius: 12px; background: var(--bg-panel); }
.task-card__heading, .task-card__footer { display: flex; align-items: center; gap: 12px; }
.task-card__heading .task-title { flex: 1; min-width: 0; }
.task-card__footer { justify-content: space-between; flex-wrap: wrap; border-top: 1px solid var(--line-soft); padding-top: 10px; }
.pagination-container { display: flex; justify-content: flex-end; padding: 14px 18px; border-top: 1px solid var(--line-soft); }
@media (max-width: 768px) {
  .queue-stats { grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 8px; }
  .stat-tile { padding: 10px; }
  .stat-tile strong { font-size: 20px; }
  .queue-toolbar, .batch-scope, .selection-toolbar { padding-inline: 12px; }
  .pagination-container { justify-content: center; padding-inline: 8px; }
}
</style>
