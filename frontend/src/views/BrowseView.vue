<template>
  <div class="browse-view page-stack">
    <PageHeaderCard eyebrow="01 · 选择来源" title="影片扫描" subtitle="浏览目录 → 勾选文件/文件夹 → 选择 TMDB → 开始扫描；或直接手动指定 ID 上传。">
      <el-button
        type="warning"
        plain
        :disabled="selectedVideos.length === 0"
        @click="openManualUpload(selectedVideos)"
      >
        手动上传 {{ selectedVideos.length > 0 ? `(${selectedVideos.length})` : '' }}
      </el-button>
      <el-button
        type="primary"
        :loading="scanStore.loading"
        :disabled="!canScan"
        @click="startScan"
      >
        {{ scanButtonLabel }}
      </el-button>
    </PageHeaderCard>

    <el-row :gutter="16">
      <!-- Left: TMDB + settings -->
      <el-col :xs="24" :md="8">
        <el-card class="panel-card">
          <template #header>扫描设置</template>
          <el-form label-position="top">
            <el-form-item label="文件来源">
              <div class="source-toggle">
                <button
                  type="button"
                  :class="['toggle-btn', { active: source === 'openlist' }]"
                  @click="switchSource('openlist')"
                >
                  OpenList
                </button>
                <button
                  type="button"
                  :class="['toggle-btn', { active: source === 'local' }]"
                  @click="switchSource('local')"
                >
                  本地媒体
                </button>
              </div>
              <p class="hint">
                {{ source === 'local'
                  ? '根目录可在「系统配置 → 本地媒体」修改'
                  : '浏览 OpenList 网盘目录' }}
              </p>
            </el-form-item>

            <TMDBPicker v-model:id="tmdbId" v-model:type="videoType" v-model:query="tmdbQuery" allow-auto />

            <div v-if="selectionSummary" class="selection-box">
              <div class="selection-title">当前选择</div>
              <div class="selection-text">{{ selectionSummary }}</div>
              <el-button link type="primary" size="small" @click="clearSelection">清空选择</el-button>
            </div>
          </el-form>
        </el-card>
      </el-col>

      <!-- Right: browser -->
      <el-col :xs="24" :md="16">
        <el-card class="panel-card">
          <template #header>
            <div class="browse-header">
              <div class="breadcrumb">
                <button type="button" class="crumb" @click="goTo('/')">根目录</button>
                <template v-for="(seg, idx) in pathSegments" :key="idx">
                  <span class="crumb-sep">/</span>
                  <button type="button" class="crumb" @click="goTo(seg.path)">{{ seg.name }}</button>
                </template>
              </div>
              <div class="browse-actions">
                <el-button v-if="currentPath !== '/'" link type="primary" @click="goUp">上级</el-button>
                <el-button :loading="loading" @click="loadEntries()">刷新</el-button>
              </div>
            </div>
          </template>

          <!-- Table View (Desktop) -->
          <el-table
            v-if="viewMode === 'table'"
            ref="tableRef"
            :data="entries"
            row-key="path"
            stripe
            @selection-change="onSelectionChange"
            @row-dblclick="onRowDblClick"
          >
            <el-table-column type="selection" width="42" :selectable="isSelectable" />
            <el-table-column label="名称" min-width="220" show-overflow-tooltip>
              <template #default="{ row }">
                <button
                  v-if="row.is_dir"
                  type="button"
                  class="name-link"
                  @click="enterDirectory(row.path)"
                >
                  📁 {{ row.name }}
                </button>
                <span v-else>{{ isVideoFile(row.name) ? '🎬' : '📄' }} {{ row.name }}</span>
              </template>
            </el-table-column>
            <el-table-column label="类型" width="72" align="center">
              <template #default="{ row }">
                <el-tag :type="row.is_dir ? 'success' : ''" size="small" effect="plain">
                  {{ row.is_dir ? '目录' : '文件' }}
                </el-tag>
              </template>
            </el-table-column>
            <el-table-column label="大小" width="100" align="right">
              <template #default="{ row }">
                {{ row.is_dir ? '-' : formatSizeInMB(row.size) }}
              </template>
            </el-table-column>
            <el-table-column label="操作" width="130" fixed="right">
              <template #default="{ row }">
                <el-button v-if="row.is_dir" link type="primary" size="small" @click="enterDirectory(row.path)">
                  进入
                </el-button>
                <el-button
                  v-else-if="isVideoFile(row.name)"
                  link
                  type="warning"
                  size="small"
                  @click="openManualUpload([row])"
                >
                  手动上传
                </el-button>
              </template>
            </el-table-column>
          </el-table>

          <!-- Card View (Mobile) -->
          <div v-else class="browse-card-list">
            <el-empty v-if="!entries.length" description="暂无文件" />
            <div
              v-for="row in entries"
              :key="row.path"
              class="browse-card"
              @click="handleCardClick(row)"
            >
              <el-checkbox
                v-if="isSelectable(row)"
                class="card-check"
                :model-value="isCardSelected(row)"
                @click.stop
                @change="toggleSelect(row)"
              />
              <div class="card-icon">{{ row.is_dir ? '📁' : isVideoFile(row.name) ? '🎬' : '📄' }}</div>
              <div class="card-info">
                <div class="card-name">{{ row.name }}</div>
                <div class="card-meta">
                  <span class="card-type">{{ row.is_dir ? '目录' : '文件' }}</span>
                  <span v-if="!row.is_dir" class="card-size">{{ formatSizeInMB(row.size) }}</span>
                </div>
              </div>
              <div class="card-actions-right">
                <button
                  v-if="row.is_dir"
                  type="button"
                  class="card-enter"
                  @click.stop="enterDirectory(row.path)"
                >
                  进入
                </button>
                <button
                  v-else-if="isVideoFile(row.name)"
                  type="button"
                  class="card-manual"
                  @click.stop="openManualUpload([row])"
                >
                  上传
                </button>
              </div>
            </div>
          </div>
        </el-card>
      </el-col>
    </el-row>

    <!-- Manual Upload Dialog -->
    <ManualUploadDialog ref="manualDialogRef" :source="source" />
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import TMDBPicker from '@/components/TMDBPicker.vue'
import { parseBrowseQuery, positiveTMDBId, requestGeneration, type TMDBType } from '@/utils/tmdb'
import { scanLocation } from '@/utils/navigation'
import { ElMessage } from 'element-plus'
import type { TableInstance } from 'element-plus'

