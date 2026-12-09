<template>
  <div class="cache-view page-stack">
    <PageHeaderCard eyebrow="管理 · 本地文件" title="缓存管理" subtitle="只清理不再使用的下载缓存。BT 做种目录和等待上传的文件受保护。">
      <el-button :loading="cacheStore.refreshing" :disabled="busy" @click="load">刷新</el-button>
      <el-button :disabled="busy || !orphanRows.length" @click="selectOrphans">选择未引用文件</el-button>
      <el-button type="danger" plain :disabled="busy || !selectedPaths.length" :loading="busy" @click="deleteSelected">删除所选（{{ selectedPaths.length }}）</el-button>
    </PageHeaderCard>
    <el-alert v-if="loadError" :title="loadError" type="warning" :closable="false" />
    <div v-if="cacheStore.result" class="cache-summary">
      <span>目录 <code>{{ cacheStore.result.dir }}</code></span>
      <span>{{ cacheStore.result.entries.length }} 个文件 · {{ formatBytes(cacheStore.result.total_size) }} · 未引用 {{ cacheStore.result.orphan_count }} 个</span>
      <span v-if="cacheStore.updatedAt">上次读取 {{ formatTime(cacheStore.updatedAt) }}</span>
    </div>
    <div v-if="focusedPath" class="page-toolbar">
      <span>正在定位关联文件</span><el-button link type="primary" @click="router.replace('/cache')">查看全部缓存</el-button>
    </div>
    <el-card :body-style="{ padding: '0' }">
      <el-table v-if="!isMobile" ref="tableRef" :data="entries" row-key="path" stripe @select="onSelection" @select-all="onSelection">
        <el-table-column type="selection" width="44" :selectable="(row: CacheEntry) => !busy && !isActiveRef(row)" />
        <el-table-column label="文件" min-width="240">
          <template #default="{ row }"><div class="file-name">{{ row.name }}</div><code class="cache-path">{{ row.path }}</code><div class="cache-tags"><el-tag v-if="row.is_temp" size="small" type="info">临时分片</el-tag><el-tag v-if="row.keep_local_file" size="small" type="warning">保留文件</el-tag></div></template>
        </el-table-column>
        <el-table-column label="大小" width="110"><template #default="{ row }">{{ formatBytes(row.size) }}</template></el-table-column>
        <el-table-column label="引用状态" width="140"><template #default="{ row }"><el-tag :type="isActiveRef(row) ? 'warning' : row.referenced ? 'primary' : 'info'">{{ referenceLabel(row) }}</el-tag></template></el-table-column>
        <el-table-column label="关联任务" min-width="200">
          <template #default="{ row }"><div v-if="row.task_id" class="cache-reference"><router-link class="page-link" :to="taskLink(row)">{{ row.task_file_name || row.task_id }}</router-link><StatusTag v-if="row.task_status" :status="row.task_status" /></div><span v-else>—</span></template>
        </el-table-column>
        <el-table-column label="修改时间" width="170"><template #default="{ row }">{{ formatTime(row.modified_at) }}</template></el-table-column>
        <template #empty>{{ emptyMessage }}</template>
      </el-table>
      <div v-else class="cache-cards">
        <el-empty v-if="!entries.length" :description="emptyMessage" />
        <article v-for="row in entries" :key="row.path" class="cache-card">
          <div class="cache-card__heading"><el-checkbox :model-value="selectedPaths.includes(row.path)" :disabled="busy || isActiveRef(row)" :aria-label="`选择缓存 ${row.name}`" @change="toggle(row.path)" /><strong>{{ row.name }}</strong></div>
          <code class="cache-path">{{ row.path }}</code>
          <div class="cache-tags"><span>{{ formatBytes(row.size) }}</span><el-tag :type="isActiveRef(row) ? 'warning' : 'info'" size="small">{{ referenceLabel(row) }}</el-tag><el-tag v-if="row.keep_local_file" size="small" type="warning">保留文件</el-tag></div>
          <router-link v-if="row.task_id" class="page-link" :to="taskLink(row)">查看关联任务 · {{ row.task_file_name || row.task_id }}</router-link>
          <StatusTag v-if="row.task_status" :status="row.task_status" />
          <span class="cache-time">{{ formatTime(row.modified_at) }}</span>
        </article>
      </div>
    </el-card>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage, ElMessageBox, type TableInstance } from 'element-plus'
import PageHeaderCard from '@/components/PageHeaderCard.vue'
import StatusTag from '@/components/StatusTag.vue'
import { useCacheStore } from '@/stores/cache'
import type { CacheEntry } from '@/types/api'
import { needsLocalFile } from '@/utils/task'
import { taskDetailLocation } from '@/utils/navigation'
import { formatBytes, formatTime } from '@/utils/format'

