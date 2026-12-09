<template>
  <div class="config-view">
    <PageHeaderCard title="系统配置" subtitle="管理外部服务集成与核心任务调度参数。修改后点击保存生效。">
      <el-button type="primary" :loading="configStore.loading" @click="configStore.saveConfig()">
        保存所有配置
      </el-button>
    </PageHeaderCard>

    <div class="cards-grid">
      
      <!-- 服务监听 -->
      <el-card class="setting-card">
        <template #header>
          <div class="card-title">
            <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect x="2" y="2" width="20" height="8" rx="2" ry="2"></rect><rect x="2" y="14" width="20" height="8" rx="2" ry="2"></rect><line x1="6" y1="6" x2="6.01" y2="6"></line><line x1="6" y1="18" x2="6.01" y2="18"></line></svg>
            基础服务
          </div>
        </template>
        <el-form label-position="top" class="compact-form">
          <el-row :gutter="12">
            <el-col :span="14">
              <el-form-item label="监听地址">
                <el-input v-model="configStore.config.server.host" placeholder="0.0.0.0" />
              </el-form-item>
            </el-col>
            <el-col :span="10">
              <el-form-item label="端口">
                <el-input-number v-model="configStore.config.server.port" :min="1" :max="65535" class="full-width" :controls="false" />
              </el-form-item>
            </el-col>
          </el-row>
          <el-form-item label="网页标题">
            <el-input v-model="configStore.config.server.web_title" placeholder="Emos Upload Panel" clearable />
            <p class="field-hint">显示在浏览器标签页与侧边栏顶部的标题，留空恢复默认。</p>
          </el-form-item>
        </el-form>
      </el-card>

      <!-- 本地媒体目录 -->
      <el-card class="setting-card">
        <template #header>
          <div class="card-title">
            <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z"></path></svg>
            本地媒体
          </div>
        </template>
        <el-form label-position="top" class="compact-form">
          <el-form-item label="浏览根目录">
            <el-input
              v-model="configStore.config.local.root"
              placeholder="留空则使用下载目录；例如 /home/user/videos 或 /mnt/media"
              clearable
            />
          </el-form-item>
          <el-form-item label="下载缓存目录">
            <el-input
              v-model="configStore.config.download.dir"
              placeholder="OpenList 任务下载到此目录"
            />
          </el-form-item>
          <p class="field-hint">
            「本地媒体」扫描使用浏览根目录（须为已存在的绝对路径）。二进制部署可设为任意本机路径，如 <code>/home/user/downloads</code>。
            环境变量 <code>EMOSUP_LOCAL_ROOT</code> 优先级更高（Docker 常用）。
            上传后是否保留本地文件在「扫描结果」页创建任务时按需选择。
          </p>
        </el-form>
      </el-card>

      <!-- 登录认证 -->
      <el-card class="setting-card">
        <template #header>
          <div class="card-title">
            <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><rect x="3" y="11" width="18" height="11" rx="2" ry="2"></rect><path d="M7 11V7a5 5 0 0 1 10 0v4"></path></svg>
            登录认证
          </div>
        </template>
        <el-form label-position="top" class="compact-form">
          <el-form-item label="用户名">
            <el-input v-model="configStore.config.auth.username" placeholder="admin" />
          </el-form-item>
          <el-form-item label="新密码">
            <el-input
              v-model="configStore.config.auth.password"
              type="password"
              show-password
              placeholder="留空则不修改"
            />
          </el-form-item>
          <el-form-item label="Token 有效期 (小时)">
            <el-input-number
              v-model="configStore.config.auth.token_ttl_hours"
              :min="1"
              :max="8760"
              class="full-width"
              :controls="false"
            />
          </el-form-item>
          <p class="field-hint">密码以 bcrypt 哈希存储；JWT 密钥由服务端自动生成，不会返回给前端。</p>
        </el-form>
      </el-card>

      <!-- Emos 后端 -->
      <el-card class="setting-card">
        <template #header>
          <div class="card-title">
            <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><ellipse cx="12" cy="5" rx="9" ry="3"></ellipse><path d="M21 12c0 1.66-4 3-9 3s-9-1.34-9-3"></path><path d="M3 5v14c0 1.66 4 3 9 3s9-1.34 9-3V5"></path></svg>
            Emos 后端
          </div>
        </template>
        <el-form label-position="top" class="compact-form">
          <el-form-item label="接口地址">
            <el-input v-model="configStore.config.emos.base_url" placeholder="https://emos.best" />
          </el-form-item>
          <el-row :gutter="12">
            <el-col :span="14">
              <el-form-item label="Token">
                <el-input v-model="configStore.config.emos.token" type="password" show-password />
              </el-form-item>
            </el-col>
            <el-col :span="10">
              <el-form-item label="存储位置">
                <el-select v-model="configStore.config.emos.storage" class="full-width">
                  <el-option label="默认" value="default" />
                  <el-option label="国际" value="global" />
                  <el-option label="国内" value="internal" />
                  <el-option label="Zn存档服R2" value="zn_r2_upload" />
                  <el-option label="Google Drive" value="google_drive" />
                </el-select>
              </el-form-item>
            </el-col>
          </el-row>
        </el-form>
      </el-card>

      <!-- qBittorrent -->
      <el-card class="setting-card">
        <template #header>
          <div class="card-title">
            <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"></path><polyline points="7 10 12 15 17 10"></polyline><line x1="12" y1="15" x2="12" y2="3"></line></svg>
            qBittorrent
          </div>
        </template>
        <el-form label-position="top" class="compact-form">
          <el-form-item label="WebUI 地址">
            <el-input v-model="configStore.config.qbittorrent.base_url" placeholder="http://127.0.0.1:8080" />
          </el-form-item>
          <el-row :gutter="12">
            <el-col :span="12">
              <el-form-item label="用户名">
                <el-input v-model="configStore.config.qbittorrent.username" placeholder="admin" />
              </el-form-item>
            </el-col>
            <el-col :span="12">
              <el-form-item label="密码">
                <el-input v-model="configStore.config.qbittorrent.password" type="password" show-password />
              </el-form-item>
            </el-col>
          </el-row>
          <el-form-item label="qB 远端保存路径">
            <el-input v-model="configStore.config.qbittorrent.save_path" placeholder="留空使用 qBittorrent 默认保存路径" />
          </el-form-item>
          <el-form-item label="远端路径前缀（可选）">
            <el-input v-model="configStore.config.qbittorrent.remote_root" placeholder="例如 /downloads" />
          </el-form-item>
          <el-form-item label="本机可见目录（与远端前缀成对填写）">
            <el-input v-model="configStore.config.qbittorrent.local_root" placeholder="例如 /media/BT，须位于本地媒体根目录下" />
          </el-form-item>
          <el-form-item>
            <el-button type="primary" plain :loading="testingQB" @click="testQBittorrent">测试连接</el-button>
          </el-form-item>
          <p class="field-hint">
            保存路径仅影响 qB 远端下载位置；路径映射将远端前缀替换为本机可见目录，不会挂载或复制文件。映射可留空，扫描路径仍须位于本地媒体根目录内。BT 转存强制保留本地文件以继续做种。请先保存配置再测试连接，并在 BT 页检查路径。
          </p>
        </el-form>
      </el-card>

      <!-- OpenList 挂载 -->
      <el-card class="setting-card">
        <template #header>
          <div class="card-title">
            <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z"></path></svg>
            OpenList 挂载
          </div>
        </template>
        <el-form label-position="top" class="compact-form">
          <el-form-item label="接口地址">
            <el-input v-model="configStore.config.openlist.base_url" placeholder="http://..." />
          </el-form-item>
          <el-row :gutter="12">
            <el-col :span="12">
              <el-form-item label="用户名">
                <el-input v-model="configStore.config.openlist.username" />
              </el-form-item>
            </el-col>
            <el-col :span="12">
              <el-form-item label="密码">
                <el-input v-model="configStore.config.openlist.password" type="password" show-password />
              </el-form-item>
            </el-col>
          </el-row>
          <el-form-item label="独立 Token (覆盖账密)">
            <el-input v-model="configStore.config.openlist.token" placeholder="可选填" />
          </el-form-item>
        </el-form>
      </el-card>

      <!-- 任务调度 (Worker) -->
      <el-card class="setting-card worker-card">
        <template #header>
          <div class="card-title">
            <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><circle cx="12" cy="12" r="3"></circle><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 0 1 0 2.83 2 2 0 0 1-2.83 0l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-2 2 2 2 0 0 1-2-2v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 0 1-2.83 0 2 2 0 0 1 0-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1-2-2 2 2 0 0 1 2-2h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 0 1 0-2.83 2 2 0 0 1 2.83 0l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 2-2 2 2 0 0 1 2 2v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 0 1 2.83 0 2 2 0 0 1 0 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 0 1 2 2 2 2 0 0 1-2 2h-.09a1.65 1.65 0 0 0-1.51 1z"></path></svg>
            Worker 调度参数
          </div>
        </template>
        <el-form label-position="top" class="compact-form">
          <div class="metrics-grid">
            <el-form-item label="轮询间隔(s)">
              <el-input-number v-model="configStore.config.worker.poll_interval_seconds" :min="1" :max="60" class="full-width" :controls="false" />
            </el-form-item>
            <el-form-item label="最大并发">
              <el-input-number v-model="configStore.config.worker.max_concurrency" :min="1" :max="20" class="full-width" :controls="false" />
            </el-form-item>
            <el-form-item label="自动调优">
              <el-switch
                v-model="configStore.config.worker.auto_tune"
                inline-prompt
                active-text="开"
                inactive-text="关"
              />
            </el-form-item>
            <el-form-item label="下载线程">
              <el-input-number v-model="configStore.config.worker.download_threads" :min="1" :max="16" class="full-width" :controls="false" />
            </el-form-item>
            <el-form-item label="分片(MB)">
              <el-input-number v-model="configStore.config.worker.upload_chunk_size_mb" :min="1" :max="512" class="full-width" :controls="false" />
            </el-form-item>
            <el-form-item label="分片并发">
              <el-input-number v-model="configStore.config.worker.upload_part_concurrency" :min="1" :max="10" class="full-width" :controls="false" />
            </el-form-item>
            <el-form-item label="重试间隔(s)">
              <el-input-number v-model="configStore.config.worker.save_retry_interval_seconds" :min="5" class="full-width" :controls="false" />
            </el-form-item>
            <el-form-item label="最大重试">
              <el-input-number v-model="configStore.config.worker.save_retry_max_attempts" :min="1" :max="20" class="full-width" :controls="false" />
            </el-form-item>
            <el-form-item label="TMDB API Key" class="full-span">
              <el-input v-model="configStore.config.worker.tmdb_api_key" placeholder="api.themoviedb.org 申请" />
            </el-form-item>
            <el-form-item label="代理下载目录名" class="full-span">
              <el-input v-model="configStore.config.worker.proxy_backends" placeholder="quark,夸克,115" />
            </el-form-item>
          </div>
          <p class="field-hint">
            自动调优：根据实测带宽自动提高并行任务数 / 下载线程 / 上传分片与分片并发（只增不减，不会低于上方设置值）；实际开启的下载数会按剩余磁盘空间与任务实际大小收紧，不会把磁盘占满。
            支持文件版本校验的源站可分段下载，实际速度取决于源站和带宽。分片并发仅用于 multipart 上传。
            代理下载目录名：逗号分隔的根目录名，匹配到的走本地代理下载（用于夸克等 302 不兼容的网盘）。
          </p>
        </el-form>
      </el-card>

      <!-- 关于与升级 -->
      <el-card class="setting-card about-card">
        <template #header>
          <div class="card-title">
            <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><polygon points="12 2 15.09 8.26 22 9.27 17 14.14 18.18 21.02 12 17.77 5.82 21.02 7 14.14 2 9.27 8.91 8.26 12 2"></polygon></svg>
            关于与升级
          </div>
        </template>

        <div class="about-body">
          <div class="about-row">
            <span class="about-label">当前版本</span>
            <span class="about-value font-mono">{{ currentVersion || '…' }}</span>
            <el-tag v-if="upgradeCheck && upgradeCheck.has_update" type="danger" size="small" effect="plain">有更新</el-tag>
            <el-tag v-else-if="upgradeCheck" type="success" size="small" effect="plain">已是最新</el-tag>
          </div>
          <div class="about-row">
            <span class="about-label">最新版本</span>
            <span class="about-value font-mono">{{ upgradeCheck?.latest || '—' }}</span>
            <span v-if="upgradeCheck?.published_at" class="about-date">{{ formatDate(upgradeCheck.published_at) }}</span>
          </div>

          <div v-if="upgradeLoading" class="about-progress">
            <el-progress :percentage="upgradeProgress" :stroke-width="8" :show-text="true" :status="upgradeError ? 'exception' : undefined" />
            <div class="about-progress-text">{{ upgradeStatusText }}</div>
          </div>

          <div v-if="upgradeCheck?.body" class="about-changelog">
            <div class="about-changelog-title">更新内容</div>
            <div class="about-changelog-body">{{ upgradeCheck.body }}</div>
          </div>

          <div class="about-actions">
            <el-button :loading="checking" @click="checkUpgrade">检查更新</el-button>
            <el-button
              type="primary"
              :disabled="!upgradeCheck?.has_update || upgrading"
              :loading="upgrading"
              @click="runUpgrade"
            >
              立即升级
            </el-button>
            <span v-if="upgradeError" class="about-error">{{ upgradeError }}</span>
          </div>
        </div>
      </el-card>

      <!-- 运行日志 -->
      <el-card class="setting-card about-card">
        <template #header>
          <div class="card-title">
            <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><line x1="8" y1="6" x2="21" y2="6"></line><line x1="8" y1="12" x2="21" y2="12"></line><line x1="8" y1="18" x2="21" y2="18"></line><line x1="3" y1="6" x2="3.01" y2="6"></line><line x1="3" y1="12" x2="3.01" y2="12"></line><line x1="3" y1="18" x2="3.01" y2="18"></line></svg>
            运行日志
          </div>
        </template>

        <div class="log-toolbar">
          <el-radio-group v-model="logKind" size="small" @change="loadLogs">
            <el-radio-button value="service">服务日志</el-radio-button>
            <el-radio-button value="upgrade">升级日志</el-radio-button>
          </el-radio-group>
          <el-select v-model="logLines" size="small" style="width: 110px" @change="loadLogs">
            <el-option label="100 行" :value="100" />
            <el-option label="300 行" :value="300" />
            <el-option label="1000 行" :value="1000" />
          </el-select>
          <el-button size="small" :loading="logLoading" @click="loadLogs">刷新</el-button>
          <span v-if="logSource" class="log-source">{{ logSource }}</span>
        </div>

        <div v-if="logError" class="log-error">{{ logError }}</div>
        <pre v-else class="log-viewer">{{ logContent || '暂无日志' }}</pre>
      </el-card>

    </div>
  </div>