import ManualUploadDialog from '@/components/ManualUploadDialog.vue'
import PageHeaderCard from '@/components/PageHeaderCard.vue'
import { useScanStore } from '@/stores/scans'
import type { OpenListEntry } from '@/types/api'
import { apiFetch, parseApiResponse } from '@/utils/api'
import { formatSizeInMB } from '@/utils/format'
import { extractShowTitle, isVideoFile } from '@/utils/media'

const router = useRouter()
const route = useRoute()
const browsePath = route.path
const initial = parseBrowseQuery(route.query)
const directoryGeneration = requestGeneration()
let alive = true
let syncingSelection = false
const scanStore = useScanStore()
const tableRef = ref<TableInstance>()
const manualDialogRef = ref<InstanceType<typeof ManualUploadDialog>>()

const source = ref<'openlist' | 'local'>(initial.source)
const loading = ref(false)
const currentPath = ref(initial.path)
const displayPath = ref(initial.path)
const tmdbId = ref(initial.tmdb ? String(initial.tmdb) : '')
const tmdbQuery = ref('')
const videoType = ref<TMDBType>(initial.type)
const entries = ref<OpenListEntry[]>([])
const selected = ref<OpenListEntry[]>([])
const viewMode = ref<'table' | 'card'>(typeof window !== 'undefined' && window.innerWidth < 768 ? 'card' : 'table')
async function saveContext() {
  if (!alive || route.path !== browsePath) return
  await router.replace({ path: browsePath, query: { ...route.query, source: source.value, path: currentPath.value, tmdb: tmdbId.value || undefined, type: videoType.value } })
}
watch([tmdbId, videoType], () => { void saveContext() })
watch(() => route.query, query => {
  if (route.path !== browsePath) return
  const context = parseBrowseQuery(query)
  const changed = source.value !== context.source || currentPath.value !== context.path
  source.value = context.source
  currentPath.value = context.path
  tmdbId.value = typeof query.tmdb === 'string' ? query.tmdb : ''
  videoType.value = context.type
  if (changed) {
    clearSelection()
    entries.value = []
    displayPath.value = context.path
    void loadEntries()
  }
})
watch(viewMode, async () => { await syncTableSelection() }, { flush: 'pre' })
async function syncTableSelection() {
  syncingSelection = true
  await nextTick()
  tableRef.value?.clearSelection()
  for (const row of selected.value) tableRef.value?.toggleRowSelection(row, true)
  await nextTick()
  syncingSelection = false
}

