<template>
  <div class="scan-results-page page-stack" :aria-busy="scanStore.busy">
    <PageHeaderCard
      eyebrow="02 · 匹配确认"
      title="匹配确认"
      subtitle="核对影片与分集后加入队列。只移除入队成功项，失败项保留编辑，可继续处理。"
    >
      <el-button :disabled="scanStore.busy" @click="router.push(sourceReturn)">返回选择来源</el-button>
      <el-button :disabled="scanStore.busy" @click="router.push(taskQueueLocation({ scan: focusedScanId || undefined }))">{{ focusedScanId ? '查看本批任务' : '任务队列' }}</el-button>
      <el-button :loading="scanStore.loading" :disabled="scanStore.busy" @click="refreshScans">刷新</el-button>
    </PageHeaderCard>

    <div v-if="focusedScanId" class="page-toolbar">
      <span>本次扫描：<code>{{ focusedScanId }}</code></span>
      <el-button link type="primary" @click="showAllScans">查看全部待确认结果</el-button>
    </div>
    <el-alert v-if="focusError" :title="focusError" type="warning" :closable="false" />
    <div v-if="lastBatch" class="batch-result" role="status">
      <span>已入队 {{ lastBatch.created }} 项<span v-if="lastBatch.failed">，{{ lastBatch.failed }} 项待处理</span>。</span>
      <el-button type="primary" plain @click="router.push(taskQueueLocation({ scan: lastBatch.scanId }))">查看本批任务</el-button>
    </div>
    <el-empty
      v-if="!scanStore.loading && validScans.length === 0"
      description="当前没有待确认文件，可返回来源继续选择；已入队任务请到任务队列查看。"
      style="margin-top: 40px"
    />

    <el-space v-else :inert="scanStore.busy" direction="vertical" fill size="large" style="width: 100%">
      <el-card v-for="scan in validScans" :key="scan.id" class="scan-card" :class="{ 'is-focused': scan.id === focusedScanId }" :id="`scan-${scan.id}`">
        <template #header>
          <div class="scan-header">
            <div>
              <strong>{{ scan.path }}</strong>
              <el-tag
                :type="scan.source === 'openlist' ? 'primary' : 'warning'"
                size="small"
                effect="plain"
                style="margin-left: 10px"
              >
                {{ scan.source === 'openlist' ? 'OpenList' : scan.source === 'bt' ? 'BT 下载' : '本地' }}
              </el-tag>
              <p>
                TMDB ID: {{ scan.tmdb_id }} / 类型: {{ scan.video_type || '自动' }} / 共
                {{ scan.total_count }} 项 / 已匹配 {{ scan.matched_count }} 项
              </p>
            </div>

            <div class="scan-actions">
              <el-checkbox
                :model-value="keepLocalFor(scan.id)"
                :disabled="scan.source === 'bt' || scanStore.busy"
                @update:model-value="(value: boolean) => setKeepLocal(scan.id, value)"
              >{{ scan.source === 'bt' ? '强制保留本地文件（BT 做种）' : '保留本地文件' }}</el-checkbox>
              <el-button
                type="primary"
                size="small"
                :disabled="scanStore.busy || (selectedItemIdsByScan[scan.id] || []).length === 0"
                :loading="scanStore.submitting"
                @click="createTasks(scan.id)"
              >
                加入队列
              </el-button>
              <el-button
                type="danger"
                plain
                size="small"
                :disabled="scanStore.busy || (selectedItemIdsByScan[scan.id] || []).length === 0"
                :loading="scanStore.deleting"
                @click="deleteSelectedItems(scan.id)"
              >
                删除选中
              </el-button>
              <el-button
                type="warning"
                plain
                size="small"
                @click="selectEmptyMedia(scan)"
              >
                全选空资源
              </el-button>
              <el-button
                type="danger"
                plain
                size="small"
                :loading="scanStore.deleting"
                @click="deleteScan(scan.id)"
              >
                删除扫描
              </el-button>
              <el-button
                type="primary"
                plain
                size="small"
                :loading="scanStore.loading"
                @click="rescan(scan)"
              >
                重新扫描
              </el-button>
            </div>
          </div>
        </template>

        <div class="table-scroll">
          <!-- Table View (Desktop) -->
          <el-table
            v-if="viewMode === 'table'"
            :ref="(el: unknown) => setTableRef(scan.id, el)"
            :data="scan.items"
            row-key="id"
            stripe
            @selection-change="(rows: ScanItem[]) => onSelectionChange(scan.id, rows)"
            @row-click="(row: ScanItem, _column: unknown, event: MouseEvent) => onRowClick(scan.id, row, event)"
          >
            <el-table-column type="expand" width="48">
              <template #default="{ row }">
                <ScanItemEditor :row="row" />
              </template>
            </el-table-column>
          <el-table-column
            type="selection"
            width="42"
            :reserve-selection="true"
          />
          <el-table-column prop="file_name" label="文件名" min-width="200" show-overflow-tooltip />
          <el-table-column label="大小" width="100" align="right">
            <template #default="{ row }">
              {{ formatSizeInMB(row.file_size) }}
            </template>
          </el-table-column>
          <el-table-column label="解析结果" width="150">
            <template #default="{ row }">
              <span class="parse-info">
                S{{ row.parsed.season ?? '-' }}E{{ row.parsed.episode ?? '-' }}
                <template v-if="row.parsed.is_special"> · 特别篇</template>
              </span>
            </template>
          </el-table-column>
          <el-table-column label="匹配" width="90" align="center">
            <template #default="{ row }">
              <StatusTag :status="row.match_status" />
            </template>
          </el-table-column>
          <el-table-column label="资源" width="70" align="center">
            <template #default="{ row }">
              <el-tag v-if="row.has_media === false" type="danger" size="small" effect="plain">空</el-tag>
              <el-tag v-else-if="row.has_media === true" type="success" size="small" effect="plain">有</el-tag>
              <span v-else class="muted-text">-</span>
            </template>
          </el-table-column>
          <el-table-column label="目标" min-width="180" show-overflow-tooltip>
            <template #default="{ row }">
              <span v-if="row.selected_title" class="target-title">{{ row.selected_title }}</span>
              <span v-else class="muted-text">{{ row.match_reason || '未匹配' }}</span>
            </template>
          </el-table-column>
          <el-table-column label="操作" width="200" fixed="right">
            <template #default="{ row }">
              <el-button type="primary" link size="small" @click="saveItem(scan.id, row.id, row)">保存</el-button>
              <el-button
                type="success"
                link
                size="small"
                :disabled="!canCreateTask(row, scan.source)"
                @click="createSingleTask(scan.id, row)"
              >
                入队
              </el-button>
              <el-button type="danger" link size="small" @click="deleteItem(scan.id, row)">删除</el-button>
            </template>
          </el-table-column>
          </el-table>

          <!-- Card View (Mobile) -->
          <div v-else class="item-card-list">
            <el-empty v-if="!scan.items.length" description="暂无扫描项" />
            <div
              v-for="row in scan.items"
              :key="row.id"
              class="item-card"
            >
              <div class="item-card-main" @click="toggleExpand(row.id)">
                <el-checkbox
                  class="item-check"
                  :model-value="isItemSelected(scan.id, row.id)"
                  :disabled="scanStore.busy"
                  @click.stop
                  @change="toggleItemSelect(scan.id, row)"
                />
                <div class="item-thumb">{{ row.is_video ? '🎬' : '📄' }}</div>
                <div class="item-info">
                  <div class="item-name">{{ row.file_name }}</div>
                  <div class="item-meta">
                    <span>S{{ row.parsed.season ?? '-' }}E{{ row.parsed.episode ?? '-' }}<template v-if="row.parsed.is_special"> · 特别篇</template></span>
                    <span>{{ formatSizeInMB(row.file_size) }}</span>
                    <el-tag v-if="row.has_media === false" type="danger" size="small" effect="plain">空</el-tag>
                    <el-tag v-else-if="row.has_media === true" type="success" size="small" effect="plain">有</el-tag>
                  </div>
                  <div class="item-target">
                    <span v-if="row.selected_title" class="target-title">{{ row.selected_title }}</span>
                    <span v-else class="muted-text">{{ row.match_reason || '未匹配' }}</span>
                  </div>
                </div>
                <div class="item-side">
                  <StatusTag :status="row.match_status" />
                  <svg
                    class="item-chevron"
                    :class="{ open: isExpanded(row.id) }"
                    width="16"
                    height="16"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    stroke-width="2"
                  ><polyline points="6 9 12 15 18 9"/></svg>
                </div>
              </div>

              <div v-if="isExpanded(row.id)" class="item-edit-panel">
                <ScanItemEditor :row="row" />
              </div>

              <div class="item-card-actions">
                <button type="button" class="item-action-btn primary" @click="saveItem(scan.id, row.id, row)">
                  保存
                </button>
                <button
                  type="button"
                  class="item-action-btn success"
                  :class="{ disabled: !canCreateTask(row, scan.source) }"
                  :disabled="!canCreateTask(row, scan.source)"
                  @click="createSingleTask(scan.id, row)"
                >
                  入队
                </button>
                <button type="button" class="item-action-btn danger" @click="deleteItem(scan.id, row)">
                  删除
                </button>
              </div>
            </div>
          </div>
        </div>
      </el-card>
    </el-space>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import type { TableInstance } from 'element-plus'