</template>

<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import PageHeaderCard from '@/components/PageHeaderCard.vue'
import { useConfigStore } from '@/stores/config'
import { useQBittorrentStore } from '@/stores/qbittorrent'
import type { UpgradeCheck } from '@/types/api'
import { apiFetch } from '@/utils/api'

const configStore = useConfigStore()
const qbStore = useQBittorrentStore()

const testingQB = ref(false)

async function testQBittorrent() {
  testingQB.value = true
  try {
    await qbStore.testConnection()
    ElMessage.success('qBittorrent 连接成功')
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '连接失败')
  } finally {
    testingQB.value = false
  }
}

const currentVersion = ref('')
const upgradeCheck = ref<UpgradeCheck | null>(null)
const checking = ref(false)
const upgrading = ref(false)
const upgradeError = ref('')
const upgradeLoading = ref(false)
const upgradeProgress = ref(0)
const upgradeStatusText = ref('')
const logKind = ref<'service' | 'upgrade'>('service')
const logLines = ref(300)
const logContent = ref('')
const logSource = ref('')
const logError = ref('')
const logLoading = ref(false)
let upgradeTimer: number | undefined
let disposed = false

async function loadLogs() {
  logLoading.value = true
  logError.value = ''
  try {
    const resp = await apiFetch(`/api/system/logs?kind=${logKind.value}&lines=${logLines.value}`)
    const data = await resp.json()
    if (!data.success) {
      logError.value = data.message || '读取日志失败'
      logContent.value = ''
      logSource.value = ''
      return
    }
    logContent.value = data.data.lines.join('\n')
    logSource.value = data.data.path
    if (data.data.truncated) {
      logSource.value += `（仅显示最近 ${logLines.value} 行）`
    }
  } catch (e) {
    logError.value = e instanceof Error ? e.message : '读取日志失败'
    logContent.value = ''
  } finally {
    logLoading.value = false
  }
}