const pathSegments = computed(() => {
  const parts = displayPath.value.replace(/\/+$/, '').split('/').filter(Boolean)
  const segs: Array<{ name: string; path: string }> = []
  let acc = ''
  for (const part of parts) {
    acc += `/${part}`
    segs.push({ name: part, path: acc })
  }
  return segs
})

const selectedDirs = computed(() => selected.value.filter((e) => e.is_dir))
const selectedVideos = computed(() => selected.value.filter((e) => !e.is_dir && isVideoFile(e.name)))

const selectionSummary = computed(() => {
  const d = selectedDirs.value.length
  const f = selectedVideos.value.length
  if (!d && !f) return ''
  const parts: string[] = []
  if (d) parts.push(`${d} 个文件夹`)
  if (f) parts.push(`${f} 个视频`)
  return parts.join(' · ') + '（将递归扫描文件夹内视频）'
})

const canScan = computed(() => {
  const hasTarget = selectedDirs.value.length > 0 || selectedVideos.value.length > 0 || currentPath.value !== ''
  const hasTmdb = !!positiveTMDBId(tmdbId.value)
  return hasTarget && hasTmdb && !loading.value && !scanStore.loading
})

const scanButtonLabel = computed(() => {
  const n = selectedDirs.value.length + selectedVideos.value.length
  if (n > 0) return `扫描所选 (${n})`
  return '扫描当前目录'
})

const apiBase = () => (source.value === 'local' ? '/api/local/list' : '/api/openlist/list')

function isSelectable(row: OpenListEntry) {
  return row.is_dir || isVideoFile(row.name)
}

function syncViewMode() {
  if (typeof window === 'undefined') return
  viewMode.value = window.innerWidth < 768 ? 'card' : 'table'
}

function isCardSelected(row: OpenListEntry) {
  return selected.value.some((e) => e.path === row.path)
}

function toggleSelect(row: OpenListEntry) {
  const idx = selected.value.findIndex((e) => e.path === row.path)
  if (idx >= 0) {
    selected.value.splice(idx, 1)
  } else {
    selected.value.push(row)
  }
}

function handleCardClick(row: OpenListEntry) {
  if (row.is_dir) {
    enterDirectory(row.path)
    return
  }
  if (isSelectable(row)) {
    toggleSelect(row)
  }
}

function switchSource(next: 'openlist' | 'local') {
  if (source.value === next) return
  source.value = next
  currentPath.value = '/'
  clearSelection()
  entries.value = []
  displayPath.value = '/'
  void saveContext()
  loadEntries()
}

async function loadEntries(showLoading = true) {
  const current = directoryGeneration.next()
  const requestedSource = source.value
  const requestedPath = currentPath.value
  const valid = () => alive && current() && requestedSource === source.value && requestedPath === currentPath.value
  if (showLoading) loading.value = true
  try {
    const data = await parseApiResponse<{ path: string; items: OpenListEntry[] }>(
      await apiFetch(`${apiBase()}?path=${encodeURIComponent(currentPath.value)}`),
    )
    if (!valid()) return
    displayPath.value = data.path
    syncingSelection = true
    entries.value = data.items
    const paths = new Set(selected.value.map(row => row.path))
    selected.value = data.items.filter(row => paths.has(row.path) && isSelectable(row))
    await syncTableSelection()
  } catch (error) {
    if (valid()) ElMessage.error(error instanceof Error ? error.message : '加载失败')
  } finally {
    if (valid() && showLoading) loading.value = false
  }
}

