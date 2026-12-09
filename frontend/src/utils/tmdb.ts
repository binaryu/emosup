import { apiFetch, parseApiResponse } from '@/utils/api'

export type TMDBType = '' | 'tv' | 'movie'
export function positiveTMDBId(value: unknown): number | undefined {
  if (typeof value !== 'string' && typeof value !== 'number') return undefined
  if (!/^\d+$/.test(String(value).trim())) return undefined
  const id = Number(value)
  return Number.isSafeInteger(id) && id > 0 ? id : undefined
}

/** Invalidate even when the transport cannot cancel an already resolved response. */
export function requestGeneration() {
  let version = 0
  return {
    next() { const current = ++version; return () => current === version },
    invalidate() { ++version },
  }
}

export interface TMDBResult { tmdb_id: number; title: string; year?: string; media_type: 'tv' | 'movie' }
export async function searchTMDB(query: string, type: TMDBType, signal?: AbortSignal): Promise<TMDBResult[]> {
  const types: Array<'tv' | 'movie'> = type ? [type] : ['tv', 'movie']
  const groups = await Promise.all(types.map(async media_type => {
    const response = await apiFetch(`/api/tmdb/search?query=${encodeURIComponent(query.trim())}&type=${media_type}`, { signal })
    if (!response.ok) throw new Error('TMDB 搜索失败，请重试或手填 ID')
    const rows = await parseApiResponse<TMDBResult[]>(response)
    return rows.filter(row => positiveTMDBId(row.tmdb_id)).map(row => ({
      tmdb_id: Number(row.tmdb_id), title: row.title, year: row.year, media_type,
    }))
  }))
  return groups.flat()
}

export function parseBrowseQuery(query: Record<string, unknown>) {
  return {
    source: query.source === 'local' ? 'local' as const : 'openlist' as const,
    path: typeof query.path === 'string' && query.path.startsWith('/') ? query.path : '/',
    tmdb: positiveTMDBId(query.tmdb),
    type: (query.type === 'tv' || query.type === 'movie' ? query.type : '') as TMDBType,
  }
}
