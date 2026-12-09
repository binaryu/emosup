import type { Task, TaskStatus } from '@/types/api'

export const canRetry = (status: TaskStatus) => ['canceled', 'download_failed', 'upload_failed', 'completed'].includes(status)
export const canCancel = (status: TaskStatus) => ['queued', 'downloading', 'upload_pending', 'uploading', 'saving', 'download_failed', 'upload_failed'].includes(status)
export const isActive = (status: TaskStatus) => ['downloading', 'uploading', 'saving'].includes(status)
export const canPauseScheduling = (status: TaskStatus) => ['queued', 'downloading', 'download_completed', 'upload_pending', 'uploading', 'saving'].includes(status)
export const needsLocalFile = (status: string) => ['queued', 'downloading', 'download_completed', 'upload_pending', 'uploading', 'saving'].includes(status)
export const isTerminal = (status: TaskStatus) => ['completed', 'canceled', 'download_failed', 'upload_failed'].includes(status)

export interface LiveTaskEvent {
  task_id: string
  status?: string
  retry_count?: number
  updated_at?: string
  dl_prog?: number
  dl_speed?: number
  dl_done?: number
  dl_total?: number
  ul_prog?: number
  ul_speed?: number
  ul_done?: number
  ul_total?: number
}

export interface TaskPatch {
  retry: number
  at: string
  status: TaskStatus
  download?: Partial<Task['download']>
  upload?: Partial<Task['upload']>
}

// Go timestamps carry nanoseconds; Date alone would equate distinct writes
// within one millisecond. No browser receipt time is a server revision.
export function compareTime(a: string, b: string): number {
  const millis = Date.parse(a) - Date.parse(b)
  if (millis !== 0) return Number.isFinite(millis) ? millis : 0
  const nanos = (value: string) => Number((value.match(/\.(\d+)/)?.[1] ?? '').padEnd(9, '0').slice(3, 9))
  return nanos(a) - nanos(b)
}

export function patchFromEvent(event: LiveTaskEvent): TaskPatch | undefined {
  if (!event.updated_at || !Number.isFinite(Date.parse(event.updated_at)) ||
      !Number.isInteger(event.retry_count) || event.retry_count! < 0) return
  const base = { retry: event.retry_count!, at: event.updated_at }
  if (event.status === 'downloading') {
    const values = [event.dl_prog, event.dl_speed, event.dl_done, event.dl_total]
    if (!values.every(n => typeof n === 'number' && Number.isFinite(n) && n >= 0)) return
    return { ...base, status: 'downloading', download: {
      status: 'active', progress: event.dl_prog, speed: event.dl_speed,
      completed_bytes: event.dl_done, total_bytes: event.dl_total,
    } }
  }
  if (event.status === 'uploading' && event.ul_total! > 0) {
    const values = [event.ul_prog, event.ul_speed, event.ul_done, event.ul_total]
    if (!values.every(n => typeof n === 'number' && Number.isFinite(n) && n >= 0)) return
    return { ...base, status: 'uploading', upload: {
      status: 'uploading', progress: event.ul_prog, speed: event.ul_speed,
      uploaded_bytes: event.ul_done, total_bytes: event.ul_total,
    } }
  }
}

export function applyTaskPatch(task: Task, patch?: TaskPatch): Task {
  if (!patch || patch.retry !== task.retry_count || compareTime(patch.at, task.updated_at) <= 0 || isTerminal(task.status)) return task
  // An old phase cannot revive after upload/save has begun in this attempt.
  if (task.status === 'saving' || (patch.status === 'downloading' && ['download_completed', 'upload_pending', 'uploading'].includes(task.status))) return task
  return {
    ...task,
    status: patch.status,
    download: patch.download ? { ...task.download, ...patch.download } : task.download,
    upload: patch.upload ? { ...task.upload, ...patch.upload } : task.upload,
  }
}

export function mergeTaskSnapshot(current: Task | undefined | null, incoming: Task, patch?: TaskPatch): Task {
  const stale = current && (incoming.retry_count < current.retry_count ||
    (incoming.retry_count === current.retry_count && compareTime(incoming.updated_at, current.updated_at) < 0))
  return applyTaskPatch(stale ? current : incoming, patch)
}
