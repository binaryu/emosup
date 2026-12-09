import test from 'node:test'
import assert from 'node:assert/strict'
import { loadModule } from './helpers.mjs'

const { presentTaskProgress, presentTaskStatus, presentTaskActions } = await loadModule('/src/utils/task-presentation.ts')

function task(overrides = {}) {
  const base = {
    id: 'presentation-task', scan_session_id: '', scan_item_id: '',
    status: 'queued', retry_count: 0, paused: false, keep_local_file: false,
    created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
    parsed: { is_special: false },
    source: { type: 'openlist', path: '/movie.mkv', raw_url: '', file_name: 'movie.mkv', file_size: 4096 },
    target: { tmdb_id: 1, item_type: 've', item_id: 2, title: 'Movie' },
    download: { save_dir: '', local_path: '', status: 'pending', total_bytes: 100, completed_bytes: 25, progress: 25, speed: 5 },
    upload: { storage: '', file_id: '', upload_url: '', media_id: '', status: 'pending', total_bytes: 200, uploaded_bytes: 40, progress: 20, speed: 8, save_retry_count: 0, last_save_error: '' },
    result: { error_message: '', error_stage: '', error_code: '' },
  }
  return {
    ...base, ...overrides,
    source: { ...base.source, ...overrides.source },
    download: { ...base.download, ...overrides.download },
    upload: { ...base.upload, ...overrides.upload },
    result: { ...base.result, ...overrides.result },
  }
}

const states = [
  ['queued', 'download', '排队等待下载', 'warning'],
  ['downloading', 'download', '下载中', 'primary'],
  ['download_completed', 'download', '下载完成，等待上传', 'success'],
  ['upload_pending', 'upload', '等待上传', 'warning'],
  ['uploading', 'upload', '上传中', 'primary'],
  ['saving', 'saving', '等待确认', 'warning'],
  ['download_failed', 'download', '下载失败', 'danger'],
  ['upload_failed', 'upload', '上传失败', 'danger'],
  ['completed', 'upload', '已完成', 'success'],
  ['canceled', 'upload', '已取消', 'info'],
]

for (const [status, stage, message, tone] of states) {
  test(`${status}: default presentation selects the current stage`, () => {
    const source = task({ status })
    const presentation = presentTaskProgress(source)
    assert.equal(presentation.stage, stage)
    assert.equal(presentation.message, message)
    assert.equal(presentation.tone, tone)
    assert.equal(presentTaskStatus(source).status, status, 'main status remains shared with StatusTag')
    const executing = ['downloading', 'uploading'].includes(status)
    assert.equal(Boolean(presentation.speedText), executing)
    assert.equal(Boolean(presentation.etaText), executing)
  })
}

test('unknown task status does not turn stale telemetry into an active or complete phase', () => {
  const source = task({ status: 'future-status', download: { progress: 100 }, upload: { progress: 100 } })
  const presentation = presentTaskProgress(source)
  assert.equal(presentation.message, '状态未知')
  assert.equal(presentation.stage, undefined)
  assert.equal(presentation.percentage, undefined)
  assert.equal(presentation.speedText, undefined)
  assert.equal(presentation.etaText, undefined)
  assert.equal(presentTaskStatus(source).status, 'future-status')
})

