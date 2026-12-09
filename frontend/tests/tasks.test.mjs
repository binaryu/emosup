import test from 'node:test'
import assert from 'node:assert/strict'
import { loadModule, setupStoreTest, apiResponse, deferred } from './helpers.mjs'

const { useTaskStore } = await loadModule('/src/stores/tasks.ts')
const { canCancel, canRetry, canPauseScheduling } = await loadModule('/src/utils/task.ts')
const stamp = second => `2026-01-01T00:00:${String(second).padStart(2, '0')}.000000000Z`
function task(id = 'a', overrides = {}) {
  return {
    id, status: 'downloading', retry_count: 0, paused: false, updated_at: stamp(10),
    download: { status: 'active', total_bytes: 100, completed_bytes: 10, progress: 10, speed: 5 },
    upload: { status: 'pending', total_bytes: 100, uploaded_bytes: 0, progress: 0, speed: 0 },
    result: {}, ...overrides,
  }
}
const list = (items, page = 1) => ({ items, page, page_size: 20, total: items.length })
const event = (id = 'a', overrides = {}) => ({
  task_id: id, status: 'downloading', retry_count: 0, updated_at: stamp(12),
  dl_prog: 50, dl_done: 50, dl_total: 100, dl_speed: 0, ...overrides,
})

function requests(t) {
  const pending = []
  t.mock.method(globalThis, 'fetch', (url, init) => {
    const request = { url, init, ...deferred() }
    pending.push(request)
    return request.promise
  })
  return pending
}

test('newer SSE survives delayed HTTP, including a later request reading an older DB snapshot', async t => {
  setupStoreTest(t)
  const store = useTaskStore()
  store.tasks = [task()]
  const pending = requests(t)
  const first = store.fetchTasks()
  store.applyLiveEvent(event())
  pending[0].resolve(apiResponse(list([task()])))
  await first
  assert.equal(store.tasks[0].download.completed_bytes, 50)
  assert.equal(store.tasks[0].download.speed, 0)
  assert.equal(store.tasks[0].updated_at, stamp(10), 'do not replace server time with browser receipt time')

  const second = store.fetchTasks()
  pending[1].resolve(apiResponse(list([task('a', { paused: true, updated_at: stamp(11) })])))
  await second
  assert.equal(store.tasks[0].paused, true, 'live progress must not hide authoritative action metadata')
  assert.equal(store.tasks[0].download.completed_bytes, 50)

  const third = store.fetchTasks()
  pending[2].resolve(apiResponse(list([task('a', { updated_at: stamp(13), download: { ...task().download, completed_bytes: 60, progress: 60 } })])))
  await third
  assert.equal(store.tasks[0].download.completed_bytes, 60)
})

test('SSE arriving during initial list load is not lost', async t => {
  setupStoreTest(t)
  const store = useTaskStore()
  const pending = requests(t)
  const loading = store.fetchTasks()
  store.applyLiveEvent(event())
  pending[0].resolve(apiResponse(list([task()])))
  await loading
  assert.equal(store.tasks[0].download.completed_bytes, 50)
  assert.equal(store.applyLiveEvent(event('off-page')), false)
  assert.equal(store.live['off-page'], undefined)
})

test('only latest filter/page request owns rows and loading', async t => {
  setupStoreTest(t)
  const store = useTaskStore()
  const pending = requests(t)
  const first = store.fetchTasks({ status: 'downloading', page: 1 })
  const second = store.fetchTasks({ status: 'completed', page: 3 })
  pending[0].resolve(apiResponse(list([task('old')], 1)))
  await first
  assert.equal(store.listLoading, true)
  assert.equal(store.statusFilter, 'completed')
  assert.equal(store.page, 3)
  assert.equal(store.tasks.length, 0)
  pending[1].resolve(apiResponse(list([task('new', { status: 'completed' })], 3)))
  await second
  assert.equal(store.tasks[0].id, 'new')
  assert.equal(store.listLoading, false)
})

test('detail navigation clears previous task immediately and rejects old task/log responses', async t => {
  setupStoreTest(t)
  const store = useTaskStore()
  const pending = requests(t)
  store.selectTask('a')
  store.activeTask = task('a')
  store.activeTaskLog = { task_id: 'a', items: [{ id: 'old-log' }] }
  const oldTask = store.fetchTask('a')
  const oldLog = store.fetchTaskLog('a')
  store.selectTask('b')
  assert.equal(store.activeTask, null)
  assert.equal(store.activeTaskLog, null)
  const newTask = store.fetchTask('b')
  pending[2].reject(new Error('B unavailable'))
  await newTask
  pending[0].resolve(apiResponse(task('a')))
  pending[1].resolve(apiResponse({ task_id: 'a', items: [{ id: 'late-log' }] }))
  await Promise.all([oldTask, oldLog])
  assert.equal(store.activeTaskId, 'b')
  assert.equal(store.activeTask, null)
  assert.equal(store.activeTaskLog, null)
  assert.equal(store.detailError, 'B unavailable')
  await store.fetchTaskLog('a')
  assert.equal(pending.length, 3, 'old action continuation must not reopen A')
})

