import test from 'node:test'
import assert from 'node:assert/strict'
import { createRenderer } from 'vue'
import { loadModule, setupStoreTest, deferred } from './helpers.mjs'

const { createSerialRefresh, useTaskEvents } = await loadModule('/src/utils/task-events.ts')
const settle = () => new Promise(resolve => setImmediate(resolve))

test('detail refresh callers await the trailing task and log snapshot instead of skipping it', async () => {
  const first = deferred()
  const second = deferred()
  let calls = 0
  const refresh = createSerialRefresh(() => {
    calls++
    return calls === 1 ? first.promise : calls === 2 ? second.promise : Promise.resolve()
  })
  const initial = refresh()
  await settle()
  const finalEvent = refresh()
  assert.equal(calls, 1)
  first.resolve()
  await settle()
  assert.equal(calls, 2)
  let drained = false
  void finalEvent.then(() => { drained = true })
  await settle()
  assert.equal(drained, false, 'final event must wait for the fresh log, not the old request')
  second.resolve()
  await Promise.all([initial, finalEvent])
  assert.equal(drained, true)
  await refresh()
  assert.equal(calls, 3)
})

test('serial refresh recovers from a synchronous failure and respects a disposed owner', async () => {
  let calls = 0
  let disposed = false
  const refresh = createSerialRefresh(() => {
    if (disposed) return Promise.resolve()
    if (++calls === 1) throw new Error('first load failed')
    return Promise.resolve()
  })
  await assert.rejects(refresh(), /first load failed/)
  await refresh()
  assert.equal(calls, 2)
  disposed = true
  await refresh()
  assert.equal(calls, 2)
})

function mountEvents(t, refresh) {
  t.mock.timers.enable({ apis: ['setTimeout', 'setInterval', 'Date'], now: 1_800_000_000_000 })
  setupStoreTest(t)
  const oldDocument = Object.getOwnPropertyDescriptor(globalThis, 'document')
  const oldSource = Object.getOwnPropertyDescriptor(globalThis, 'EventSource')
  const listeners = new Map()
  const document = { hidden: false, addEventListener: (type, fn) => listeners.set(type, fn), removeEventListener: type => listeners.delete(type) }
  const sources = []
  class Source {
    constructor(url) { this.url = url; sources.push(this) }
    close() { this.closed = true }
  }
  Object.defineProperty(globalThis, 'document', { configurable: true, value: document })
  Object.defineProperty(globalThis, 'EventSource', { configurable: true, value: Source })
  t.after(() => {
    if (oldDocument) Object.defineProperty(globalThis, 'document', oldDocument)
    else delete globalThis.document
    if (oldSource) Object.defineProperty(globalThis, 'EventSource', oldSource)
    else delete globalThis.EventSource
  })
  const renderer = createRenderer({
    createElement: () => ({}), createText: () => ({}), createComment: () => ({}),
    insert() {}, remove() {}, setText() {}, setElementText() {}, patchProp() {},
    parentNode: () => null, nextSibling: () => null,
  })
  let state
  const app = renderer.createApp({ setup() { state = useTaskEvents(refresh); return () => null } })
  app.mount({})
  return { app, state, sources, document, visibility: () => listeners.get('visibilitychange')?.() }
}

test('SSE reconnect and idle queue polling reconcile without needing a new progress event', async t => {
  let calls = 0
  const ui = mountEvents(t, async () => { calls++ })
  try {
    ui.sources[0].onopen()
    t.mock.timers.tick(0)
    await settle()
    assert.equal(calls, 1)
    ui.sources[0].onerror()
    assert.equal(ui.state.connection.value, 'reconnecting')
    ui.sources[0].onopen()
    t.mock.timers.tick(3000)
    await settle()
    assert.equal(calls, 2, 'reconnect must fetch a snapshot even without task events')
    t.mock.timers.tick(9000)
    await settle()
    assert.equal(calls, 3, 'empty/idle queues still poll for external changes')
  } finally { ui.app.unmount() }
})

test('refresh requested inside cooldown is retained and in-flight refreshes do not overlap', async t => {
  const first = deferred()
  let calls = 0
  const ui = mountEvents(t, () => { calls++; return calls === 1 ? first.promise : Promise.resolve() })
  try {
    t.mock.timers.tick(0)
    t.mock.timers.tick(1000)
    ui.sources[0].onmessage({ data: JSON.stringify({ task_id: 'a', status: 'done' }) })
    t.mock.timers.tick(250)
    assert.equal(calls, 1)
    first.resolve()
    await settle()
    t.mock.timers.tick(1749)
    assert.equal(calls, 1)
    t.mock.timers.tick(1)
    await settle()
    assert.equal(calls, 2, 'cooldown must schedule a trailing refresh, not discard it')
  } finally { ui.app.unmount() }
})

test('hide/unmount closes the stream and timers; showing reconnects and reconciles', async t => {
  let calls = 0
  const ui = mountEvents(t, async () => { calls++ })
  let unmounted = false
  try {
    t.mock.timers.tick(0)
    await settle()
    assert.equal(calls, 1)
    ui.document.hidden = true
    ui.visibility()
    assert.equal(ui.sources[0].closed, true)
    t.mock.timers.tick(15000)
    await settle()
    assert.equal(calls, 1)
    ui.document.hidden = false
    ui.visibility()
    assert.equal(ui.sources.length, 2)
    t.mock.timers.tick(0)
    await settle()
    assert.equal(calls, 2)
    ui.app.unmount()
    unmounted = true
    assert.equal(ui.sources[1].closed, true)
    ui.sources[1].onopen()
    t.mock.timers.tick(30000)
    await settle()
    assert.equal(calls, 2)
  } finally { if (!unmounted) ui.app.unmount() }
})
