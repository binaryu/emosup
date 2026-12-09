<template>
  <div class="task-detail-view page-stack">
    <PageHeaderCard eyebrow="03 · 任务详情" :title="task?.source.file_name || '任务详情'" subtitle="状态、进度和操作与任务列表一致；转存确认结束后才算整个任务完成。">
      <el-button @click="router.push(returnPath)">{{ returnLabel }}</el-button>
      <el-button :loading="taskStore.detailLoading || taskStore.logLoading" @click="loadDetail">刷新</el-button>
    </PageHeaderCard>
    <div class="detail-sync" role="status">{{ connectionLabel }}</div>
    <el-alert v-if="taskStore.detailError" :title="taskStore.detailError" description="无法确认当前任务的最新信息，操作已禁用，请刷新重试。" type="error" :closable="false" />
    <div v-else-if="!task" class="empty-detail" role="status">正在加载当前任务…</div>

    <div v-if="task" class="detail-grid">
      <div class="page-stack">
        <el-card>
          <template #header><div class="section-title">执行概览</div></template>
          <div class="page-stack">
            <TaskStatusBadges :task="task" />
            <TaskProgress :task="task" />
            <el-alert v-if="task.result.error_message" :title="task.result.error_message" :description="`阶段：${task.result.error_stage || '未知'} · 错误码：${task.result.error_code || '无'}`" type="error" :closable="false" />
            <div v-if="task.status === 'saving' || task.upload.last_save_error" class="save-note">
              <strong>转存确认</strong>
              <span>保存重试 {{ task.upload.save_retry_count }} 次</span>
              <p v-if="task.upload.last_save_error">{{ task.upload.last_save_error }}</p>
              <p v-else>文件已上传，正在等待 Emos 合并或保存确认。</p>
            </div>
          </div>
        </el-card>

        <el-card>
          <template #header><div class="section-title">来源与目标</div></template>
          <dl class="info-grid">
            <div><dt>来源类型</dt><dd>{{ sourceLabel }}</dd></div>
            <div><dt>扫描时大小</dt><dd>{{ formatBytes(task.source.file_size) }}</dd></div>
            <div class="full-width"><dt>来源路径</dt><dd class="path-value">{{ task.source.path }}</dd></div>
            <div><dt>目标标题</dt><dd>{{ task.target.title || '未命名' }}</dd></div>
            <div><dt>目标条目</dt><dd>{{ task.target.item_type }}-{{ task.target.item_id }}</dd></div>
            <div><dt>TMDB ID</dt><dd>{{ task.target.tmdb_id || '未指定' }}</dd></div>
            <div><dt>季 / 集</dt><dd>S{{ task.parsed.season ?? '-' }}E{{ task.parsed.episode ?? '-' }}<span v-if="task.parsed.is_special"> · 特别篇</span></dd></div>
            <div class="full-width" v-if="task.source.bt_hash"><dt>BT 文件关联</dt><dd><code>{{ task.source.bt_hash }}</code> · 文件 {{ task.source.bt_file_index ?? '未知' }} <router-link class="page-link" :to="`/bt?hash=${encodeURIComponent(task.source.bt_hash)}`">查看 BT 来源</router-link></dd></div>
          </dl>
        </el-card>

        <el-card>
          <template #header><div class="section-title">任务信息</div></template>
          <dl class="info-grid">
            <div class="full-width"><dt>任务 ID</dt><dd><code>{{ task.id }}</code></dd></div>
            <div class="full-width"><dt>来源批次</dt><dd v-if="task.scan_session_id"><router-link class="page-link" :to="taskQueueLocation({ scan: task.scan_session_id })">{{ task.scan_session_id }} · 查看同批任务</router-link></dd><dd v-else>手动创建</dd></div>
            <div><dt>创建时间</dt><dd>{{ formatTime(task.created_at) }}</dd></div>
            <div><dt>更新时间</dt><dd>{{ formatTime(task.updated_at) }}</dd></div>
            <div><dt>结束时间</dt><dd>{{ formatTime(task.finished_at) }}</dd></div>
            <div><dt>重试次数</dt><dd>{{ task.retry_count }}</dd></div>
          </dl>
          <details class="checkpoints">
            <summary>查看传输检查点与本地文件</summary>
            <div class="page-stack">
              <TaskProgress :task="task" stage="download" />
              <TaskProgress :task="task" stage="upload" />
              <dl class="info-grid">
                <div class="full-width"><dt>本地文件</dt><dd class="path-value">{{ task.download.local_path || '尚未落盘' }}</dd></div>
                <div><dt>上传存储</dt><dd>{{ task.upload.storage || '默认' }}</dd></div>
                <div><dt>上传文件 ID</dt><dd><code>{{ task.upload.file_id || '-' }}</code></dd></div>
              </dl>
            </div>
          </details>
        </el-card>
      </div>

      <aside class="page-stack detail-aside">
        <el-card>
          <template #header><div class="section-title">任务操作</div></template>
          <TaskActions :task="task" :busy="!canOperate" :compact="false" :show-detail="false" class="detail-actions" @action="handleAction" />
          <p class="operation-note">暂停调度不会中断当前执行。删除任务时，BT 和标记保留的本地文件仍会保留。</p>
        </el-card>
        <el-card>
          <template #header><div class="section-title">运行日志</div></template>
          <el-alert v-if="taskStore.logError" :title="taskStore.logError" type="warning" :closable="false" />
          <ol v-if="logEntries.length" class="task-log">
            <li v-for="entry in logEntries" :key="entry.id" :class="`log-${entry.level}`">
              <time>{{ formatTime(entry.time) }}</time><p>{{ entry.message }}</p>
            </li>
          </ol>
          <el-empty v-else :description="taskStore.logLoading ? '正在加载日志…' : '暂无日志'" :image-size="60" />
        </el-card>
      </aside>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onUnmounted, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { useRoute, useRouter } from 'vue-router'