test('detail SSE works off-page, including zero values and stale request generations', async t => {
  setupStoreTest(t)
  const store = useTaskStore()
  store.selectTask('a')
  store.activeTask = task('a')
  const pending = requests(t)
  const request = store.fetchTask('a')
  store.applyLiveEvent(event('a', { dl_prog: 0, dl_done: 0, dl_total: 0, dl_speed: 0 }))
  pending[0].resolve(apiResponse(task('a')))
  await request
  assert.equal(store.tasks.length, 0)
  assert.equal(store.activeTask.download.total_bytes, 0)
  assert.equal(store.activeTask.download.completed_bytes, 0)
  const stale = store.fetchTask('a')
  store.selectTask('b')
  store.selectTask('a')
  pending[1].resolve(apiResponse(task('a')))
  await stale
  assert.equal(store.activeTask, null, 'A→B→A must not accept the first A request')
})

test('old retry and phase events cannot revive terminal tasks or overwrite a new attempt', t => {
  setupStoreTest(t)
  const store = useTaskStore()
  store.tasks = [task('a', { status: 'canceled', updated_at: stamp(13) })]
  assert.equal(store.applyLiveEvent(event('a', { updated_at: stamp(14) })), false)
  assert.equal(store.tasks[0].status, 'canceled')
  store.syncTask(task('a', { status: 'queued', retry_count: 1, updated_at: stamp(15) }))
  store.applyLiveEvent(event('a', { updated_at: stamp(16) }))
  assert.equal(store.tasks[0].status, 'queued')
  assert.equal(store.tasks[0].retry_count, 1)
  store.syncTask(task('a', { status: 'saving', retry_count: 1, updated_at: stamp(17) }))
  store.applyLiveEvent(event('a', { retry_count: 1, status: 'uploading', updated_at: stamp(18), ul_prog: 90, ul_done: 90, ul_total: 100, ul_speed: 10 }))
  assert.equal(store.tasks[0].status, 'saving')
})

test('new retry asks for reconciliation rather than mixing old metadata and new progress', async t => {
  setupStoreTest(t)
  const store = useTaskStore()
  store.tasks = [task()]
  assert.equal(store.applyLiveEvent(event('a', { retry_count: 1 })), true)
  assert.equal(store.tasks[0].retry_count, 0)
  const pending = requests(t)
  const loading = store.fetchTasks()
  pending[0].resolve(apiResponse(list([task('a', { retry_count: 1, updated_at: stamp(11) })])))
  await loading
  assert.equal(store.tasks[0].retry_count, 1)
  assert.equal(store.tasks[0].download.completed_bytes, 50)
})

test('a rejected old-phase event cannot replace the live overlay used by a delayed snapshot', async t => {
  setupStoreTest(t)
  const store = useTaskStore()
  store.tasks = [task()]
  store.applyLiveEvent(event('a', { status: 'uploading', ul_prog: 50, ul_done: 50, ul_total: 100, ul_speed: 0 }))
  store.applyLiveEvent(event('a', { updated_at: stamp(13) }))
  const pending = requests(t)
  const loading = store.fetchTasks()
  pending[0].resolve(apiResponse(list([task('a', { updated_at: stamp(11) })])))
  await loading
  assert.equal(store.tasks[0].status, 'uploading')
  assert.equal(store.tasks[0].upload.uploaded_bytes, 50)
})

test('timestamps compare Go nanoseconds, not just JS milliseconds', t => {
  setupStoreTest(t)
  const store = useTaskStore()
  store.tasks = [task('a', { updated_at: '2026-01-01T00:00:10.000000050Z' })]
  store.applyLiveEvent(event('a', { updated_at: '2026-01-01T00:00:10.000000040Z' }))
  assert.equal(store.tasks[0].download.completed_bytes, 10)
  store.applyLiveEvent(event('a', { updated_at: '2026-01-01T00:00:10.000000060Z' }))
  assert.equal(store.tasks[0].download.completed_bytes, 50)
})

test('duplicate actions are rejected and deleted rows cannot be resurrected by an older list', async t => {
  setupStoreTest(t)
  const store = useTaskStore()
  store.tasks = [task()]
  const pending = requests(t)
  const cancel = store.cancelTask('a')
  await assert.rejects(store.retryTask('a'), /正在执行操作/)
  assert.equal(pending.length, 1)
  pending[0].resolve(apiResponse(task('a', { status: 'canceled', updated_at: stamp(15) })))
  await cancel
  assert.equal(store.busyTaskIds.length, 0)
  const oldList = store.fetchTasks()
  const deletion = store.deleteTask('a')
  pending[2].resolve(apiResponse(null))
  await deletion
  pending[1].resolve(apiResponse(list([task()])))
  await oldList
  assert.equal(store.tasks.length, 0)
  assert.equal(store.listLoading, false)
})

test('shared task capabilities match the backend operation contract', () => {
  assert.equal(canRetry('completed'), true)
  assert.equal(canCancel('upload_failed'), true)
  assert.equal(canCancel('completed'), false)
  assert.equal(canPauseScheduling('upload_failed'), false)
  assert.equal(canPauseScheduling('downloading'), true)
})
