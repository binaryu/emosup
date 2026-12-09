import assert from 'node:assert/strict'
import test from 'node:test'
import { deferred, loadModule, setupStoreTest } from './helpers.mjs'

const { useScanStore } = await loadModule('/src/stores/scans.ts')
const { useTaskStore } = await loadModule('/src/stores/tasks.ts')

function item(id, patch = {}) {
  return {
    id, scan_session_id: 'scan', file_name: `${id}.mkv`, openlist_path: `/${id}.mkv`,
    file_size: 100, raw_url: '', is_video: true, has_media: false,
    parsed: { is_special: false }, match_status: 'matched', match_reason: '', match_candidates: [],
    selected_item_type: 've', selected_item_id: 101, selected_title: `edited ${id}`, confirmed: true,
    created_at: '', updated_at: '', ...patch,
  }
}

function session(items) {
  return {
    id: 'scan', source: 'local', path: '/videos', tmdb_id: 1, video_type: 'tv', status: 'completed',
    total_count: items.length, matched_count: items.length, unmatched_count: 0,
    created_at: '', updated_at: '', items,
  }
}

function response(data, message) {
  return Response.json({ success: !message, data, message }, { status: message ? 500 : 200 })
}

test('single and batch enqueue save edited snapshots before posting IDs', async (t) => {
  for (const ids of [['a'], ['a', 'b']]) {
    await t.test(ids.length === 1 ? 'single' : 'batch', async (t) => {
      await setupStoreTest(t)
      const scans = useScanStore()
      scans.scans = [session([...ids.map((id) => item(id)), item('untouched')])]
      const untouched = scans.scans[0].items.at(-1)
      const calls = []
      const saved = new Map()
      t.mock.method(globalThis, 'fetch', async (url, init) => {
        const body = JSON.parse(init.body)
        calls.push([init.method, url])
        if (init.method === 'PATCH') {
          const id = url.split('/').at(-1)
          assert.deepEqual(body, {
            selected_item_type: 've', selected_item_id: 101,
            selected_title: `edited ${id}`, confirmed: true,
          })
          saved.set(id, body)
          return response(item(id, body))
        }
        assert.equal(url, '/api/tasks/batch-create')
        assert.deepEqual([...saved.keys()], ids)
        assert.deepEqual(body, { scan_session_id: 'scan', item_ids: ids, keep_local_file: true })
        return response({ created: ids.map((item_id) => ({ item_id, task_id: `task-${item_id}` })), failed: [] })
      })
      const result = await scans.saveAndEnqueue('scan', [...ids, ids[0]], useTaskStore().batchCreateTasks, true)
      assert.equal(result.created.length, ids.length)
      assert.deepEqual(result.failed, [])
      assert.deepEqual(calls.map(([method]) => method), [...ids.map(() => 'PATCH'), 'POST'])
      assert.equal(scans.scans[0].items.length, 1)
      assert.equal(scans.scans[0].items[0], untouched)
      assert.equal(scans.busy, false)
    })
  }
})

