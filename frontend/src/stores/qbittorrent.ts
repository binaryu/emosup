import { defineStore } from 'pinia'
import { ref } from 'vue'
import type { QBittorrentFile, QBittorrentTorrent, ScanSession } from '@/types/api'
import { apiFetch, apiGet, apiSend, parseApiResponse } from '@/utils/api'
import { useScanStore } from '@/stores/scans'

export const useQBittorrentStore = defineStore('qbittorrent', () => {
  const torrents = ref<QBittorrentTorrent[]>([])
  const loading = ref(false)
  const loadError = ref('')
  let generation = 0
  let controller: AbortController | undefined
  let flight: Promise<void> | undefined
  let flightGeneration = -1

  function invalidate() {
    generation++
    controller?.abort()
  }
  function fetchTorrents(): Promise<void> {
    if (flight) {
      if (flightGeneration === generation) return flight
      const requestedGeneration = generation
      return flight.catch(() => {}).then(() => {
        if (generation === requestedGeneration) return fetchTorrents()
      })
    }
    const version = generation
    flightGeneration = version
    controller = new AbortController()
    loading.value = true
    flight = (async () => {
      try {
        const data = await parseApiResponse<QBittorrentTorrent[]>(await apiFetch('/api/qbittorrent/torrents', { signal: controller!.signal }))
        if (version !== generation) return
        torrents.value = data
        loadError.value = ''
      } catch (error) {
        if (version !== generation) return
        loadError.value = error instanceof Error ? error.message : '刷新失败'
        throw error
      } finally {
        loading.value = false
        flight = undefined
        controller = undefined
      }
    })()
    return flight
  }
  async function addTorrents(urls: string[]) {
    // Acknowledgement only: never retry POST because a later refresh fails.
    const result = await apiSend<{ submitted: number }>('/api/qbittorrent/torrents', 'POST', { urls })
    invalidate()
    return result
  }
  async function pause(hashes: string[]) {
    await apiSend('/api/qbittorrent/torrents/pause', 'POST', { hashes })
    invalidate()
  }
  async function resume(hashes: string[]) {
    await apiSend('/api/qbittorrent/torrents/resume', 'POST', { hashes })
    invalidate()
  }
  async function remove(hashes: string[], deleteFiles = false) {
    if (deleteFiles) throw new Error('仅支持移除种子，不删除数据')
    await apiSend('/api/qbittorrent/torrents', 'DELETE', { hashes, delete_files: false })
    invalidate()
  }
  return {
    torrents, loading, loadError, invalidate, fetchTorrents, addTorrents, pause, resume, remove,
    fetchFiles: (hash: string) => apiGet<QBittorrentFile[]>(`/api/qbittorrent/torrents/${encodeURIComponent(hash)}/files`),
    checkPath: (hash: string) => apiGet<{ remote_path: string; local_path: string }>(`/api/qbittorrent/torrents/${encodeURIComponent(hash)}/path`),
    async testConnection() {
      const data = await apiSend<{ ok: boolean }>('/api/qbittorrent/test', 'POST')
      if (!data.ok) throw new Error('qBittorrent 连接失败')
      return true
    },
    async scanTorrent(hash: string, tmdbId: number, videoType: 'tv' | 'movie', fileIndices?: number[]) {
      if (!Number.isSafeInteger(tmdbId) || tmdbId <= 0) throw new Error('TMDB ID 必须为正整数')
      const scan = await apiSend<ScanSession>(`/api/qbittorrent/torrents/${encodeURIComponent(hash)}/scan`, 'POST', {
        tmdb_id: tmdbId, video_type: videoType,
        ...(fileIndices?.length ? { file_indices: fileIndices } : {}),
      })
      useScanStore().receiveScan(scan)
      return scan
    },
  }
})