function enterDirectory(path: string) {
  goTo(path)
  const title = extractShowTitle(path)
  if (title) {
    tmdbQuery.value = title
  }
}

function goTo(path: string) {
  clearSelection()
  entries.value = []
  currentPath.value = path || '/'
  displayPath.value = currentPath.value
  void saveContext()
  loadEntries()
}

function goUp() {
  const parts = currentPath.value.replace(/\/$/, '').split('/')
  parts.pop()
  goTo(parts.join('/') || '/')
}

function onSelectionChange(rows: OpenListEntry[]) {
  if (!syncingSelection && viewMode.value === 'table') selected.value = rows.filter(isSelectable)
}

function onRowDblClick(row: OpenListEntry) {
  if (row.is_dir) enterDirectory(row.path)
}

function clearSelection() {
  selected.value = []
  tableRef.value?.clearSelection()
}

/**
 * Unified scan entry:
 * - If rows selected → pass their paths (files + dirs). Backend expands dirs.
 * - If nothing selected → scan current directory.
 */
async function startScan() {
  if (!positiveTMDBId(tmdbId.value)) {
    ElMessage.warning('请先搜索并选择影片，或手动填写 TMDB ID')
    return
  }

  if (!canScan.value) return
  await saveContext()
  if (!alive || route.path !== browsePath || !canScan.value) return
  const from = route.fullPath
  const targets = selected.value
    .filter((e) => e.is_dir || isVideoFile(e.name))
    .map((e) => e.path)

  const path = currentPath.value || '/'
  const filePaths = targets.length > 0 ? targets : [path]

  try {
    const created = await scanStore.createScan(
      path,
      Number(tmdbId.value),
      videoType.value,
      '',
      source.value,
      filePaths,
    )
    if (created && alive) {
      ElMessage.success(`扫描完成，共 ${created.total_count} 个视频`)
      router.push(scanLocation(created.id, from))
    }
  } catch (e) {
    if (alive) ElMessage.error(e instanceof Error ? e.message : '扫描失败')
  }
}

function openManualUpload(items: OpenListEntry[]) {
  const videos = items.filter((e) => !e.is_dir && isVideoFile(e.name))
  if (videos.length === 0) {
    ElMessage.warning('请选择至少一个视频文件')
    return
  }
  manualDialogRef.value?.open(videos)
}

onMounted(() => {
  syncViewMode()
  window.addEventListener('resize', syncViewMode)
  loadEntries()
})

onBeforeUnmount(() => {
  alive = false
  directoryGeneration.invalidate()
  window.removeEventListener('resize', syncViewMode)
})
</script>

<style scoped>
.browse-view { width: 100%; }
.panel-card { border-radius: 16px; margin-bottom: 16px; height: fit-content; }

.browse-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}
.browse-actions { display: flex; align-items: center; gap: 8px; }