const cacheStore = useCacheStore()
const route = useRoute()
const router = useRouter()
const focusedPath = computed(() => typeof route.query.file === 'string' ? route.query.file : '')
const entries = computed(() => (cacheStore.result?.entries ?? []).filter(row => !focusedPath.value || row.path === focusedPath.value))
const isMobile = ref(window.innerWidth < 768)
const tableRef = ref<TableInstance>()
const selectedPaths = ref<string[]>([])
const busy = ref(false)
const loadError = ref('')
let alive = true
const orphanRows = computed(() => entries.value.filter(row => !row.referenced && !isActiveRef(row)))
const emptyMessage = computed(() => cacheStore.refreshing ? '正在读取缓存…' : focusedPath.value ? '关联文件已不在缓存中，可查看全部缓存' : '缓存目录为空')
function isActiveRef(row: CacheEntry) { return row.referenced && needsLocalFile(row.task_status || '') }
function referenceLabel(row: CacheEntry) { return isActiveRef(row) ? '任务需要此文件' : row.referenced ? '历史任务引用' : '未引用' }
function taskLink(row: CacheEntry) { return taskDetailLocation(row.task_id!, `/cache?${new URLSearchParams({ file: row.path })}`) }
function resize() { isMobile.value = window.innerWidth < 768 }
function onSelection(rows: CacheEntry[]) { selectedPaths.value = rows.filter(row => !isActiveRef(row)).map(row => row.path) }
function toggle(path: string) { selectedPaths.value = selectedPaths.value.includes(path) ? selectedPaths.value.filter(value => value !== path) : [...selectedPaths.value, path] }
function selectOrphans() { selectedPaths.value = orphanRows.value.map(row => row.path) }
watch(entries, () => {
  const allowed = new Set(entries.value.filter(row => !isActiveRef(row)).map(row => row.path))
  selectedPaths.value = selectedPaths.value.filter(path => allowed.has(path))
})
watch([entries, selectedPaths, isMobile], () => {
  void nextTick(() => { for (const row of entries.value) tableRef.value?.toggleRowSelection(row, selectedPaths.value.includes(row.path)) })
})
async function deleteSelected() {
  if (busy.value || !selectedPaths.value.length) return
  busy.value = true
  try {
    // Re-read dependencies before confirmation; the backend rechecks again at deletion.
    await cacheStore.fetchCache()
    if (!alive) return
    const chosen = new Set(selectedPaths.value)
    const rows = entries.value.filter(row => chosen.has(row.path) && !isActiveRef(row))
    if (!rows.length) { ElMessage.warning('文件状态已变化，当前没有可删除文件'); return }
    const retained = rows.filter(row => row.keep_local_file).length
    try {
      await ElMessageBox.confirm(`删除 ${rows.length} 个缓存文件（${formatBytes(rows.reduce((sum, row) => sum + row.size, 0))}）？此操作不可恢复。${retained ? `其中 ${retained} 个标记为保留，本次明确删除仍会清理这些普通缓存文件。` : ''}`, '删除缓存文件', { type: 'warning', confirmButtonText: '删除文件', cancelButtonText: '取消' })
    } catch { return }
    if (!alive) return
    const { deleted, failed } = await cacheStore.deletePaths(rows.map(row => row.path))
    if (!alive) return
    selectedPaths.value = Object.keys(failed)
    if (deleted.length) ElMessage.success(`已删除 ${deleted.length} 个文件`)
    if (Object.keys(failed).length) ElMessage.warning(`未删除 ${Object.keys(failed).length} 个：${Object.values(failed)[0]}`)
    await load()
  } catch (error) { if (alive) ElMessage.error(error instanceof Error ? error.message : '清理失败') }
  finally { busy.value = false }
}
async function load() {
  try { await cacheStore.fetchCache(); if (alive) loadError.value = '' }
  catch (error) { if (alive) loadError.value = error instanceof Error ? error.message : '读取失败，请刷新后重试' }
}
function visibility() { if (!document.hidden && !busy.value) void load() }
onMounted(() => { void load(); window.addEventListener('resize', resize); document.addEventListener('visibilitychange', visibility) })
onUnmounted(() => { alive = false; window.removeEventListener('resize', resize); document.removeEventListener('visibilitychange', visibility) })
</script>

<style scoped>
.cache-summary { display: flex; flex-wrap: wrap; justify-content: space-between; gap: 8px 16px; color: var(--text-subtle); font-size: 12px; }
.cache-summary code { overflow-wrap: anywhere; }
.file-name { font-weight: 600; line-height: 1.6; overflow-wrap: anywhere; }
.cache-path { display: block; font-size: 11px; color: var(--text-subtle); overflow-wrap: anywhere; line-height: 1.5; }
.cache-tags { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; margin-top: 5px; font-size: 12px; }
.cache-reference { display: flex; align-items: flex-start; flex-direction: column; gap: 6px; overflow-wrap: anywhere; }
.cache-cards { padding: 12px; display: grid; gap: 12px; }
.cache-card { display: grid; gap: 10px; padding: 14px; border: 1px solid var(--line-soft); border-radius: 12px; }
.cache-card__heading { display: flex; align-items: center; gap: 10px; min-width: 0; }
.cache-card__heading strong { overflow-wrap: anywhere; font-size: 14px; }
.cache-time { font-size: 11px; color: var(--text-subtle); }
.cache-card :deep(.status-tag) { justify-self: start; }
</style>
