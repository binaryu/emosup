const localBase = 'http://emosup.invalid'
const returnPaths = new Set(['/browse', '/bt', '/scans', '/tasks', '/cache'])
const states = new Set(['queued', 'downloading', 'download_completed', 'download_failed', 'upload_pending', 'uploading', 'saving', 'upload_failed', 'completed', 'canceled'])
const text = (value: unknown) => typeof value === 'string' ? value : ''

export function safeReturnTo(value: unknown, fallback = '/tasks'): string {
  if (typeof value !== 'string' || !value.startsWith('/') || value.length > 8000) return fallback
  try {
    const url = new URL(value, localBase)
    if (url.origin === localBase && returnPaths.has(url.pathname)) return url.pathname + url.search + url.hash
  } catch { /* malformed route */ }
  return fallback
}

export function scanLocation(scanId: string, from = '/browse'): string {
  return `/scans?${new URLSearchParams({ scan: scanId, from: safeReturnTo(from, '/browse') })}`
}

export function taskDetailLocation(taskId: string, from = '/tasks'): string {
  return `/tasks/${encodeURIComponent(taskId)}?${new URLSearchParams({ from: safeReturnTo(from) })}`
}

export interface QueueContext { status?: string; page?: number; view?: 'table' | 'card'; scan?: string; ids?: string[] }
export function taskQueueLocation(context: QueueContext = {}): string {
  const query = new URLSearchParams()
  if (context.status) query.set('status', context.status)
  if (context.page && context.page > 1) query.set('page', String(context.page))
  if (context.view) query.set('view', context.view)
  if (context.scan) query.set('scan', context.scan)
  if (context.ids?.length) {
    const ids = [...new Set(context.ids)].join(',')
    // ponytail: use a short URL for small manual batches; large batches open
    // the full queue. Scanned batches use scan IDs and have no URL-size ceiling.
    if (context.ids.length <= 100 && encodeURIComponent(ids).length <= 6000) query.set('ids', ids)
  }
  return `/tasks${query.size ? `?${query}` : ''}`
}

export function parseQueueQuery(query: Record<string, unknown>) {
  const status = text(query.status)
  const scan = text(query.scan)
  const rawIDs = text(query.ids)
  const ids = rawIDs ? [...new Set(rawIDs.split(',').map(id => id.trim()))] : []
  const rawPage = text(query.page)
  const page = rawPage ? Number(rawPage) : 1
  const view = query.view === 'table' || query.view === 'card' ? query.view : undefined
  let error = ''
  if (status && status.split(',').some(value => !states.has(value))) error = '状态筛选参数无效'
  if (!Number.isSafeInteger(page) || page < 1 || page > 1_000_000) error = '页码无效'
  if (scan.length > 128 || rawIDs.length > 6000 || ids.length > 100 || ids.some(id => !id || id.length > 128)) error = '批次筛选参数无效'
  if (['status', 'scan', 'ids', 'page'].some(key => query[key] != null && typeof query[key] !== 'string')) error = '筛选参数不能重复'
  return { status, scan, ids, page, view, error } satisfies QueueContext & { error: string }
}
