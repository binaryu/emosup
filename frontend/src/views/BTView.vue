<template>
  <div class="bt-view page-stack">
    <PageHeaderCard eyebrow="01 · 选择来源" title="BT 下载" subtitle="可见时每 3 秒同步 qB；完成后选择视频扫描转存。BT 文件强制保留，移除种子不会删除数据。">
      <el-button :loading="qbStore.loading" @click="load">刷新</el-button>
      <el-button type="primary" :disabled="adding" @click="addDialogVisible = true">添加链接</el-button>
    </PageHeaderCard>
    <el-alert v-if="!configured" title="请先在系统配置填写 qBittorrent WebUI 地址与账号" type="warning" :closable="false">
      <el-button link type="primary" @click="router.push('/config')">去配置</el-button>
    </el-alert>
    <el-alert v-if="configError || qbStore.loadError" :title="configError || `刷新失败，保留上次数据：${qbStore.loadError}`" type="error" :closable="false" show-icon />
    <div v-if="focusedHash" class="page-toolbar"><span>已定位关联种子 <code>{{ focusedHash.slice(0, 12) }}</code></span><el-button link type="primary" @click="router.replace('/bt')">查看全部种子</el-button></div>
    <el-card v-if="!isMobile" :body-style="{ padding: '0' }">
      <el-table :data="visibleTorrents" row-key="hash" stripe>
        <el-table-column type="expand">
          <template #default="{ row }">
            <div class="associations">
              <strong>关联任务</strong>
              <span v-if="!row.tasks?.length">暂无</span>
              <div v-for="task in row.tasks || []" :key="task.task_id">
                <router-link :to="taskDetailLocation(task.task_id, route.fullPath)">{{ task.file_name }} · {{ task.task_id }}</router-link>
                <StatusTag :status="task.status" />
                <span> · {{ Math.round(task.progress) }}%</span>
              </div>
              <strong>关联扫描</strong>
              <span v-if="!row.scan_ids?.length">暂无</span>
              <el-button v-for="id in row.scan_ids || []" :key="id" link type="primary" @click="openScan(id)">{{ id }}（扫描结果）</el-button>
            </div>
          </template>
        </el-table-column>
        <el-table-column prop="name" label="种子" min-width="240" show-overflow-tooltip />
        <el-table-column label="状态 / 进度" min-width="210">
          <template #default="{ row }">
            <span>{{ torrentStateLabel(row) }}</span>
            <el-tag v-if="isSeeding(row)" type="success" size="small">做种中</el-tag>
            <el-progress :percentage="Math.min(100, Math.max(0, Math.round(row.progress * 100)))" :stroke-width="6" />
            <small>任务大小 {{ formatBytes(row.size) }} · 累计下载 {{ formatBytes(row.downloaded) }}</small>
          </template>
        </el-table-column>
        <el-table-column label="速度 / 分享率" min-width="170">
          <template #default="{ row }">
            <div>↓ {{ formatBytes(row.dlspeed) }}/s</div>
            <div>↑ {{ formatBytes(row.upspeed) }}/s · {{ row.ratio.toFixed(2) }}</div>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="280" fixed="right">
          <template #default="{ row }">
            <el-button link type="primary" :disabled="filesBusy || scanning" @click="showFiles(row)">文件 / 转存</el-button>
            <el-button link :loading="controlBusy === row.hash" :disabled="!!controlBusy" @click="togglePause(row)">{{ isPaused(row) ? '继续' : '暂停' }}</el-button>
            <el-button link :disabled="pathBusy" @click="checkPath(row)">路径</el-button>
            <el-button link type="danger" :disabled="!!removing" @click="removeTorrent(row)">移除</el-button>
          </template>
        </el-table-column>
      </el-table>
    </el-card>
    <div v-else class="bt-cards">
      <el-empty v-if="!visibleTorrents.length" :description="focusedHash ? '关联种子已移除或不可用，可查看全部种子' : '暂无种子，请先添加链接'" />
      <article v-for="row in visibleTorrents" :key="row.hash" class="bt-card">
        <strong class="bt-card-title">{{ row.name }}</strong>
        <div class="bt-card-meta"><span>{{ torrentStateLabel(row) }}</span><span>{{ formatBytes(row.size) }} · 分享率 {{ row.ratio.toFixed(2) }}</span></div>
        <el-progress :percentage="Math.min(100, Math.max(0, Math.round(row.progress * 100)))" :stroke-width="6" />
        <div class="bt-card-meta"><span>下载 {{ formatBytes(row.dlspeed) }}/s</span><span>上传 {{ formatBytes(row.upspeed) }}/s</span></div>
        <div class="bt-card-actions">
          <el-button type="primary" plain :disabled="filesBusy || scanning" @click="showFiles(row)">文件 / 转存</el-button>
          <el-button :disabled="!!controlBusy" @click="togglePause(row)">{{ isPaused(row) ? '继续' : '暂停' }}</el-button>
          <el-button :disabled="pathBusy" @click="checkPath(row)">路径</el-button>
          <el-button type="danger" plain :disabled="!!removing" @click="removeTorrent(row)">移除</el-button>
        </div>
        <details v-if="row.tasks?.length || row.scan_ids?.length" class="bt-links">
          <summary>关联转存与扫描</summary>
          <div v-for="task in row.tasks || []" :key="task.task_id"><router-link class="page-link" :to="taskDetailLocation(task.task_id, route.fullPath)">{{ task.file_name }}</router-link><StatusTag :status="task.status" /></div>
          <el-button v-for="id in row.scan_ids || []" :key="id" link type="primary" @click="openScan(id)">查看扫描 {{ id }}</el-button>
        </details>
      </article>
    </div>

    <el-dialog v-model="addDialogVisible" title="添加磁力链接 / torrent 直链" width="min(560px, 92vw)" :close-on-click-modal="!adding" :close-on-press-escape="!adding" :show-close="!adding">
      <el-input v-model="addUrlsText" type="textarea" :rows="6" :disabled="adding" placeholder="每行一个链接" />
      <p>仅提交给 qB，不代表已开始下载。保存路径留空时使用 qB 默认目录。</p>
      <el-alert v-if="addNotice" :title="addNotice" type="warning" :closable="false" />
      <template #footer>
        <el-button :disabled="adding" @click="addDialogVisible = false">关闭</el-button>
        <el-button v-if="addUncertain" @click="addUncertain = false; addUrlsText = ''; addNotice = ''">已核对，清空后重新填写</el-button>
        <el-button type="primary" :loading="adding" :disabled="addUncertain" @click="addTorrents">提交</el-button>
      </template>
    </el-dialog>

    <el-dialog v-model="filesDialogVisible" :title="`文件 / 扫描转存 · ${activeTorrent?.name || ''}`" width="min(840px, 94vw)" :close-on-click-modal="!scanning" :close-on-press-escape="!scanning" :show-close="!scanning" @close="closeFiles">
      <el-alert v-if="fileError" :title="fileError" type="error" :closable="false" />
      <el-button :disabled="scanning || !filesList.some(selectable)" @click="selectedFiles = filesList.filter(selectable)">选择全部可转存视频</el-button>
      <el-table v-if="!isMobile" ref="fileTableRef" v-loading="filesBusy" :data="filesList" row-key="index" max-height="360" @select="(rows: QBittorrentFile[]) => selectedFiles = rows" @select-all="(rows: QBittorrentFile[]) => selectedFiles = rows">
        <el-table-column type="selection" :selectable="selectable" width="45" />
        <el-table-column prop="name" label="文件名" min-width="240" show-overflow-tooltip />
        <el-table-column label="大小" width="110"><template #default="{ row }">{{ formatBytes(row.size) }}</template></el-table-column>
        <el-table-column label="状态" width="150"><template #default="{ row }">{{ fileStateLabel(row) }} · {{ Math.round(row.progress * 100) }}%</template></el-table-column>
      </el-table>
      <div v-else v-loading="filesBusy" class="bt-file-cards">
        <div v-for="file in filesList" :key="file.index" class="bt-file-card">
          <el-checkbox :model-value="selectedFiles.some(row => row.index === file.index)" :disabled="!selectable(file)" :aria-label="`选择种子文件 ${file.name}`" @change="toggleFile(file)" />
          <span><strong>{{ file.name }}</strong><small>{{ formatBytes(file.size) }} · {{ fileStateLabel(file) }} · {{ Math.round(file.progress * 100) }}%</small></span>
        </div>
      </div>
      <p>仅可选择已完成且未跳过的视频；整个种子未完成时不可扫描。已选 {{ selectedFiles.length }} 项；转存后强制保留本地文件。</p>
      <el-form label-position="top" :disabled="scanning">
        <TMDBPicker v-model:id="tmdbId" v-model:type="videoType" :active="filesDialogVisible" :disabled="scanning" />
      </el-form>
      <template #footer>
        <el-button :disabled="scanning" @click="filesDialogVisible = false">关闭</el-button>
        <el-button type="primary" :loading="scanning" :disabled="filesBusy || !selectedFiles.length || !torrentComplete || scanUncertain || !positiveTMDBId(tmdbId) || !videoType" @click="scanTorrent">扫描选中文件</el-button>
      </template>
    </el-dialog>
    <el-dialog v-model="pathVisible" title="路径检查" width="min(620px, 92vw)" @close="closePath">
      <div v-loading="pathBusy">
        <el-alert v-if="pathError" :title="pathError" type="error" :closable="false" />
        <p class="path">qB 远端：{{ pathResult?.remote_path || '—' }}</p>
        <p class="path">本机可见：{{ pathResult?.local_path || '—' }}</p>
        <p>映射不会自动挂载文件；本机路径须在本地媒体根目录内。</p>
      </div>
    </el-dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import type { TableInstance } from 'element-plus'