import { useRoute, useRouter } from 'vue-router'

import PageHeaderCard from '@/components/PageHeaderCard.vue'
import ScanItemEditor from '@/components/ScanItemEditor.vue'
import StatusTag from '@/components/StatusTag.vue'
import { scanItemTaskError, useScanStore } from '@/stores/scans'
import { useTaskStore } from '@/stores/tasks'
import type { ScanItem, ScanSession } from '@/types/api'
import { formatSizeInMB } from '@/utils/format'
import { apiGet } from '@/utils/api'
import { safeReturnTo, scanLocation, taskQueueLocation } from '@/utils/navigation'

const router = useRouter()
const route = useRoute()
const focusedScanId = computed(() => typeof route.query.scan === 'string' ? route.query.scan : '')
const sourceReturn = computed(() => safeReturnTo(route.query.from, '/browse'))
const focusError = ref('')
const lastBatch = ref<{ scanId: string; created: number; failed: number }>()
let alive = true
const scanStore = useScanStore()
const taskStore = useTaskStore()

const validScans = computed(() => {
  return scanStore.scans.filter((s) => s.total_count > 0 && s.items && s.items.length > 0 && (!focusedScanId.value || s.id === focusedScanId.value))
})

const selectedItemIdsByScan = ref<Record<string, string[]>>({})
const lastClickedIndexByScan = ref<Record<string, number>>({})
const viewMode = ref<'table' | 'card'>(typeof window !== 'undefined' && window.innerWidth < 768 ? 'card' : 'table')
const expandedItemIds = ref<Set<string>>(new Set())
const tableRefs = ref<Record<string, TableInstance | null>>({})
const keepLocalByScan = ref<Record<string, boolean>>({})
let syncingSelection = false