import PageHeaderCard from '@/components/PageHeaderCard.vue'
import TaskProgress from '@/components/TaskProgress.vue'
import TaskStatusBadges from '@/components/TaskStatusBadges.vue'
import TaskActions from '@/components/TaskActions.vue'
import { useTaskStore } from '@/stores/tasks'
import type { TaskLogEntry } from '@/types/api'
import type { TaskAction } from '@/utils/task-presentation'
import { isTerminal } from '@/utils/task'
import { createSerialRefresh, useTaskEvents } from '@/utils/task-events'
import { safeReturnTo, taskQueueLocation } from '@/utils/navigation'
import { formatBytes, formatTime } from '@/utils/format'

const route = useRoute()
const router = useRouter()
const taskStore = useTaskStore()
let disposed = false
let loadCurrent: () => Promise<void> = async () => {}
const taskId = computed(() => String(route.params.id ?? ''))
const task = computed(() => taskStore.activeTask?.id === taskId.value ? taskStore.activeTask : null)
const returnPath = computed(() => safeReturnTo(route.query.from))
const returnLabel = computed(() => {
  if (returnPath.value.startsWith('/bt')) return '返回 BT 下载'
  if (returnPath.value.startsWith('/cache')) return '返回缓存管理'
  if (returnPath.value.startsWith('/scans')) return '返回匹配确认'
  if (returnPath.value.startsWith('/browse')) return '返回选择来源'
  return '返回任务列表'
})
const sourceLabel = computed(() => task.value?.source.type === 'bt' ? 'BT / qBittorrent' : task.value?.source.type === 'local' ? '本地文件' : 'OpenList')
const canOperate = computed(() => Boolean(task.value) && !taskStore.detailLoading && !taskStore.detailError && !taskStore.busyTaskIds.includes(taskId.value))
const { connectionLabel } = useTaskEvents(loadDetail, {
  taskId: () => taskId.value,
  shouldPoll: () => !task.value || !isTerminal(task.value.status) || Boolean(taskStore.detailError || taskStore.logError),
})
const logEntries = computed<TaskLogEntry[]>(() => {
  const items = taskStore.activeTaskLog?.task_id === taskId.value ? [...taskStore.activeTaskLog.items] : []
  const current = task.value
  if (!current) return items
  const error = current.result.error_message?.trim()
  if (error && !items.some(item => item.message.includes(error))) items.push({ id: `error-${current.id}`, level: 'error', message: error, time: current.result.last_error_at || current.updated_at })
  const saveError = current.upload.last_save_error?.trim()
  if (saveError && !items.some(item => item.message.includes(saveError))) items.push({ id: `save-${current.id}`, level: 'warn', message: saveError, time: current.updated_at })
  return items.sort((a, b) => Date.parse(a.time) - Date.parse(b.time))
})
function loadDetail() { return loadCurrent() }
async function handleAction(action: TaskAction) {
  if (disposed || !canOperate.value || !task.value || action === 'detail') return
  const id = taskId.value
  if (action === 'delete' || (action === 'retry' && task.value.status === 'completed')) {
    try {
      await ElMessageBox.confirm(action === 'delete' ? '删除任务及允许清理的本地文件？BT/保留文件不会被删除。' : '将重新上传此文件，可能产生新的远端媒体记录。是否继续？', action === 'delete' ? '删除任务' : '重新上传', { confirmButtonText: '继续', cancelButtonText: '取消', type: 'warning' })
    } catch { return }
    if (disposed || taskId.value !== id) return
  }
  try {
    if (action === 'delete') await taskStore.deleteTask(id)
    else await taskStore.taskAction(id, action)
    if (disposed || taskId.value !== id) return
    if (action === 'delete') {
      ElMessage.success('任务已删除')
      await router.push(returnPath.value)
      return
    }
    await loadDetail()
    if (disposed || taskId.value !== id) return
    const labels = { pause: '后续调度已暂停，当前执行不中断', resume: '已恢复调度', cancel: '任务已取消', retry: '任务已重新入队' }
    ElMessage.success(labels[action])
  } catch (error) { if (!disposed && taskId.value === id) ElMessage.error(error instanceof Error ? error.message : '任务操作失败') }
}
watch(taskId, id => {
  taskStore.selectTask(id)
  loadCurrent = createSerialRefresh(async () => {
    if (disposed || taskId.value !== id) return
    await Promise.all([taskStore.fetchTask(id), taskStore.fetchTaskLog(id)])
  })
  void loadDetail()
}, { immediate: true })
onUnmounted(() => { disposed = true; taskStore.selectTask('') })
</script>