function formatDate(iso: string) {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleDateString('zh-CN', { year: 'numeric', month: 'long', day: 'numeric' })
}

async function fetchVersion() {
  try {
    const resp = await apiFetch('/api/system/version')
    const data = await resp.json()
    if (data.success && data.data?.version) {
      const v = String(data.data.version)
      currentVersion.value = v.startsWith('v') ? v : `v${v}`
    }
  } catch {
    currentVersion.value = ''
  }
}

async function checkUpgrade() {
  checking.value = true
  upgradeError.value = ''
  try {
    const resp = await apiFetch('/api/upgrade/check')
    const data = await resp.json()
    if (!data.success) {
      upgradeError.value = data.message || '检查更新失败'
      return
    }
    upgradeCheck.value = data.data
    if (!upgradeCheck.value?.has_update) {
      ElMessage.success('当前已是最新版本')
    }
  } catch (e) {
    upgradeError.value = e instanceof Error ? e.message : '检查更新失败'
  } finally {
    checking.value = false
  }
}

async function runUpgrade() {
  if (!upgradeCheck.value?.has_update || upgrading.value) return
  const expectedVersion = upgradeCheck.value.latest
  try {
    await ElMessageBox.confirm(
      `确定升级到 v${upgradeCheck.value.latest} 吗？升级期间服务将短暂中断，完成后自动重启。`,
      '升级确认',
      { confirmButtonText: '升级', cancelButtonText: '取消', type: 'warning' },
    )
  } catch {
    return
  }

  upgrading.value = true
  upgradeError.value = ''
  upgradeLoading.value = true
  upgradeProgress.value = 10
  upgradeStatusText.value = '正在启动升级…'

  try {
    const resp = await apiFetch('/api/upgrade/run', { method: 'POST' })
    const data = await resp.json()
    if (!data.success) {
      upgradeError.value = data.message || '启动升级失败'
      upgrading.value = false
      upgradeLoading.value = false
      return
    }
  } catch (e) {
    upgradeError.value = e instanceof Error ? e.message : '启动升级失败'
    upgrading.value = false
    upgradeLoading.value = false
    return
  }

  void pollUpgradeStatus(expectedVersion)
}