watch(() => validScans.value.map((scan) => [scan.id, scan.items.map((row) => row.id)]), () => {
  const next: Record<string, string[]> = {}
  for (const scan of validScans.value) {
    const ids = new Set(scan.items.map((row) => row.id))
    next[scan.id] = (selectedItemIdsByScan.value[scan.id] ?? []).filter((id) => ids.has(id))
  }
  selectedItemIdsByScan.value = next
  lastClickedIndexByScan.value = {}
  restoreTableSelection()
}, { flush: 'post' })

function keepLocalFor(scanId: string) {
  return scanStore.scans.find((scan) => scan.id === scanId)?.source === 'bt' || Boolean(keepLocalByScan.value[scanId])
}

function setKeepLocal(scanId: string, value: boolean) {
  keepLocalByScan.value = { ...keepLocalByScan.value, [scanId]: value }
}

function syncViewMode() {
  if (typeof window === 'undefined') return
  const next = window.innerWidth < 768 ? 'card' : 'table'
  if (next !== viewMode.value) {
    viewMode.value = next
    if (next === 'table') {
      restoreTableSelection()
    }
  }
}

function setTableRef(scanId: string, el: unknown) {
  tableRefs.value[scanId] = (el as TableInstance | null) || null
}

function tableEl(scanId: string): HTMLElement | null {
  const table = tableRefs.value[scanId]
  if (!table) return null
  return ((table as unknown as { $el: HTMLElement }).$el as HTMLElement) || null
}