test('unknown totals never use source size, done bytes, or reported progress as a denominator', () => {
  for (const stage of ['download', 'upload']) {
    for (const total of [0, -1, NaN, Infinity, undefined]) {
      const source = task({
        status: stage === 'download' ? 'downloading' : 'uploading',
        [stage]: { total_bytes: total, completed_bytes: 512, uploaded_bytes: 512, progress: 100, speed: 128 },
      })
      const presentation = presentTaskProgress(source)
      assert.equal(presentation.percentage, undefined, `${stage}, total=${total}`)
      assert.equal(presentation.bytesText, '512 B · 总量未知')
      assert.equal(presentation.speedText, '128 B/s', 'a live transfer can have speed without a total')
      assert.equal(presentation.etaText, undefined)
    }
    const completed = presentTaskProgress(task({ status: 'completed', [stage]: { total_bytes: 0, progress: 100 } }), stage)
    assert.equal(completed.percentage, undefined, 'completion is not a measured byte total')
    assert.match(completed.bytesText, /总量未知/)
    assert.doesNotMatch(completed.bytesText, /\//)
  }
})

test('known download and upload totals use their own byte counters and live ETA', () => {
  const download = presentTaskProgress(task({ status: 'downloading', download: { progress: 100 } }))
  assert.equal(download.percentage, 25, 'ignore inconsistent reported percentage')
  assert.equal(download.bytesText, '25 B / 100 B')
  assert.equal(download.speedText, '5 B/s')
  assert.equal(download.etaText, '剩余 15 秒')

  const upload = presentTaskProgress(task({ status: 'uploading', upload: { progress: 0 } }))
  assert.equal(upload.percentage, 20)
  assert.equal(upload.bytesText, '40 B / 200 B')
  assert.equal(upload.speedText, '8 B/s')
  assert.equal(upload.etaText, '剩余 20 秒')
  assert.equal(upload.tone, 'primary', 'uploading is not a green completion')
})

test('paused scheduling does not hide a currently executing transfer', () => {
  for (const status of ['downloading', 'uploading']) {
    const source = task({ status, paused: true })
    assert.deepEqual(presentTaskProgress(source), presentTaskProgress(task({ status })))
    const badges = presentTaskStatus(source)
    assert.equal(badges.status, status)
    assert.match(badges.badges[0].label, /调度已暂停.*当前执行不中断/)
    assert.match(badges.badges[0].description, /不会中断/)
  }
  const queued = task({ status: 'queued', paused: true })
  assert.equal(presentTaskProgress(queued).speedText, undefined)
  assert.equal(presentTaskStatus(queued).badges[0].label, '调度已暂停')
})

test('non-executing stages never expose stale speed or ETA, including explicit detail stages', () => {
  for (const [status] of states) {
    for (const stage of ['download', 'upload']) {
      const presentation = presentTaskProgress(task({ status }), stage)
      const executing = status === (stage === 'download' ? 'downloading' : 'uploading')
      assert.equal(Boolean(presentation.speedText), executing, `${status}/${stage}: speed`)
      assert.equal(Boolean(presentation.etaText), executing, `${status}/${stage}: ETA`)
    }
  }
})

test('saving defaults to waiting for confirmation; an explicit upload snapshot is not success', () => {
  const source = task({ status: 'saving', paused: true, upload: { progress: 100, total_bytes: 200, uploaded_bytes: 200, speed: 100 } })
  const saving = presentTaskProgress(source)
  assert.deepEqual(saving, { stage: 'saving', label: '转存确认', message: '等待确认', tone: 'warning' })
  const upload = presentTaskProgress(source, 'upload')
  assert.equal(upload.percentage, 100)
  assert.equal(upload.message, '上传结束，等待保存确认')
  assert.equal(upload.tone, 'warning')
  assert.equal(upload.speedText, undefined)
  assert.equal(upload.etaText, undefined)
  const unknown = presentTaskProgress(task({ ...source, upload: { total_bytes: 0, uploaded_bytes: 200, progress: 100 } }), 'upload')
  assert.equal(unknown.percentage, undefined)
  assert.match(unknown.bytesText, /总量未知/)
})

test('local sources and save failures have distinct stage labels', () => {
  const local = task({ status: 'upload_pending', source: { type: 'bt' }, download: { status: 'complete' } })
  assert.equal(presentTaskProgress(local, 'download').label, '本地文件')
  assert.equal(presentTaskProgress(local, 'download').message, '本地文件已就绪')
  assert.equal(presentTaskProgress(task({ ...local, status: 'canceled', upload: { uploaded_bytes: 0, status: 'canceled' } })).stage, 'upload')
  const failed = task({ status: 'upload_failed', result: { error_stage: 'save' }, upload: { uploaded_bytes: 200, total_bytes: 200 } })
  assert.equal(presentTaskProgress(failed).stage, 'saving')
  assert.equal(presentTaskProgress(failed).percentage, undefined)
  assert.equal(presentTaskProgress(failed).tone, 'danger')
})

test('completion is explicit but does not fabricate missing byte measurements', () => {
  const known = presentTaskProgress(task({ status: 'completed', upload: { total_bytes: 200, uploaded_bytes: 200 } }))
  assert.equal(known.message, '已完成')
  assert.equal(known.percentage, 100)
  assert.equal(known.tone, 'success')
  const unknown = presentTaskProgress(task({ status: 'completed', upload: { total_bytes: 0, uploaded_bytes: 200, progress: 100 } }))
  assert.equal(unknown.message, '已完成')
  assert.equal(unknown.percentage, undefined)
  assert.equal(unknown.bytesText, '200 B · 总量未知')
})

test('percentages are bounded and invalid telemetry cannot leak NaN, Infinity, or a fake ETA', () => {
  for (const done of [-10, NaN, Infinity]) {
    const presentation = presentTaskProgress(task({ status: 'downloading', download: { completed_bytes: done, speed: NaN } }))
    assert.equal(presentation.percentage, 0)
    assert.equal(presentation.bytesText, '0 B / 100 B')
    assert.equal(presentation.speedText, '0 B/s')
    assert.equal(presentation.etaText, undefined)
  }
  const near = presentTaskProgress(task({ status: 'downloading', download: { total_bytes: 10000, completed_bytes: 9999 } }))
  assert.equal(near.percentage, 99.9, 'do not round an unfinished transfer up to 100%')
  const over = presentTaskProgress(task({ status: 'downloading', download: { completed_bytes: 120 } }))
  assert.equal(over.percentage, 100)
  assert.equal(over.bytesText, '120 B / 100 B', 'do not rewrite measured counters')
  assert.equal(over.etaText, '剩余 0 秒')
  for (const speed of [0, -1, Infinity]) {
    const presentation = presentTaskProgress(task({ status: 'uploading', upload: { speed } }))
    assert.equal(presentation.speedText, '0 B/s')
    assert.equal(presentation.etaText, undefined)
  }
})

test('canceled tasks select the last transfer without showing live telemetry', () => {
  const download = presentTaskProgress(task({ status: 'canceled', upload: { uploaded_bytes: 0 } }))
  assert.equal(download.stage, 'download')
  const upload = presentTaskProgress(task({ status: 'canceled', result: { error_stage: 'upload' }, upload: { uploaded_bytes: 0 } }))
  assert.equal(upload.stage, 'upload')
  assert.equal(upload.speedText, undefined)
})

test('BT protection includes legacy hashes and supersedes the ordinary retention badge', () => {
  for (const source of [{ type: 'bt' }, { type: 'BT' }, { type: 'local', bt_hash: 'legacy-hash' }]) {
    for (const keep_local_file of [false, true]) {
      const badges = presentTaskStatus(task({ source, keep_local_file })).badges
      assert.equal(badges.length, 1)
      assert.equal(badges[0].key, 'retention')
      assert.equal(badges[0].label, 'BT 做种保护')
      assert.match(badges[0].description, /强制保留/)
      assert.match(badges[0].description, /不代表当前正在做种/)
    }
  }
  assert.deepEqual(presentTaskStatus(task()).badges, [])
  const retained = presentTaskStatus(task({ keep_local_file: true })).badges
  assert.equal(retained.length, 1)
  assert.equal(retained[0].label, '保留本地文件')
})

test('pause badges only appear where scheduling is supported and coexist with retention', () => {
  for (const status of ['download_failed', 'upload_failed', 'completed', 'canceled']) {
    assert.deepEqual(presentTaskStatus(task({ status, paused: true })).badges, [])
  }
  const badges = presentTaskStatus(task({ status: 'saving', paused: true, source: { type: 'bt' } })).badges
  assert.deepEqual(badges.map(badge => badge.key), ['scheduling', 'retention'])
})

const capabilities = [
  // status, may pause scheduling, may cancel, may retry, may delete
  ['queued', true, true, false, true],
  ['downloading', true, true, false, false],
  ['download_completed', true, false, false, true],
  ['upload_pending', true, true, false, true],
  ['uploading', true, true, false, false],
  ['saving', true, true, false, false],
  ['download_failed', false, true, true, true],
  ['upload_failed', false, true, true, true],
  ['completed', false, false, true, true],
  ['canceled', false, false, true, true],
]

for (const [status, scheduling, cancel, retry, deletion] of capabilities) {
  test(`${status}: action permissions follow the existing task contract`, () => {
    for (const paused of [false, true]) {
      const actions = presentTaskActions(task({ status, paused }))
      const byName = Object.fromEntries(actions.map(item => [item.action, item]))
      assert.equal(byName.detail.disabled, false)
      assert.equal(Boolean(byName.pause), scheduling && !paused)
      assert.equal(Boolean(byName.resume), scheduling && paused)
      assert.equal(byName.cancel.disabled, !cancel)
      assert.equal(byName.retry.disabled, !retry)
      assert.equal(byName.delete.disabled, !deletion)
      assert.equal(byName.retry.label, status === 'completed' ? '重新上传' : '重试任务')
      assert.equal(byName.delete.label, '删除任务')
    }
  })
}

test('busy disables all actions; detail visibility is optional', () => {
  for (const [status] of capabilities) {
    for (const paused of [false, true]) {
      const source = task({ status, paused })
      assert.ok(presentTaskActions(source, { busy: true }).every(item => item.disabled))
      const withoutDetail = presentTaskActions(source, { showDetail: false })
      assert.ok(withoutDetail.every(item => item.action !== 'detail'))
      assert.deepEqual(withoutDetail, presentTaskActions(source).filter(item => item.action !== 'detail'))
    }
  }
})

test('action wording makes scheduling, re-upload and deletion semantics explicit', () => {
  const queued = presentTaskActions(task())
  assert.equal(queued.find(item => item.action === 'pause').label, '暂停调度')
  assert.match(queued.find(item => item.action === 'pause').description, /不会中断/)
  assert.equal(presentTaskActions(task({ paused: true })).find(item => item.action === 'resume').label, '恢复调度')
  const completed = presentTaskActions(task({ status: 'completed' }))
  assert.equal(completed.find(item => item.action === 'retry').label, '重新上传')
  const deletion = completed.find(item => item.action === 'delete')
  assert.equal(deletion.label, '删除任务')
  assert.match(deletion.description, /本地文件.*保留文件与做种保护策略/)
  assert.doesNotMatch(deletion.description, /仅.*记录|只.*记录/)
})

test('presenters are pure and do not mutate the task or share mutable output', () => {
  function freeze(value) {
    if (value && typeof value === 'object') {
      Object.values(value).forEach(freeze)
      Object.freeze(value)
    }
    return value
  }
  const source = freeze(task({ status: 'downloading', paused: true, source: { type: 'bt' } }))
  const before = JSON.stringify(source)
  presentTaskProgress(source)
  presentTaskStatus(source).badges.pop()
  presentTaskActions(source).pop()
  assert.equal(JSON.stringify(source), before)
  assert.equal(presentTaskStatus(source).badges.length, 2)
  assert.equal(presentTaskActions(source).length, 5)
})