function upgradeStageText(stage: string) {
  switch (stage) {
    case 'checking': return '正在检查版本…'
    case 'downloading': return '正在下载升级包…'
    case 'installing': return '正在安装升级文件…'
    case 'restarting': return '升级文件已就位，等待服务重启…'
    default: return '升级中…'
  }
}

// The new process starts with an empty upgrade status. A healthy response
// alone may still belong to the old process: confirm the installed version.
async function pollUpgradeStatus(expected: string, idleSince = 0) {
  if (disposed) return
  try {
    const resp = await apiFetch('/api/upgrade/status', { cache: 'no-store' })
    const { success, data: st } = await resp.json()
    if (!success) throw new Error('无法读取升级状态')
    if (st.error) {
      upgradeError.value = `升级失败：${st.error}`
      upgrading.value = upgradeLoading.value = false
      return
    }
    if (st.version) expected = st.version
    if (st.running) {
      idleSince = 0
      upgradeStatusText.value = upgradeStageText(st.stage)
      upgradeProgress.value = Math.min(upgradeProgress.value + 2, 80)
    } else {
      idleSince ||= Date.now()
      const versionResp = await apiFetch('/api/system/version', { cache: 'no-store' })
      const version = await versionResp.json()
      if (version.success && version.data?.version?.replace(/^v/, '') === expected.replace(/^v/, '')) {
        if (!disposed) {
          upgradeProgress.value = 100
          window.location.reload()
        }
        return
      }
      upgradeProgress.value = 90
      upgradeStatusText.value = `等待新版本 v${expected.replace(/^v/, '')} 启动…`
    }
  } catch {
    idleSince ||= Date.now()
    upgradeStatusText.value = '暂时无法连接，正在确认运行版本…'
  }
  if (disposed) return
  if (idleSince && Date.now() - idleSince > 120_000) {
    upgradeError.value = '未能确认新版本。请查看服务日志和运行版本，不要重复提交升级。'
    upgrading.value = upgradeLoading.value = false
    return
  }
  upgradeTimer = window.setTimeout(() => void pollUpgradeStatus(expected, idleSince), 2000)
}