function syncTableSelection(scanId: string) {
  const table = tableRefs.value[scanId]
  if (!table) return
  const scan = validScans.value.find((s) => s.id === scanId)
  if (!scan) return
  const ids = new Set(selectedItemIdsByScan.value[scanId] ?? [])
  syncingSelection = true
  try {
    table.clearSelection()
    for (const row of scan.items) {
      if (ids.has(row.id)) table.toggleRowSelection(row, true)
    }
  } finally {
    syncingSelection = false
  }
}

function onSelectionChange(scanId: string, rows: ScanItem[]) {
  if (syncingSelection) return
  selectedItemIdsByScan.value = { ...selectedItemIdsByScan.value, [scanId]: rows.map((row) => row.id) }
}

function setSelection(scanId: string, ids: string[]) {
  selectedItemIdsByScan.value = { ...selectedItemIdsByScan.value, [scanId]: [...new Set(ids)] }
  syncTableSelection(scanId)
}

function restoreTableSelection() {
  nextTick(() => {
    for (const scan of validScans.value) {
      syncTableSelection(scan.id)
    }
  })
}

function onRowClick(scanId: string, row: ScanItem, event: MouseEvent) {
  if (scanStore.busy) return
  const target = event.target as HTMLElement
  if (target.closest('.el-checkbox, .el-table__expand-icon, button, a, input, textarea')) {
    return
  }
  const scan = validScans.value.find((s) => s.id === scanId)
  if (!scan) return

  const idx = scan.items.indexOf(row)
  if (idx < 0) return

  if (event.shiftKey && lastClickedIndexByScan.value[scanId] !== undefined) {
    // Shift+click: select the whole range from the last clicked row.
    const [from, to] = [lastClickedIndexByScan.value[scanId], idx].sort((a, b) => a - b)
    const ids = new Set(selectedItemIdsByScan.value[scanId] ?? [])
    for (let i = from; i <= to; i++) {
      ids.add(scan.items[i].id)
    }
    setSelection(scanId, [...ids])
  } else if (event.ctrlKey || event.metaKey) {
    // Ctrl+click: toggle this row.
    toggleItemSelect(scanId, row)
  }
  lastClickedIndexByScan.value = { ...lastClickedIndexByScan.value, [scanId]: idx }
}

// Ctrl+wheel: hold Ctrl and scroll — every row passing under the mouse cursor
// gets selected, for fast bulk selection of long lists.
function onCtrlWheel(event: WheelEvent) {
  if (scanStore.busy || !event.ctrlKey || viewMode.value !== 'table') return
  const hit = document.elementFromPoint(event.clientX, event.clientY)
  if (!hit) return
  const rowEl = (hit as HTMLElement).closest('tr.el-table__row') as HTMLElement | null
  if (!rowEl) return

  for (const scan of scanStore.scans) {
    const el = tableEl(scan.id)
    if (!el || !el.contains(rowEl)) continue
    const rows = Array.from(el.querySelectorAll('tr.el-table__row')) as HTMLElement[]
    const idx = rows.indexOf(rowEl)
    const row = scan.items[idx]
    if (row) {
      setSelection(scan.id, [...(selectedItemIdsByScan.value[scan.id] ?? []), row.id])
    }
    break
  }
}