test('save and validation failures never enqueue old data; partial failures keep remaining drafts', async (t) => {
  await setupStoreTest(t)
  const scans = useScanStore()
  scans.scans = [session([
    item('a'), item('save-failed'), item('enqueue-failed'),
    item('unconfirmed', { confirmed: false }), item('untouched'),
  ])]
  const before = [...scans.scans[0].items]
  const requested = ['a', 'save-failed', 'enqueue-failed', 'unconfirmed']
  const savedIds = []
  t.mock.method(globalThis, 'fetch', async (url, init) => {
    if (init.method === 'PATCH') {
      const id = url.split('/').at(-1)
      savedIds.push(id)
      if (id === 'save-failed') return response(null, 'disk full')
      return response(item(id, JSON.parse(init.body)))
    }
    assert.deepEqual(JSON.parse(init.body).item_ids, ['a', 'enqueue-failed'])
    return response({
      created: [{ item_id: 'a', task_id: 'task-a' }],
      failed: [{ item_id: 'enqueue-failed', reason: 'already active' }],
    })
  })
  const result = await scans.saveAndEnqueue('scan', requested, useTaskStore().batchCreateTasks)
  assert.deepEqual(savedIds, ['a', 'save-failed', 'enqueue-failed'])
  assert.deepEqual(result.failed.map((entry) => entry.item_id), ['save-failed', 'unconfirmed', 'enqueue-failed'])
  assert.match(result.failed[0].reason, /保存失败.*disk full/)
  assert.match(result.failed[1].reason, /校验失败.*确认/)
  assert.match(result.failed[2].reason, /入队失败.*already active/)
  assert.deepEqual(scans.scans[0].items.map((row) => row.id), before.slice(1).map((row) => row.id))
  for (const row of scans.scans[0].items) {
    assert.equal(row, before.find((previous) => previous.id === row.id))
    assert.equal(row.selected_title, `edited ${row.id}`)
  }
  assert.deepEqual(requested, ['a', 'save-failed', 'enqueue-failed', 'unconfirmed'])
  assert.equal(scans.scans[0].total_count, 4)
  assert.equal(scans.busy, false)
})

test('operation lock covers all saves and enqueue, rejects duplicates and skips refresh', async (t) => {
  await setupStoreTest(t)
  const scans = useScanStore()
  scans.scans = [session([item('a'), item('b')])]
  const tasks = useTaskStore()
  const saveGate = deferred()
  const enqueueGate = deferred()
  const enqueueStarted = deferred()
  const calls = []
  const patches = []
  t.mock.method(globalThis, 'fetch', async (url, init) => {
    calls.push([init.method, url])
    if (init.method === 'PATCH') {
      const id = url.split('/').at(-1)
      const patch = JSON.parse(init.body)
      patches.push([id, patch])
      if (id === 'a') await saveGate.promise
      return response(item(id, patch))
    }
    enqueueStarted.resolve()
    await enqueueGate.promise
    return response({ created: [{ item_id: 'a', task_id: 'task-a' }], failed: [{ item_id: 'b', reason: 'busy' }] })
  })
  const pending = scans.saveAndEnqueue('scan', ['a', 'b'], tasks.batchCreateTasks)
  assert.equal(scans.submitting, true)
  scans.scans[0].items[1].selected_title = 'newer draft b'
  await assert.rejects(scans.saveAndEnqueue('scan', ['a'], tasks.batchCreateTasks), /重复提交/)
  await assert.rejects(scans.updateScanItem('scan', 'b', { confirmed: false }), /进行中/)
  await assert.rejects(scans.deleteScanItems('scan', ['b']), /进行中/)
  await assert.rejects(scans.createScan('/videos', 1), /进行中/)
  await scans.fetchScans()
  assert.equal(calls.length, 1)
  saveGate.resolve()
  await enqueueStarted.promise
  // b is changed while a is saving; this operation must still use its original snapshot.
  assert.equal(patches.find(([id]) => id === 'b')[1].selected_title, 'edited b')
  assert.equal(scans.busy, true)
  await assert.rejects(scans.saveAndEnqueue('scan', ['a', 'b'], tasks.batchCreateTasks), /重复提交/)
  await scans.fetchScans()
  assert.deepEqual(calls.map(([method]) => method), ['PATCH', 'PATCH', 'POST'])
  enqueueGate.resolve()
  await pending
  assert.equal(scans.busy, false)
  assert.equal(scans.scans[0].items[0].selected_title, 'newer draft b')

  t.mock.method(globalThis, 'fetch', async (url, init) => {
    if (init.method === 'PATCH') {
      assert.equal(JSON.parse(init.body).selected_title, 'newer draft b')
      return response(item('b'))
    }
    return response({ created: [{ item_id: 'b', task_id: 'task-b' }], failed: [] })
  })
  const retried = await scans.saveAndEnqueue('scan', ['b'], tasks.batchCreateTasks)
  assert.equal(retried.created.length, 1)
  assert.deepEqual(scans.scans, [])
})

