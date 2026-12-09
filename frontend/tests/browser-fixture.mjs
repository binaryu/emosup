// Local-only UI fixture. No real uploads, downloads, credentials or user data.
// Run: node tests/browser-fixture.mjs (from frontend/), then use browser-harness.
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('../', import.meta.url))
const started = new Date(Date.now() - 5000).toISOString()
const MiB = 1024 * 1024
const requests = []
function makeTask(id, status = 'downloading') {
  return {
    id, status, retry_count: 0, paused: false, scan_session_id: 'scan-ui', scan_item_id: id,
    created_at: started, updated_at: started, parsed: { season: 1, episode: 1, is_special: false },
    source: { type: 'openlist', path: `/fixture/${id}.mkv`, raw_url: '', file_name: `Fixture-${id}.mkv`, file_size: 100 * MiB },
    target: { tmdb_id: 1, item_type: 've', item_id: 101, title: `Fixture ${id}` },
    download: { status: status === 'downloading' ? 'active' : 'pending', total_bytes: 100 * MiB, completed_bytes: 10 * MiB, progress: 10, speed: MiB, local_path: '', save_dir: '' },
    upload: { status: 'pending', total_bytes: 100 * MiB, uploaded_bytes: 0, progress: 0, speed: 0, storage: 'default', file_id: '', upload_url: '', media_id: '', save_retry_count: 0, last_save_error: '' },
    result: { error_message: '', error_stage: '', error_code: '' },
  }
}
const tasks = [makeTask('A'), makeTask('B', 'queued')]
let failDetailB = false
let actionDelay = 0
const btHash = 'b'.repeat(40)
let btRemoved = false
let btListFails = false
const btTorrent = { hash: btHash, name: 'Fixture BT Show', state: 'stoppedUP', progress: 1, size: 100 * MiB, downloaded: 110 * MiB, uploaded: 50 * MiB, ratio: .5, save_path: '/qb/downloads', content_path: '/qb/downloads/Show', category: '', added_on: 0, completion_on: 1, dlspeed: 0, upspeed: 0 }
const btFiles = [
  { index: 0, name: 'Show/S01E01.mkv', size: 100 * MiB, progress: 1, priority: 1 },
  { index: 1, name: 'Show/S01E02.mkv', size: 100 * MiB, progress: .5, priority: 0 },
  { index: 2, name: 'Show/notes.txt', size: 10, progress: 1, priority: 1 },
]
const scans = [{
  id: 'scan-ui', source: 'local', path: '/fixture/media', tmdb_id: 1, video_type: 'tv', status: 'completed',
  total_count: 3, matched_count: 2, unmatched_count: 1, created_at: started, updated_at: started,
  items: ['good', 'invalid', 'save-fail'].map((id, index) => ({
    id, scan_session_id: 'scan-ui', file_name: `Scan-${id}.mkv`, openlist_path: `/fixture/${id}.mkv`, file_size: MiB,
    raw_url: '', is_video: true, has_media: false, parsed: { season: 1, episode: index + 1, is_special: false },
    match_status: id === 'invalid' ? 'unmatched' : 'matched', match_reason: '', match_candidates: [],
    selected_item_type: 've', selected_item_id: id === 'invalid' ? 0 : 101 + index,
    selected_title: `Target-${id}`, confirmed: id !== 'invalid', created_at: started, updated_at: started,
  })),
}]
const send = (res, data, success = true) => {
  res.setHeader('Content-Type', 'application/json')
  res.end(JSON.stringify({ success, data, message: success ? '' : 'Fixture: simulated failure' }))
}
const server = await createServer({
  configFile: false, root, logLevel: 'warn', resolve: { alias: { '@': `${root}src` } },
  server: { host: '127.0.0.1', port: 5187, strictPort: true },
  plugins: [vue(), {
    name: 'local-ui-fixture',
    transformIndexHtml() {
      return [{ tag: 'script', children: "localStorage.setItem('emosup_token', 'local-ui-fixture')", injectTo: 'head-prepend' }]
    },
    configureServer(vite) {
      vite.middlewares.use(async (req, res, next) => {
        const url = new URL(req.url, 'http://127.0.0.1:5187')
        if (!url.pathname.startsWith('/api/') && !url.pathname.startsWith('/__fixture/')) return next()
        let body = ''
        for await (const chunk of req) body += chunk
        const data = body ? JSON.parse(body) : {}
        requests.push({ path: url.pathname, method: req.method, body: data })
        if (url.pathname === '/__fixture/requests') return send(res, requests.slice(-100))
        if (url.pathname === '/__fixture/fail-detail-b') { failDetailB = Boolean(data.fail); return send(res, null) }
        if (url.pathname === '/__fixture/action-delay') { actionDelay = Number(data.delay) || 0; return send(res, null) }
        if (url.pathname === '/__fixture/bt-list-failure') { btListFails = Boolean(data.fail); return send(res, null) }
        if (url.pathname === '/api/qbittorrent/torrents') {
          if (req.method === 'POST') return send(res, { submitted: data.urls.length })
          if (req.method === 'DELETE') { if (data.delete_files) return send(res, null, false); btRemoved = true; return send(res, { deleted: true }) }
          if (btListFails) return send(res, null, false)
          return send(res, btRemoved ? [] : [{ ...btTorrent,
            tasks: tasks.filter(task => task.source.bt_hash === btHash).map(task => ({ task_id: task.id, file_index: task.source.bt_file_index, file_name: task.source.file_name, status: task.status, progress: task.upload.progress })),
            scan_ids: scans.filter(scan => scan.bt_hash === btHash).map(scan => scan.id),
          }])
        }
        if (url.pathname === '/api/qbittorrent/torrents/pause' || url.pathname === '/api/qbittorrent/torrents/resume') {
          btTorrent.state = url.pathname.endsWith('pause') ? 'stoppedUP' : 'uploading'
          return send(res, { ok: true })
        }
        if (url.pathname === `/api/qbittorrent/torrents/${btHash}/files`) return send(res, btFiles)
        if (url.pathname === `/api/qbittorrent/torrents/${btHash}/path`) return send(res, { remote_path: '/qb/downloads/Show', local_path: '/media/BT/Show' })
        if (url.pathname === `/api/qbittorrent/torrents/${btHash}/scan`) {
          let scan = scans.find(scan => scan.bt_hash === btHash)
          if (!scan) {
            scan = { id: 'scan-bt', source: 'bt', bt_hash: btHash, path: 'Fixture BT Show', tmdb_id: data.tmdb_id, video_type: data.video_type, status: 'completed', total_count: 1, matched_count: 1, unmatched_count: 0, created_at: started, updated_at: started,
              items: [{ id: 'bt-file-0', scan_session_id: 'scan-bt', bt_file_index: 0, file_name: 'S01E01.mkv', openlist_path: '/media/BT/Show/S01E01.mkv', file_size: 100 * MiB, raw_url: '', is_video: true, has_media: false, parsed: { season: 1, episode: 1, is_special: false }, match_status: 'matched', match_reason: '', match_candidates: [], selected_item_type: 've', selected_item_id: 201, selected_title: 'BT episode 1', confirmed: true, created_at: started, updated_at: started }],
            }
            scans.push(scan)
          }
          return send(res, scan)
        }
        if (url.pathname === '/api/tasks/events') {
          res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' })
          res.write(': connected\n\n')
          const interval = setInterval(() => {
            const task = tasks[0]
            if (task.status !== 'downloading') return
            res.write(`data: ${JSON.stringify({ task_id: task.id, status: 'downloading', retry_count: task.retry_count,
              updated_at: new Date().toISOString(), dl_done: 50 * MiB, dl_total: 100 * MiB, dl_prog: 50, dl_speed: 0 })}\n\n`)
          }, 1000)
          res.on('close', () => clearInterval(interval))
          return
        }
        if (url.pathname === '/api/auth/me') return send(res, { username: 'UI fixture' })
        if (url.pathname === '/api/config') return send(res, { server: { web_title: 'Emos UI fixture' }, local: { root: '/media' }, qbittorrent: { base_url: 'http://fixture-qb', remote_root: '/qb/downloads', local_root: '/media/BT', save_path: '' } })
        if (url.pathname === '/api/system/version') return send(res, { version: 'ui-test' })
        if (url.pathname === '/api/system/runtime') return send(res, { scheduler_running: true, current_task_ids: ['A'], max_concurrency: 1 })
        if (url.pathname === '/api/system/disk') return send(res, { used_bytes: 10 * MiB, free_bytes: 100 * MiB, total_bytes: 110 * MiB })
        if (url.pathname === '/api/tasks/stats') return send(res, { total: tasks.length, queued: 1, active: 1, completed: 0, canceled: 0, failed: 0 })
        if (url.pathname === '/api/tasks/ids') return send(res, tasks.map(task => task.id))
        if (url.pathname === '/api/tasks/batch-create') {
          const selectedScan = scans.find(scan => scan.id === data.scan_session_id)
          const created = data.item_ids.map(id => {
            const item = selectedScan.items.find(item => item.id === id)
            const task = makeTask(`created-${id}`, 'queued')
            task.target.item_id = item.selected_item_id
            task.keep_local_file = selectedScan.source === 'bt' || data.keep_local_file
            if (selectedScan.source === 'bt') {
              task.status = 'upload_pending'
              task.source = { ...task.source, type: 'bt', bt_hash: selectedScan.bt_hash, bt_file_index: item.bt_file_index, file_name: item.file_name }
            }
            tasks.push(task)
            return { item_id: id, task_id: task.id }
          })
          selectedScan.items = selectedScan.items.filter(item => !data.item_ids.includes(item.id))
          selectedScan.total_count = selectedScan.items.length
          return send(res, { created, failed: [] })
        }
        if (url.pathname === '/api/tasks') {
          const filtered = tasks.filter(task => !url.searchParams.get('status') || url.searchParams.get('status').split(',').includes(task.status))
          const snapshot = structuredClone({ items: filtered, total: filtered.length, page: Number(url.searchParams.get('page') || 1), page_size: 20 })
          setTimeout(() => send(res, snapshot), 400)
          return
        }
        const match = url.pathname.match(/^\/api\/tasks\/([^/]+)(?:\/(logs|pause|resume|cancel|retry))?$/)
        if (match) {
          const task = tasks.find(task => task.id === match[1])
          if (!task) return send(res, null, false)
          if (match[2] === 'logs') {
            setTimeout(() => send(res, { task_id: task.id, items: [{ id: `log-${task.id}`, level: 'info', message: `Only ${task.id} log`, time: started }] }), task.id === 'B' ? 900 : 100)
            return
          }
          if (match[2]) {
            if (match[2] === 'pause') task.paused = true
            if (match[2] === 'resume') task.paused = false
            if (match[2] === 'cancel') task.status = 'canceled'
            if (match[2] === 'retry') { task.status = 'queued'; task.retry_count++ }
            task.updated_at = new Date().toISOString()
          }
          setTimeout(() => send(res, task, !(task.id === 'B' && failDetailB)), match[2] ? actionDelay : task.id === 'B' ? 1500 : 50)
          return
        }
        if (url.pathname === '/api/scans') return send(res, scans)
        const scanMatch = url.pathname.match(/^\/api\/scans\/([^/]+)$/)
        if (scanMatch) return send(res, scans.find(scan => scan.id === scanMatch[1]))
        const itemMatch = url.pathname.match(/^\/api\/scans\/([^/]+)\/items\/([^/]+)$/)
        if (itemMatch && req.method === 'PATCH') {
          if (itemMatch[2] === 'save-fail') return send(res, null, false)
          const item = scans.find(scan => scan.id === itemMatch[1]).items.find(item => item.id === itemMatch[2])
          Object.assign(item, data)
          return send(res, item)
        }
        return send(res, null, false)
      })
    },
  }],
})
await server.listen()
console.log('UI fixture: http://127.0.0.1:5187/tasks (mock API only)')
for (const signal of ['SIGINT', 'SIGTERM']) process.once(signal, async () => { await server.close(); process.exit(0) })