function isItemSelected(scanId: string, itemId: string) {
  return (selectedItemIdsByScan.value[scanId] ?? []).includes(itemId)
}

function toggleItemSelect(scanId: string, row: ScanItem) {
  if (scanStore.busy) return
  const current = new Set(selectedItemIdsByScan.value[scanId] ?? [])
  if (current.has(row.id)) {
    current.delete(row.id)
  } else {
    current.add(row.id)
  }
  setSelection(scanId, [...current])
}

function isExpanded(itemId: string) {
  return expandedItemIds.value.has(itemId)
}

function toggleExpand(itemId: string) {
  const next = new Set(expandedItemIds.value)
  if (next.has(itemId)) {
    next.delete(itemId)
  } else {
    next.add(itemId)
  }
  expandedItemIds.value = next
}

function canCreateTask(row: ScanItem, scanSource: string) {
  return !scanStore.busy && !scanItemTaskError(row, scanSource)
}

async function refreshScans() {
  if (scanStore.busy) return
  if (validScans.value.length) {
    try {
      await ElMessageBox.confirm('刷新会丢弃未保存的编辑，是否继续？', '刷新扫描结果', { type: 'warning' })
    } catch { return }
  }
  try {
    await scanStore.fetchScans()
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '刷新失败')
  }
}

async function rescan(scan: ScanSession) {
  if (scanStore.busy) return
  if (scan.source === 'bt') {
    ElMessage.info('请在 BT 页选择种子与文件重新扫描；BT 文件始终保留')
    await router.push('/bt')
    return
  }
  try {
    const created = await scanStore.createScan(scan.path, scan.tmdb_id, scan.video_type, '', scan.source || '')
    if (created) {
      ElMessage.success(`重新扫描完成，${created.total_count} 个视频文件`)
      await router.push(scanLocation(created.id, sourceReturn.value))
    }
  } catch (e) { ElMessage.error(e instanceof Error ? e.message : '扫描失败') }
}

function selectEmptyMedia(scan: ScanSession) {
  if (scanStore.busy) return
  setSelection(scan.id, scan.items.filter((item) => item.has_media === false).map((item) => item.id))
}

async function saveItem(scanId: string, itemId: string, row: ScanItem) {
  if (scanStore.busy) return
  try {
    await scanStore.updateScanItem(scanId, itemId, {
      selected_item_type: row.selected_item_type,
      selected_item_id: row.selected_item_id,
      selected_title: row.selected_title,
      confirmed: row.confirmed,
    })
    ElMessage.success('扫描项已保存')
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '保存失败')
  }
}

async function deleteScan(scanId: string) {
  if (scanStore.busy) return
  try {
    await ElMessageBox.confirm(
      '确定要删除整个扫描结果吗？所有扫描项将被移除。此操作不可撤销。',
      '删除扫描',
      {
        confirmButtonText: '删除',
        cancelButtonText: '取消',
        type: 'warning',
      },
    )
  } catch {
    return
  }

  try {
    await scanStore.deleteScan(scanId)
    ElMessage.success('扫描已删除')
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '删除失败')
  }
}

async function deleteItem(scanId: string, row: ScanItem) {
  if (scanStore.busy) return
  try {
    await ElMessageBox.confirm(
      `确定要删除「${row.file_name}」吗？此操作不可撤销。`,
      '删除扫描项',
      {
        confirmButtonText: '删除',
        cancelButtonText: '取消',
        type: 'warning',
      },
    )
  } catch {
    return
  }

  try {
    const scan = await scanStore.deleteScanItem(scanId, row.id)
    ElMessage.success('已删除')
    handleScanEmptied(scanId, scan)
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '删除失败')
  }
}