.breadcrumb {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 2px;
  font-size: 13px;
  min-width: 0;
}
.crumb {
  border: none;
  background: transparent;
  color: var(--brand);
  cursor: pointer;
  padding: 2px 4px;
  border-radius: 4px;
  font: inherit;
  max-width: 160px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.crumb:hover { background: var(--brand-soft); }
.crumb-sep { color: var(--text-muted); }

.name-link {
  border: none;
  background: none;
  padding: 0;
  color: var(--text-main);
  font: inherit;
  cursor: pointer;
  text-align: left;
}
.name-link:hover { color: var(--brand); }

.source-toggle {
  display: flex;
  gap: 2px;
  padding: 4px;
  background: rgba(0, 0, 0, 0.04);
  border-radius: 12px;
}
html.dark .source-toggle { background: rgba(255, 255, 255, 0.06); }

.toggle-btn {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  padding: 10px 12px;
  border: none;
  border-radius: 10px;
  background: transparent;
  color: var(--text-main);
  font-size: 13px;
  font-weight: 500;
  cursor: pointer;
  transition: all 0.2s ease;
  font-family: inherit;
}
.toggle-btn:hover:not(.active) { background: rgba(128, 128, 128, 0.1); }
.toggle-btn.active {
  background: var(--el-color-primary);
  color: #fff;
  box-shadow: 0 1px 3px rgba(0, 0, 0, 0.15);
  font-weight: 600;
}

.hint {
  margin: 8px 0 0;
  font-size: 12px;
  color: var(--text-muted);
  line-height: 1.4;
}

.tmdb-results {
  display: flex;
  flex-direction: column;
  gap: 6px;
  max-height: 280px;
  overflow-y: auto;
  margin: -4px 0 12px;
  padding-right: 4px;
}
.tmdb-card {
  display: flex;
  gap: 12px;
  padding: 8px 10px;
  border-radius: 10px;
  cursor: pointer;
  transition: all 0.2s ease;
  border: 1.5px solid var(--line-soft);
  background: var(--bg-panel);
}
.tmdb-card:hover {
  border-color: var(--brand-border);
  background: var(--bg-hover);
}
.tmdb-card.selected {
  border-color: var(--brand);
  background: var(--brand-soft);
  box-shadow: 0 0 0 1px var(--brand);
}
.tmdb-poster {
  width: 44px;
  height: 60px;
  border-radius: 6px;
  overflow: hidden;
  flex-shrink: 0;
  background: var(--bg-hover);
  border: 1px solid var(--line-soft);
}
.tmdb-poster img { width: 100%; height: 100%; object-fit: cover; }
.tmdb-no-poster {
  width: 100%;
  height: 100%;
  display: grid;
  place-items: center;
  color: var(--text-muted);
  font-size: 12px;
}
.tmdb-info {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  justify-content: center;
  gap: 4px;
}
.tmdb-title {
  font-size: 13px;
  font-weight: 600;
  color: var(--text-main);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.tmdb-meta {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 11px;
  color: var(--text-subtle);
}

.selection-box {
  margin-top: 8px;
  padding: 12px;
  border-radius: 10px;
  background: var(--brand-soft);
  border: 1px solid rgba(59, 130, 246, 0.2);
}
.selection-title {
  font-size: 12px;
  font-weight: 600;
  color: var(--brand);
  margin-bottom: 4px;
}
.selection-text {
  font-size: 13px;
  color: var(--text-main);
  margin-bottom: 4px;
}

/* Card View (Mobile) */
.browse-card-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.browse-card {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 12px;
  border: 1px solid var(--line-soft);
  border-radius: 12px;
  background: var(--bg-panel);
  cursor: pointer;
  transition: border-color 0.15s, box-shadow 0.15s;
  -webkit-tap-highlight-color: transparent;
}
.browse-card:active { border-color: var(--brand); box-shadow: var(--shadow-sm); }

.card-check { flex-shrink: 0; }

.card-icon {
  width: 38px;
  height: 38px;
  display: grid;
  place-items: center;
  font-size: 20px;
  background: var(--bg-hover);
  border-radius: 10px;
  flex-shrink: 0;
}

.card-info {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 3px;
}

.card-name {
  font-size: 14px;
  font-weight: 600;
  color: var(--text-main);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  word-break: break-all;
}

.card-meta {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  color: var(--text-muted);
}

.card-type {
  font-size: 11px;
  padding: 1px 6px;
  border-radius: 4px;
  background: var(--bg-hover);
  color: var(--text-subtle);
}

.card-actions-right {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.card-enter {
  border: none;
  background: var(--brand-soft);
  color: var(--brand);
  font-size: 13px;
  font-weight: 600;
  padding: 6px 14px;
  border-radius: 8px;
  cursor: pointer;
  font-family: inherit;
}
.card-enter:active { opacity: 0.8; }

.card-manual {
  border: none;
  background: rgba(230, 162, 60, 0.15);
  color: #e6a23c;
  font-size: 13px;
  font-weight: 600;
  padding: 6px 12px;
  border-radius: 8px;
  cursor: pointer;
  font-family: inherit;
}
.card-manual:active { opacity: 0.8; }
</style>