onMounted(() => {
  configStore.fetchConfig()
  fetchVersion()
  checkUpgrade()
  loadLogs()
})

onBeforeUnmount(() => {
  disposed = true
  window.clearTimeout(upgradeTimer)
})
</script>

<style scoped>
.config-view {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.cards-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(340px, 1fr));
  gap: 16px;
  align-items: start;
}

.setting-card {
  border-radius: 12px;
  height: 100%;
}

.setting-card :deep(.el-card__header) {
  padding: 12px 16px;
  background-color: var(--bg-hover);
  border-bottom: 1px solid var(--line-soft);
}

.card-title {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 15px;
  font-weight: 600;
  color: var(--text-main);
}

.setting-card :deep(.el-card__body) {
  padding: 16px;
}

.compact-form :deep(.el-form-item) {
  margin-bottom: 14px;
}

.compact-form :deep(.el-form-item__label) {
  padding-bottom: 4px !important;
  font-size: 13px;
  color: var(--text-subtle);
  line-height: 1.2;
}

.full-width {
  width: 100%;
}

.metrics-grid {
  display: grid;
  grid-template-columns: repeat(3, 1fr);
  gap: 12px;
}

.worker-card {
  grid-column: 1 / -1;
}

.metrics-grid .full-span {
  grid-column: 1 / -1;
}