async function deleteSelectedItems(scanId: string) {
  if (scanStore.busy) return
  const itemIds = [...(selectedItemIdsByScan.value[scanId] ?? [])]
  if (!itemIds.length) {
    ElMessage.warning('请先勾选要删除的扫描项')
    return
  }

  try {
    await ElMessageBox.confirm(
      `确定要删除选中的 ${itemIds.length} 个扫描项吗？此操作不可撤销。`,
      '批量删除扫描项',
      {
        confirmButtonText: '删除',
        cancelButtonText: '取消',
        type: 'warning',
      },
    )
  } catch {
    return
  }

  try {
    const scan = await scanStore.deleteScanItems(scanId, itemIds)
    setSelection(scanId, (selectedItemIdsByScan.value[scanId] ?? []).filter((id) => !itemIds.includes(id)))
    ElMessage.success(`已删除 ${itemIds.length} 个扫描项`)
    handleScanEmptied(scanId, scan)
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '删除失败')
  }
}

function handleScanEmptied(scanId: string, scan: ScanSession) {
  if (scan.total_count === 0) setSelection(scanId, [])
}

async function createSingleTask(scanId: string, row: ScanItem) {
  await enqueueItems(scanId, [row.id])
}

async function createTasks(scanId: string) {
  await enqueueItems(scanId, [...(selectedItemIdsByScan.value[scanId] ?? [])])
}

async function enqueueItems(scanId: string, itemIds: string[]) {
  if (scanStore.busy) return
  if (!itemIds.length) {
    ElMessage.warning('请先勾选要创建任务的扫描项')
    return
  }
  const names = new Map(scanStore.scans.find((scan) => scan.id === scanId)?.items.map((row) => [row.id, row.file_name]))
  try {
    const result = await scanStore.saveAndEnqueue(scanId, itemIds, taskStore.batchCreateTasks, keepLocalFor(scanId))
    lastBatch.value = { scanId, created: result.created.length, failed: result.failed.length }
    const createdIds = new Set(result.created.map((item) => item.item_id))
    setSelection(scanId, (selectedItemIdsByScan.value[scanId] ?? []).filter((id) => !createdIds.has(id)))

    if (result.failed.length) {
      await ElMessageBox.alert(
        `未成功项及其编辑、选择均已保留。\n${result.failed.map((item) => `${names.get(item.item_id) || item.item_id}: ${item.reason}`).join('\n')}`,
        `已入队 ${result.created.length} 项，${result.failed.length} 项未成功`,
        { confirmButtonText: '知道了', type: 'warning' },
      )
    } else if (result.created.length) {
      ElMessage.success(`已创建 ${result.created.length} 个任务`)
    }
    if (alive && !result.failed.length && result.created.length && !scanStore.scans.some(scan => scan.id === scanId)) {
      await router.push(taskQueueLocation({ scan: scanId }))
    }
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '创建任务失败，编辑与选择已保留')
  }
}

function showAllScans() {
  void router.replace({ path: '/scans', query: { from: sourceReturn.value } })
}

async function focusScan() {
  const id = focusedScanId.value
  focusError.value = ''
  if (!id || scanStore.scans.some(scan => scan.id === id)) return
  try {
    const scan = await apiGet<ScanSession>(`/api/scans/${encodeURIComponent(id)}`)
    if (alive && focusedScanId.value === id) scanStore.receiveScan(scan)
  } catch {
    if (alive && focusedScanId.value === id) focusError.value = '本次扫描已移除或已入队，可查看本批任务，或返回来源重新选择。'
  }
}
watch(focusedScanId, () => void focusScan())

onMounted(() => {
  syncViewMode()
  window.addEventListener('resize', syncViewMode)
  window.addEventListener('wheel', onCtrlWheel, { passive: true })
  if (focusedScanId.value) void focusScan()
  else if (!scanStore.scans.length) void refreshScans()
  restoreTableSelection()
})

onBeforeUnmount(() => {
  alive = false
  window.removeEventListener('resize', syncViewMode)
  window.removeEventListener('wheel', onCtrlWheel)
})
</script>

