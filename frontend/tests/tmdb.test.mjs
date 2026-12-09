import test from 'node:test'
import assert from 'node:assert/strict'
import { loadModule, setupStoreTest, apiResponse, deferred } from './helpers.mjs'

const { positiveTMDBId, parseBrowseQuery, requestGeneration, searchTMDB } = await loadModule('/src/utils/tmdb.ts')
const { scanLocation, taskDetailLocation, safeReturnTo } = await loadModule('/src/utils/navigation.ts')

test('TMDB IDs are positive safe integers, not fractions or exponent notation', () => {
  for (const value of ['', 0, -1, '1.5', '1e3', 'Infinity', NaN, [], {}, '9007199254740992']) {
    assert.equal(positiveTMDBId(value), undefined, String(value))
  }
  assert.equal(positiveTMDBId(' 123 '), 123)
  assert.equal(positiveTMDBId(42), 42)
})

test('Browse query restores local paths and preserves automatic type', () => {
  assert.deepEqual(parseBrowseQuery({ source: 'local', path: '/媒体/剧集', tmdb: '42', type: '' }), {
    source: 'local', path: '/媒体/剧集', tmdb: 42, type: '',
  })
  assert.deepEqual(parseBrowseQuery({ source: 'invalid', path: ['bad'], tmdb: '-1', type: 'other' }), {
    source: 'openlist', path: '/', tmdb: undefined, type: '',
  })
})

test('request generation rejects old responses and responses after close/unmount', async () => {
  const generation = requestGeneration()
  const first = deferred()
  let result = ''
  const old = generation.next()
  const pending = first.promise.then(value => { if (old()) result = value })
  const current = generation.next()
  if (current()) result = 'new'
  first.resolve('old')
  await pending
  assert.equal(result, 'new')
  generation.invalidate()
  assert.equal(current(), false)
  assert.equal(generation.next()(), true)
})

test('search uses encoded titles and explicit types; strips poster fields', async t => {
  setupStoreTest(t)
  const calls = []
  const original = globalThis.fetch
  t.after(() => { globalThis.fetch = original })
  globalThis.fetch = async url => {
    calls.push(url)
    return apiResponse([{ tmdb_id: 42, title: '标题', year: '2026', poster_path: '/external.jpg' }])
  }
  const rows = await searchTMDB(' 标题 & A ', '')
  assert.equal(calls.length, 2)
  assert.deepEqual(calls.map(url => new URL(url, 'http://local').searchParams.get('type')), ['tv', 'movie'])
  assert.equal(new URL(calls[0], 'http://local').searchParams.get('query'), '标题 & A')
  assert.deepEqual(rows.map(row => row.media_type), ['tv', 'movie'])
  assert.ok(rows.every(row => !('poster_path' in row)))
  calls.length = 0
  await searchTMDB('电影', 'movie')
  assert.equal(calls.length, 1)
})

test('API and transport failures remain errors so picker can offer manual entry', async t => {
  setupStoreTest(t)
  const original = globalThis.fetch
  t.after(() => { globalThis.fetch = original })
  globalThis.fetch = async () => new Response(JSON.stringify({ success: false, message: 'TMDB unavailable' }))
  await assert.rejects(searchTMDB('title', 'tv'), /unavailable/)
  globalThis.fetch = async () => { throw new Error('offline') }
  await assert.rejects(searchTMDB('title', 'movie'), /offline/)
})

test('late search success/failure cannot overwrite newer or closed picker state', async t => {
  setupStoreTest(t)
  const original = globalThis.fetch
  t.after(() => { globalThis.fetch = original })
  const pending = []
  globalThis.fetch = () => { const request = deferred(); pending.push(request); return request.promise }
  const generation = requestGeneration()
  let state = 'manual ID'
  async function run(title) {
    const current = generation.next()
    try {
      const rows = await searchTMDB(title, 'tv')
      if (current()) state = rows[0].title
    } catch { if (current()) state = 'error' }
  }
  const old = run('old')
  const latest = run('new')
  pending[1].resolve(apiResponse([{ tmdb_id: 2, title: 'new' }]))
  await latest
  pending[0].resolve(apiResponse([{ tmdb_id: 1, title: 'old' }]))
  await old
  assert.equal(state, 'new')
  const closing = run('closing')
  generation.invalidate()
  state = 'manual ID'
  pending[2].reject(new Error('late failure'))
  await closing
  assert.equal(state, 'manual ID')
})

test('scan and task navigation retain exact safe source context', () => {
  const from = '/browse?source=local&path=%2Fmedia&tmdb=42&type=tv'
  const scan = new URL(scanLocation('scan-123', from), 'http://local')
  assert.equal(scan.searchParams.get('scan'), 'scan-123')
  assert.equal(scan.searchParams.get('from'), from)
  const task = new URL(taskDetailLocation('task/123', '/bt?filter=active'), 'http://local')
  assert.equal(task.pathname, '/tasks/task%2F123')
  assert.equal(task.searchParams.get('from'), '/bt?filter=active')
  assert.equal(safeReturnTo('https://external.invalid'), '/tasks')
})