<style scoped>
.detail-sync { color: var(--text-subtle); font-size: 12px; }
.detail-grid { display: grid; grid-template-columns: minmax(0, 1fr) minmax(280px, 340px); gap: 16px; align-items: start; }
.detail-aside { min-width: 0; }
.info-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 16px 24px; margin: 0; }
.info-grid dt { margin-bottom: 5px; font-size: 12px; color: var(--text-subtle); }
.info-grid dd { margin: 0; font-size: 14px; line-height: 1.6; overflow-wrap: anywhere; }
.full-width { grid-column: 1 / -1; }
.path-value, code { font-size: 12px; overflow-wrap: anywhere; }
.save-note { border-left: 3px solid var(--color-warning); padding-left: 12px; font-size: 13px; color: var(--text-subtle); }
.save-note strong { margin-right: 12px; color: var(--text-main); }
.save-note p { margin: 6px 0 0; overflow-wrap: anywhere; }
.checkpoints { margin-top: 20px; border-top: 1px solid var(--line-soft); }
.checkpoints summary { padding: 14px 0; cursor: pointer; color: var(--brand); font-size: 13px; }
.detail-actions { display: grid; }
.operation-note { margin: 14px 0 0; color: var(--text-subtle); font-size: 12px; line-height: 1.6; }
.task-log { list-style: none; margin: 0; padding: 0; max-height: 520px; overflow-y: auto; }
.task-log li { border-left: 2px solid var(--line-soft); padding: 0 0 16px 12px; }
.task-log time { font-size: 11px; color: var(--text-subtle); }
.task-log p { margin: 4px 0 0; font-size: 12px; line-height: 1.6; overflow-wrap: anywhere; }
.task-log .log-error { border-color: var(--color-danger); }
.task-log .log-warn { border-color: var(--color-warning); }
@media (max-width: 960px) { .detail-grid { grid-template-columns: minmax(0, 1fr); } }
@media (max-width: 480px) { .info-grid { grid-template-columns: minmax(0, 1fr); } }
</style>