import { ElMessage, ElMessageBox } from 'element-plus'
import { useRoute, useRouter } from 'vue-router'
import TMDBPicker from '@/components/TMDBPicker.vue'
import { positiveTMDBId, type TMDBType } from '@/utils/tmdb'
import { scanLocation, taskDetailLocation } from '@/utils/navigation'
import PageHeaderCard from '@/components/PageHeaderCard.vue'
import StatusTag from '@/components/StatusTag.vue'
import { useScanStore } from '@/stores/scans'
import { apiGet } from '@/utils/api'
import { useConfigStore } from '@/stores/config'
import { useQBittorrentStore } from '@/stores/qbittorrent'
import type { QBittorrentFile, QBittorrentTorrent, ScanSession } from '@/types/api'
import { formatBytes } from '@/utils/format'
import { canScanTorrent, canSelectFile, fileStateLabel, isPaused, isSeeding, torrentStateLabel } from '@/utils/qbittorrent'

const router = useRouter()
const route = useRoute()
const configStore = useConfigStore()
const qbStore = useQBittorrentStore()
const scanStore = useScanStore()
const focusedHash = computed(() => typeof route.query.hash === 'string' ? route.query.hash.toLowerCase() : '')
const visibleTorrents = computed(() => qbStore.torrents.filter(row => !focusedHash.value || row.hash.toLowerCase() === focusedHash.value))
const isMobile = ref(window.innerWidth < 768)
const fileTableRef = ref<TableInstance>()
const configured = computed(() => Boolean(configStore.config.qbittorrent.base_url))
const configError = ref('')
const addDialogVisible = ref(false)
const addUrlsText = ref('')
const adding = ref(false)
const addNotice = ref('')
const addUncertain = ref(false)
const controlBusy = ref('')
const removing = ref('')
const filesDialogVisible = ref(false)
const filesBusy = ref(false)
const fileError = ref('')
const filesList = ref<QBittorrentFile[]>([])
const selectedFiles = ref<QBittorrentFile[]>([])
const activeTorrent = ref<QBittorrentTorrent>()
const tmdbId = ref(typeof route.query.tmdb === 'string' ? route.query.tmdb : '')
const videoType = ref<TMDBType>(route.query.type === 'movie' ? 'movie' : 'tv')
const scanning = ref(false)
const scanUncertain = ref(false)
const pathVisible = ref(false)
const pathBusy = ref(false)
const pathError = ref('')
const pathResult = ref<{ remote_path: string; local_path: string }>()
const torrentComplete = computed(() => {
  const row = qbStore.torrents.find(row => row.hash === activeTorrent.value?.hash)
  return !!row && canScanTorrent(row)
})
let alive = true
let fileVersion = 0
let pathVersion = 0
let timer: ReturnType<typeof setInterval> | undefined
const message = (error: unknown) => error instanceof Error ? error.message : '请求失败'
const selectable = (file: QBittorrentFile) => !scanning.value && torrentComplete.value && canSelectFile(file)
function resize() { isMobile.value = window.innerWidth < 768 }
function toggleFile(file: QBittorrentFile) {
  if (!selectable(file)) return
  selectedFiles.value = selectedFiles.value.some(row => row.index === file.index) ? selectedFiles.value.filter(row => row.index !== file.index) : [...selectedFiles.value, file]
}
watch([filesList, selectedFiles, isMobile], () => {
  void nextTick(() => { for (const row of filesList.value) fileTableRef.value?.toggleRowSelection(row, selectedFiles.value.some(file => file.index === row.index)) })
})
watch(focusedHash, hash => { if (activeTorrent.value && activeTorrent.value.hash.toLowerCase() !== hash) filesDialogVisible.value = false })
async function load() {
  if (!alive || document.hidden || !configured.value) return
  try { await qbStore.fetchTorrents() } catch { /* persistent store alert */ }
}
function visibilityChanged() {
  if (timer) clearInterval(timer)
  timer = undefined
  if (document.hidden || !alive) { qbStore.invalidate(); return }
  void load()
  timer = setInterval(() => void load(), 3000)
}
async function addTorrents() {
  if (adding.value || addUncertain.value) return
  const urls = addUrlsText.value.split('\n').map(s => s.trim()).filter(Boolean)
  if (!urls.length) { ElMessage.warning('请输入链接'); return }
  adding.value = true
  try {
    const result = await qbStore.addTorrents(urls)
    addNotice.value = `已提交 ${result.submitted}/${urls.length} 条，仅表示提交；请刷新核对，勿重复提交。`
    ElMessage.info(addNotice.value)
    addUrlsText.value = ''
  } catch (error) {
    addUncertain.value = true
    addNotice.value = `提交未确认，可能部分或全部已接收：${message(error)}。请关闭对话框，刷新核对后再处理未提交项，不会自动重提。`
  } finally { adding.value = false }
  await load()
}
async function showFiles(row: QBittorrentTorrent) {
  if (filesBusy.value || scanning.value) return
  const version = ++fileVersion
  const sameHash = focusedHash.value === row.hash.toLowerCase()
  if (!sameHash) { tmdbId.value = ''; videoType.value = 'tv' }
  activeTorrent.value = row
  void router.replace({ path: '/bt', query: { ...(sameHash ? route.query : {}), hash: row.hash } })
  filesList.value = []
  selectedFiles.value = []
  fileError.value = ''
  scanUncertain.value = false
  filesDialogVisible.value = true
  filesBusy.value = true
  try {
    const files = await qbStore.fetchFiles(row.hash)
    if (alive && filesDialogVisible.value && version === fileVersion) {
      filesList.value = files
      const requested = new Set(typeof route.query.files === 'string' ? route.query.files.split(',').map(Number) : [])
      selectedFiles.value = files.filter(file => requested.has(file.index) && selectable(file))
    }
  } catch (error) {
    if (alive && version === fileVersion) fileError.value = message(error)
  } finally { if (version === fileVersion) filesBusy.value = false }
}
function closeFiles() {
  fileVersion++
  filesBusy.value = false
  filesList.value = []
  activeTorrent.value = undefined
  selectedFiles.value = []
}
async function scanTorrent() {
  if (scanning.value || scanUncertain.value || !activeTorrent.value || !torrentComplete.value) return
  const id = positiveTMDBId(tmdbId.value)
  if (!id) { ElMessage.warning('TMDB ID 必须为正整数'); return }
  if (videoType.value !== 'tv' && videoType.value !== 'movie') { ElMessage.warning('请选择视频类型'); return }
  const indices = selectedFiles.value.filter(canSelectFile).map(file => file.index)
  const from = `/bt?${new URLSearchParams({ hash: activeTorrent.value.hash, tmdb: String(id), type: videoType.value, files: indices.join(',') })}`
  if (!indices.length) { ElMessage.warning('请选择已完成的视频'); return }
  scanning.value = true
  try {
    const scan = await qbStore.scanTorrent(activeTorrent.value.hash, id, videoType.value, indices)
    if (!alive) return
    filesDialogVisible.value = false
    ElMessage.success(`扫描完成：${scan.total_count} 个视频文件`)
    await router.push(scanLocation(scan.id, from))
  } catch (error) {
    scanUncertain.value = true
    fileError.value = `扫描未确认：${message(error)}。请先检查关联扫描，避免重复发起。`
  } finally { scanning.value = false }
}
async function togglePause(row: QBittorrentTorrent) {
  if (controlBusy.value) return
  controlBusy.value = row.hash
  try {
    if (isPaused(row)) await qbStore.resume([row.hash])
    else await qbStore.pause([row.hash])
    ElMessage.success('指令已提交，以刷新后的状态为准')
  } catch (error) { ElMessage.warning(`操作未确认：${message(error)}，请刷新核对`) }
  finally { controlBusy.value = '' }
  await load()
}
async function removeTorrent(row: QBittorrentTorrent) {
  if (removing.value) return
  removing.value = row.hash
  try {
    try { await ElMessageBox.confirm(`仅移除「${row.name}」的种子并停止做种，不删除数据文件，也不取消已有转存任务。`, '移除种子', { confirmButtonText: '仅移除种子', cancelButtonText: '取消', type: 'warning' }) }
    catch { return }
    try { await qbStore.remove([row.hash]); ElMessage.success('移除指令已提交，数据文件保留') }
    catch (error) { ElMessage.warning(`移除未确认：${message(error)}，请刷新核对`) }
    await load()
  } finally { removing.value = '' }
}
async function openScan(id: string) {
  const from = route.fullPath
  try {
    if (!scanStore.scans.some(scan => scan.id === id)) scanStore.receiveScan(await apiGet<ScanSession>(`/api/scans/${encodeURIComponent(id)}`))
    if (alive) await router.push(scanLocation(id, from))
  } catch (error) { if (alive) ElMessage.error(message(error)) }
}
function closePath() { ++pathVersion; pathBusy.value = false }
async function checkPath(row: QBittorrentTorrent) {
  if (pathBusy.value) return
  const version = ++pathVersion
  pathVisible.value = true
  pathBusy.value = true
  pathError.value = ''
  pathResult.value = undefined
  try { const result = await qbStore.checkPath(row.hash); if (alive && version === pathVersion) pathResult.value = result }
  catch (error) { if (alive && version === pathVersion) pathError.value = message(error) }
  finally { if (version === pathVersion) pathBusy.value = false }
}
onMounted(async () => {
  window.addEventListener('resize', resize)
  document.addEventListener('visibilitychange', visibilityChanged)
  try { await configStore.fetchConfig() }
  catch (error) { if (alive) configError.value = `配置加载失败：${message(error)}` }
  if (alive) visibilityChanged()
})
onBeforeUnmount(() => {
  alive = false
  fileVersion++
  pathVersion++
  window.removeEventListener('resize', resize)
  if (timer) clearInterval(timer)
  document.removeEventListener('visibilitychange', visibilityChanged)
  qbStore.invalidate()
})
</script>