test('all invalid or failed saves skip enqueue and leave the drafts intact', async (t) => {
  await setupStoreTest(t)
  const scans = useScanStore()
  scans.scans = [session([item('bad-id', { selected_item_id: 1.5 }), item('save-failed')])]
  const rows = [...scans.scans[0].items]
  const fetchMock = t.mock.method(globalThis, 'fetch', async (url, init) => {
    assert.equal(init.method, 'PATCH')
    assert.match(url, /save-failed$/)
    return response(null, 'save unavailable')
  })
  const result = await scans.saveAndEnqueue('scan', ['bad-id', 'missing', 'save-failed'], useTaskStore().batchCreateTasks)
  assert.equal(result.failed.length, 3)
  assert.deepEqual(result.created, [])
  assert.equal(fetchMock.mock.callCount(), 1)
  assert.deepEqual(scans.scans[0].items, rows)
  assert.equal(scans.busy, false)
})

test('enqueue transport errors report uncertainty without discarding save errors or drafts', async (t) => {
  await setupStoreTest(t)
  const scans = useScanStore()
  scans.scans = [session([item('saved'), item('save-failed')])]
  const rows = [...scans.scans[0].items]
  t.mock.method(globalThis, 'fetch', async (url, init) => {
    if (init.method === 'PATCH') {
      if (url.endsWith('/save-failed')) return response(null, 'save unavailable')
      return response(item('saved'))
    }
    throw new Error('connection lost')
  })
  const result = await scans.saveAndEnqueue('scan', ['saved', 'save-failed'], useTaskStore().batchCreateTasks)
  assert.deepEqual(result.created, [])
  assert.equal(result.failed.length, 2)
  assert.match(result.failed.find((entry) => entry.item_id === 'save-failed').reason, /保存失败/)
  assert.match(result.failed.find((entry) => entry.item_id === 'saved').reason, /结果未确认.*先检查任务队列/)
  assert.deepEqual(scans.scans[0].items, rows)
  assert.equal(scans.busy, false)
})

test('standalone save and deletion preserve row identity and other unsaved drafts', async (t) => {
  await setupStoreTest(t)
  const scans = useScanStore()
  scans.scans = [session([item('a'), item('unmatched', { confirmed: false, selected_item_id: 0 })])]
  const row = scans.scans[0].items[0]
  const saveGate = deferred()
  t.mock.method(globalThis, 'fetch', async (url, init) => {
    if (init.method === 'PATCH') {
      await saveGate.promise
      return response(item('a', { selected_title: 'server title', updated_at: 'saved' }))
    }
    assert.equal(init.method, 'DELETE')
    assert.deepEqual(JSON.parse(init.body).item_ids, ['unmatched'])
    return response(session([item('a', { selected_title: 'old server title' })]))
  })
  const pending = scans.updateScanItem('scan', 'a', { selected_title: row.selected_title })
  row.selected_title = 'draft changed during save'
  saveGate.resolve()
  await pending
  assert.equal(scans.scans[0].items[0], row)
  assert.equal(row.selected_title, 'draft changed during save')
  assert.equal(row.updated_at, 'saved')
  await scans.deleteScanItems('scan', ['unmatched'])
  assert.equal(scans.scans[0].items[0], row)
  assert.equal(row.selected_title, 'draft changed during save')
})

test('a pending refresh cannot race a save-and-enqueue operation', async (t) => {
  await setupStoreTest(t)
  const scans = useScanStore()
  scans.scans = [session([item('a')])]
  const gate = deferred()
  const fetchMock = t.mock.method(globalThis, 'fetch', async (url) => {
    assert.equal(url, '/api/scans')
    await gate.promise
    return response([session([item('a')])])
  })
  const pending = scans.fetchScans()
  await assert.rejects(scans.saveAndEnqueue('scan', ['a'], useTaskStore().batchCreateTasks), /进行中/)
  await scans.fetchScans()
  assert.equal(fetchMock.mock.callCount(), 1)
  gate.resolve()
  await pending
  assert.equal(scans.busy, false)
})