<style scoped>
.scan-results-page {
  width: 100%;
}

.scan-card { width: 100%; }
.scan-card.is-focused { border-color: var(--brand-border); }
.batch-result { display: flex; align-items: center; justify-content: space-between; gap: 12px; flex-wrap: wrap; padding: 14px 16px; border: 1px solid var(--brand-border); border-radius: 12px; background: var(--brand-soft); }
.page-toolbar code { overflow-wrap: anywhere; }

.scan-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  flex-wrap: wrap;
}

.scan-header strong {
  font-size: 15px;
  color: var(--text-main);
}

.scan-header p,
.muted-text {
  margin: 6px 0 0;
  color: var(--text-subtle);
  font-size: 13px;
}

.scan-actions {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-shrink: 0;
  flex-wrap: wrap;
}

.scan-actions .el-checkbox {
  --el-checkbox-height: 24px;
  margin-right: 0;
  white-space: nowrap;
  font-size: 13px;
}

.selection-text {
  color: var(--text-subtle);
  font-size: 13px;
  line-height: 24px;
}

.table-scroll {
  overflow-x: auto;
}

/* ---- Card View (Mobile) ---- */
.item-card-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.item-card {
  border: 1px solid var(--line-soft);
  border-radius: 12px;
  background: var(--bg-panel);
  overflow: hidden;
}

.item-card-main {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 12px;
  cursor: pointer;
  -webkit-tap-highlight-color: transparent;
}

.item-check { flex-shrink: 0; }

.item-thumb {
  width: 38px;
  height: 38px;
  display: grid;
  place-items: center;
  font-size: 20px;
  background: var(--bg-hover);
  border-radius: 10px;
  flex-shrink: 0;
}

.item-info {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 3px;
}

.item-name {
  font-size: 14px;
  font-weight: 600;
  color: var(--text-main);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  word-break: break-all;
}

.item-meta {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  font-size: 12px;
  color: var(--text-muted);
}

.item-target {
  font-size: 12px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.item-side {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 6px;
  flex-shrink: 0;
}

.item-chevron {
  color: var(--text-muted);
  transition: transform 0.2s ease;
}
.item-chevron.open {
  transform: rotate(180deg);
}

.item-edit-panel {
  padding: 4px 12px 12px;
  border-top: 1px dashed var(--line-soft);
  background: var(--bg-hover);
}
.item-edit-panel :deep(.expand-panel) {
  grid-template-columns: 1fr;
  padding: 8px 0;
}
.item-edit-panel :deep(.edit-grid) {
  grid-template-columns: 1fr;
}
.item-edit-panel :deep(.title-field) {
  grid-column: 1;
}

.item-card-actions {
  display: flex;
  border-top: 1px solid var(--line-soft);
}

.item-action-btn {
  flex: 1;
  padding: 10px 6px;
  border: none;
  background: transparent;
  font-size: 13px;
  font-weight: 600;
  font-family: inherit;
  cursor: pointer;
  transition: background 0.15s;
}
.item-action-btn:not(:last-child) { border-right: 1px solid var(--line-soft); }
.item-action-btn.primary { color: var(--brand); }
.item-action-btn.success { color: var(--el-color-success); }
.item-action-btn.danger { color: #ef4444; }
.item-action-btn:active { background: var(--bg-hover); }
.item-action-btn.disabled { opacity: 0.35; cursor: not-allowed; }

.parse-info {
  white-space: nowrap;
  font-size: 13px;
  font-variant-numeric: tabular-nums;
}

.target-title {
  font-size: 13px;
}

@media (max-width: 960px) {
  .scan-header {
    flex-direction: column;
    align-items: flex-start;
  }

  .scan-actions {
    width: 100%;
    flex-wrap: wrap;
    gap: 8px;
  }

  .scan-actions .el-button {
    font-size: 12px;
    padding: 5px 10px;
  }

  .selection-text {
    width: 100%;
    margin-bottom: 4px;
  }
}
</style>
