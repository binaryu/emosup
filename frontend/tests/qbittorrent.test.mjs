import test from 'node:test'
import assert from 'node:assert/strict'
import { apiResponse, deferred, loadModule, setupStoreTest } from './helpers.mjs'

const { useQBittorrentStore } = await loadModule('/src/stores/qbittorrent.ts')
const { useConfigStore } = await loadModule('/src/stores/config.ts')
const { useScanStore } = await loadModule('/src/stores/scans.ts')
const { isPaused, isSeeding, torrentStateLabel, canScanTorrent, canSelectFile, fileStateLabel } = await loadModule('/src/utils/qbittorrent.ts')

test('submission acknowledgement survives failed refresh, never repeats POST', async t => {
  setupStoreTest(t)
  const calls = []
  t.mock.method(globalThis, 'fetch', async (url, init) => {
    calls.push([url, init.method || 'GET'])
    if (init.method === 'POST') return apiResponse({ submitted: 1 })
    throw new Error('qB unavailable')
  })
  const store = useQBittorrentStore()
  store.torrents = [{ hash: 'old' }]
  assert.deepEqual(await store.addTorrents(['magnet:a', 'magnet:b']), { submitted: 1 })
  await assert.rejects(store.fetchTorrents(), /qB unavailable/)
  await assert.rejects(store.fetchTorrents(), /qB unavailable/)
  assert.equal(calls.filter(([, method]) => method === 'POST').length, 1)
  assert.equal(store.torrents[0].hash, 'old')
  assert.equal(store.loadError, 'qB unavailable')
  assert.equal(store.loading, false)
})

test('single flight, invalidated response cannot replace current list, recovery works', async t => {
  setupStoreTest(t)
  const pending = deferred()
  let calls = 0
  let signal
  t.mock.method(globalThis, 'fetch', async (_url, init) => {
    calls++
    signal = init.signal
    if (calls === 1) return pending.promise
    return apiResponse([{ hash: 'new' }])
  })
  const store = useQBittorrentStore()
  const first = store.fetchTorrents()
  const duplicate = store.fetchTorrents()
  assert.equal(calls, 1)
  assert.equal(store.loading, true)
  store.invalidate()
  assert.equal(signal.aborted, true)
  const whileAborting = store.fetchTorrents()
  assert.equal(calls, 1)
  pending.resolve(apiResponse([{ hash: 'stale' }]))
  await Promise.all([first, duplicate, whileAborting])
  assert.equal(calls, 2, 'refresh after invalidate must await a fresh request without another click/tick')
  assert.equal(store.torrents[0].hash, 'new')
  assert.equal(store.loading, false)
})

test('hiding or unmounting invalidates a queued refresh without starting another request', async t => {
  setupStoreTest(t)
  const pending = deferred()
  let calls = 0
  t.mock.method(globalThis, 'fetch', () => { calls++; return pending.promise })
  const store = useQBittorrentStore()
  const initial = store.fetchTorrents()
  store.invalidate()
  const queued = store.fetchTorrents()
  store.invalidate() // visibility/unmount after the refresh was requested
  pending.resolve(apiResponse([{ hash: 'stale' }]))
  await Promise.all([initial, queued])
  assert.equal(calls, 1)
  assert.equal(store.torrents.length, 0)
})

test('BT scan completion is cached without losing drafts or being overwritten by an older list', async t => {
  setupStoreTest(t)
  const pendingList = deferred()
  const scan = { id: 'bt-new', bt_hash: 'hash', items: [{ selected_title: 'server' }] }
  t.mock.method(globalThis, 'fetch', url => url === '/api/scans' ? pendingList.promise : Promise.resolve(apiResponse(scan)))
  const scans = useScanStore()
  scans.scans = [{ id: 'existing', items: [{ selected_title: 'local draft' }] }]
  const list = scans.fetchScans()
  await useQBittorrentStore().scanTorrent('hash', 123, 'tv', [0])
  pendingList.resolve(apiResponse([]))
  await list
  assert.equal(scans.scans[0].id, 'bt-new')
  assert.equal(scans.scans[1].items[0].selected_title, 'local draft')
  scans.scans[0].items[0].selected_title = 'new draft'
  await useQBittorrentStore().scanTorrent('hash', 123, 'tv', [0])
  assert.equal(scans.scans[0].items[0].selected_title, 'new draft')
})

