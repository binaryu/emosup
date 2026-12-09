import type { QBittorrentFile, QBittorrentTorrent } from '@/types/api'
import { isVideoFile } from '@/utils/media'

export function isPaused(row: Pick<QBittorrentTorrent, 'state'>) {
  return ['pausedUP', 'pausedDL', 'stoppedUP', 'stoppedDL'].includes(row.state)
}
export function isSeeding(row: Pick<QBittorrentTorrent, 'state' | 'progress'>) {
  return row.progress >= 1 && ['uploading', 'stalledUP', 'forcedUP'].includes(row.state)
}
export function torrentStateLabel(row: Pick<QBittorrentTorrent, 'state' | 'progress'>) {
  if (isPaused(row)) return '已暂停'
  const labels: Record<string, string> = {
    error: '错误', missingFiles: '文件缺失', uploading: '做种中', stalledUP: '做种中（等待连接）',
    forcedUP: '强制做种', downloading: '下载中', forcedDL: '强制下载', stalledDL: '等待下载',
    queuedDL: '排队下载', queuedUP: '排队做种', checkingUP: '校验中', checkingDL: '校验中',
    checkingResumeData: '校验恢复数据', metaDL: '获取元数据', forcedMetaDL: '强制获取元数据',
    allocating: '分配空间', moving: '移动文件中', unknown: '未知',
  }
  return labels[row.state] || row.state || '未知'
}
export function canScanTorrent(row: Pick<QBittorrentTorrent, 'state' | 'progress'>) {
  return row.progress >= 1 && !row.state.startsWith('checking') && !['error', 'missingFiles', 'moving'].includes(row.state)
}
export function canSelectFile(file: QBittorrentFile) {
  return Number.isInteger(file.index) && file.index >= 0 && file.size > 0 && file.priority > 0 && file.progress >= 1 && isVideoFile(file.name)
}
export function fileStateLabel(file: QBittorrentFile) {
  if (file.priority === 0) return '已跳过'
  return file.progress >= 1 ? '已完成' : '未完成'
}