<style scoped>
.bt-view { display: flex; flex-direction: column; gap: 16px; }
.associations { display: flex; flex-direction: column; gap: 8px; padding: 16px 32px; }
.path { overflow-wrap: anywhere; }
.bt-cards { display: grid; gap: 12px; }
.bt-card { display: grid; gap: 12px; padding: 14px; border: 1px solid var(--line-soft); border-radius: 12px; background: var(--bg-panel); }
.bt-card-title { font-size: 14px; overflow-wrap: anywhere; }
.bt-card-meta { display: flex; justify-content: space-between; gap: 8px; flex-wrap: wrap; font-size: 12px; color: var(--text-subtle); }
.bt-card-actions { display: flex; flex-wrap: wrap; gap: 8px; }
.bt-card-actions :deep(.el-button) { margin-left: 0; min-height: 36px; }
.bt-links { border-top: 1px solid var(--line-soft); padding-top: 10px; font-size: 12px; }
.bt-links summary { cursor: pointer; color: var(--brand); }
.bt-links > div { display: flex; gap: 8px; align-items: center; flex-wrap: wrap; margin-top: 8px; }
.bt-file-cards { display: grid; gap: 8px; max-height: 320px; overflow-y: auto; margin-top: 12px; }
.bt-file-card { display: flex; align-items: flex-start; gap: 10px; border: 1px solid var(--line-soft); border-radius: 8px; padding: 10px; }
.bt-file-card > span { min-width: 0; }
.bt-file-card strong, .bt-file-card small { display: block; overflow-wrap: anywhere; }
.bt-file-card strong { font-size: 13px; }
.bt-file-card small { font-size: 11px; margin-top: 4px; }
p, small { color: var(--text-subtle); }
</style>