.metrics-grid :deep(.el-form-item) {
  margin-bottom: 0;
}

.field-hint {
  margin: 0;
  font-size: 12px;
  color: var(--text-muted);
  line-height: 1.5;
}

.field-hint code {
  font-size: 11px;
  padding: 1px 4px;
  border-radius: 4px;
  background: var(--bg-hover);
}

/* About & Upgrade */
.about-card {
  grid-column: 1 / -1;
}

.about-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.about-row {
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: 14px;
}

.about-label {
  color: var(--text-subtle);
  font-size: 13px;
  min-width: 72px;
}

.about-value {
  font-weight: 600;
  color: var(--text-main);
}

.about-date {
  font-size: 12px;
  color: var(--text-muted);
}

.font-mono {
  font-family: monospace;
}

.about-changelog {
  border: 1px solid var(--line-soft);
  border-radius: 10px;
  padding: 12px;
  background: var(--bg-hover);
}

.about-changelog-title {
  font-size: 13px;
  font-weight: 600;
  color: var(--text-main);
  margin-bottom: 8px;
}

.about-changelog-body {
  font-size: 12px;
  color: var(--text-subtle);
  line-height: 1.6;
  max-height: 180px;
  overflow-y: auto;
  white-space: pre-wrap;
  word-break: break-word;
}

.about-actions {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}

.about-progress {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.about-progress-text {
  font-size: 12px;
  color: var(--text-subtle);
}

.about-error {
  font-size: 12px;
  color: #ef4444;
  word-break: break-all;
}

/* Log viewer */
.log-toolbar {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  margin-bottom: 12px;
}

.log-source {
  font-size: 12px;
  color: var(--text-muted);
  font-family: monospace;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 420px;
}

.log-viewer {
  margin: 0;
  padding: 12px;
  background: #0f172a;
  color: #cbd5e1;
  border-radius: 10px;
  font-size: 12px;
  line-height: 1.5;
  max-height: 420px;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-all;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
}

html.dark .log-viewer {
  background: #020617;
}

.log-error {
  font-size: 13px;
  color: #ef4444;
  padding: 12px;
  background: rgba(239, 68, 68, 0.06);
  border-radius: 10px;
  word-break: break-all;
}

@media (max-width: 480px) {
  .cards-grid {
    grid-template-columns: 1fr;
  }
  .metrics-grid {
    grid-template-columns: repeat(2, 1fr);
  }
}
</style>