test('invalidated failures do not overwrite error state', async t => {
  setupStoreTest(t)
  const pending = deferred()
  t.mock.method(globalThis, 'fetch', () => pending.promise)
  const store = useQBittorrentStore()
  store.loadError = 'existing'
  const request = store.fetchTorrents()
  store.invalidate()
  pending.reject(new Error('stale failure'))
  await request
  assert.equal(store.loadError, 'existing')
})

test('scan subset, files/path contract and safe deletion', async t => {
  setupStoreTest(t)
  const calls = []
  const files = [{ index: 7, name: 'video.mkv', progress: 1, priority: 1 }]
  t.mock.method(globalThis, 'fetch', async (url, init) => {
    calls.push({ url, method: init.method || 'GET', body: init.body && JSON.parse(init.body) })
    if (url.endsWith('/files')) return apiResponse(files)
    if (url.endsWith('/path')) return apiResponse({ remote_path: '/downloads/a', local_path: '/media/a' })
    return apiResponse({ id: 'scan', bt_hash: 'hash' })
  })
  const store = useQBittorrentStore()
  assert.deepEqual(await store.fetchFiles('hash'), files)
  assert.equal((await store.checkPath('hash')).local_path, '/media/a')
  assert.equal((await store.scanTorrent('hash', 123, 'tv', [7])).bt_hash, 'hash')
  assert.deepEqual(calls.at(-1).body, { tmdb_id: 123, video_type: 'tv', file_indices: [7] })
  await store.scanTorrent('hash', 123, 'movie', [])
  assert.deepEqual(calls.at(-1).body, { tmdb_id: 123, video_type: 'movie' })
  await assert.rejects(async () => store.scanTorrent('hash', 1.5, 'tv'), /正整数/)
  await assert.rejects(store.remove(['hash'], true), /不删除数据/)
  await store.remove(['hash'])
  assert.deepEqual(calls.at(-1).body, { hashes: ['hash'], delete_files: false })
})

test('v4 paused and v5 stopped never show seeding; explicit states precede progress', () => {
  for (const state of ['pausedUP', 'pausedDL', 'stoppedUP', 'stoppedDL']) {
    for (const progress of [0.2, 1]) {
      const row = { state, progress }
      assert.equal(isPaused(row), true)
      assert.equal(isSeeding(row), false)
      assert.equal(torrentStateLabel(row), '已暂停')
    }
  }
  assert.equal(isSeeding({ state: 'uploading', progress: 1 }), true)
  assert.equal(torrentStateLabel({ state: 'error', progress: 0.2 }), '错误')
  assert.equal(torrentStateLabel({ state: 'checkingUP', progress: 1 }), '校验中')
  assert.equal(torrentStateLabel({ state: 'missingFiles', progress: 1 }), '文件缺失')
  assert.equal(canScanTorrent({ state: 'checkingUP', progress: 1 }), false)
  assert.equal(canScanTorrent({ state: 'moving', progress: 1 }), false)
  assert.equal(canScanTorrent({ state: 'stoppedUP', progress: 1 }), true)
})

test('only complete, selected video files can transfer', () => {
  const file = { index: 0, name: 'VIDEO.MKV', size: 42, progress: 1, priority: 1 }
  assert.equal(canSelectFile(file), true)
  assert.equal(canSelectFile({ ...file, progress: 0.99 }), false)
  assert.equal(canSelectFile({ ...file, priority: 0 }), false)
  assert.equal(canSelectFile({ ...file, name: 'cover.jpg' }), false)
  assert.equal(canSelectFile({ ...file, index: -1 }), false)
  assert.equal(canSelectFile({ ...file, size: 0 }), false)
  assert.equal(fileStateLabel({ ...file, priority: 0 }), '已跳过')
  assert.equal(fileStateLabel({ ...file, progress: 0.2 }), '未完成')
  assert.equal(fileStateLabel(file), '已完成')
})

test('config mapping defaults and paired validation', async t => {
  setupStoreTest(t)
  const store = useConfigStore()
  t.mock.method(globalThis, 'fetch', async () => apiResponse({ qbittorrent: { base_url: 'http://qb' } }))
  await store.fetchConfig()
  assert.equal(store.config.qbittorrent.remote_root, '')
  assert.equal(store.config.qbittorrent.local_root, '')
  store.config.qbittorrent.remote_root = '/downloads'
  await assert.rejects(store.saveConfig(), /成对填写/)
  assert.equal(store.loading, false)
})
