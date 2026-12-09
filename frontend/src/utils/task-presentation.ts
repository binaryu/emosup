import type { Task } from '@/types/api'
import { computeETA, formatBytes, formatETA, formatSpeed } from '@/utils/format'
import { canCancel, canPauseScheduling, canRetry, isActive } from '@/utils/task'

export type TaskProgressStage = 'download' | 'upload'
export type TaskAction = 'detail' | 'pause' | 'resume' | 'cancel' | 'retry' | 'delete'
export type TaskPresentationTone = 'primary' | 'success' | 'warning' | 'danger' | 'info'

export interface TaskProgressPresentation {
  stage?: TaskProgressStage | 'saving'
  label: string
  message: string
  tone: TaskPresentationTone
  /** Absent when there is no measured total (or no transfer to display). */
  percentage?: number
  bytesText?: string
  speedText?: string
  etaText?: string
}

export interface TaskBadgePresentation {
  key: 'scheduling' | 'retention'
  label: string
  description: string
  tone: TaskPresentationTone
}

export interface TaskStatusPresentation {
  /** Render through StatusTag so its labels and colors stay shared. */
  status: Task['status']
  badges: TaskBadgePresentation[]
}

export interface TaskActionPresentation {
  action: TaskAction
  label: string
  description: string
  tone: TaskPresentationTone
  disabled: boolean
}

function currentTransferStage(task: Task): TaskProgressStage | undefined {
  switch (task.status) {
    case 'queued':
    case 'downloading':
    case 'download_failed':
    case 'download_completed':
      return 'download'
    case 'upload_pending':
    case 'uploading':
    case 'saving':
    case 'upload_failed':
    case 'completed':
      return 'upload'
    case 'canceled':
      return ['complete', 'completed'].includes(task.download.status) ||
        ['upload', 'save', 'saving'].includes(task.result.error_stage) ||
        ['uploading', 'uploaded', 'saving', 'completed', 'failed'].includes(task.upload.status) ||
        task.upload.uploaded_bytes > 0 ? 'upload' : 'download'
    default:
      return undefined
  }
}

function phasePresentation(task: Task, stage: TaskProgressStage): Pick<TaskProgressPresentation, 'message' | 'tone'> {
  if (task.status === 'canceled') return { message: '已取消', tone: 'info' }
  if (stage === 'download') {
    switch (task.status) {
      case 'queued': return { message: '排队等待下载', tone: 'warning' }
      case 'downloading': return { message: '下载中', tone: 'primary' }
      case 'download_failed': return { message: '下载失败', tone: 'danger' }
      case 'download_completed': return { message: '下载完成，等待上传', tone: 'success' }
      case 'upload_pending':
      case 'uploading':
      case 'saving':
      case 'upload_failed':
      case 'completed':
        return { message: ['local', 'bt'].includes(task.source.type) ? '本地文件已就绪' : '下载完成', tone: 'success' }
    }
  } else {
    switch (task.status) {
      case 'queued':
      case 'downloading':
      case 'download_failed':
      case 'download_completed':
      case 'upload_pending':
        return { message: '等待上传', tone: 'warning' }
      case 'uploading': return { message: '上传中', tone: 'primary' }
      case 'saving': return { message: '上传结束，等待保存确认', tone: 'warning' }
      case 'upload_failed': return { message: task.result.error_stage === 'save' ? '上传结束，转存确认失败' : '上传失败', tone: 'danger' }
      case 'completed': return { message: '已完成', tone: 'success' }
    }
  }
  return { message: '状态未知', tone: 'info' }
}

const nonNegative = (value: number): number => Number.isFinite(value) && value > 0 ? value : 0

export function presentTaskProgress(task: Task, stage?: TaskProgressStage): TaskProgressPresentation {
  // Saving is a confirmation step, not another byte transfer. A detail view may
  // explicitly request the upload snapshot, but the default must not imply success.
  if (!stage && task.status === 'saving') {
    return { stage: 'saving', label: '转存确认', message: '等待确认', tone: 'warning' }
  }
  if (!stage && task.status === 'upload_failed' && task.result.error_stage === 'save') {
    return { stage: 'saving', label: '转存确认', message: '保存失败，可重试任务', tone: 'danger' }
  }
  const selected = stage ?? currentTransferStage(task)
  if (!selected) return { label: '任务', message: '状态未知', tone: 'info' }

  const transfer = selected === 'download' ? task.download : task.upload
  const done = nonNegative(selected === 'download' ? task.download.completed_bytes : task.upload.uploaded_bytes)
  const total = nonNegative(transfer.total_bytes)
  const speed = nonNegative(transfer.speed)
  // paused means scheduling is paused; an in-flight transfer still has live telemetry.
  const executing = task.status === (selected === 'download' ? 'downloading' : 'uploading')
  const eta = executing ? computeETA(done, total, speed) : undefined

  return {
    stage: selected,
    label: selected === 'download' ? (['local', 'bt'].includes(task.source.type) ? '本地文件' : '下载') : '上传',
    ...phasePresentation(task, selected),
    // Byte counts are authoritative. Never infer a denominator from source size,
    // progress, or done bytes, even when the task reports completion.
    percentage: total > 0 ? (done >= total ? 100 : Math.min(99.9, Math.round(done / total * 1000) / 10)) : undefined,
    bytesText: total > 0 ? `${formatBytes(done)} / ${formatBytes(total)}` : `${formatBytes(done)} · 总量未知`,
    speedText: executing ? formatSpeed(speed) : undefined,
    etaText: eta !== undefined && Number.isFinite(eta) ? `剩余 ${formatETA(eta)}` : undefined,
  }
}

export function presentTaskStatus(task: Task): TaskStatusPresentation {
  const badges: TaskBadgePresentation[] = []
  if (task.paused && canPauseScheduling(task.status)) {
    badges.push({
      key: 'scheduling',
      label: isActive(task.status) ? '调度已暂停 · 当前执行不中断' : '调度已暂停',
      description: '仅阻止后续执行，不会中断正在传输或保存的任务。',
      tone: 'warning',
    })
  }
  // Include legacy BT tasks whose source type or keep flag was not populated.
  const btProtected = task.source.type.toLowerCase() === 'bt' || Boolean(task.source.bt_hash)
  if (btProtected || task.keep_local_file) {
    badges.push({
      key: 'retention',
      label: btProtected ? 'BT 做种保护' : '保留本地文件',
      description: btProtected
        ? 'BT 来源文件强制保留，供做种使用；此标记不代表当前正在做种。'
        : '任务完成或删除时保留本地文件。',
      tone: btProtected ? 'info' : 'warning',
    })
  }
  return { status: task.status, badges }
}

export function presentTaskActions(
  task: Task,
  options: { busy?: boolean; showDetail?: boolean } = {},
): TaskActionPresentation[] {
  const actions: TaskActionPresentation[] = []
  const busy = Boolean(options.busy)
  if (options.showDetail !== false) {
    actions.push({ action: 'detail', label: '详情', description: '查看任务详情', tone: 'primary', disabled: busy })
  }
  if (canPauseScheduling(task.status)) {
    actions.push({
      action: task.paused ? 'resume' : 'pause',
      label: task.paused ? '恢复调度' : '暂停调度',
      description: task.paused ? '允许后续阶段继续调度执行。' : '仅暂停后续调度，不会中断正在传输或保存的任务。',
      tone: task.paused ? 'primary' : 'warning',
      disabled: busy,
    })
  }
  actions.push(
    {
      action: 'cancel', label: '取消任务', description: '取消当前任务。', tone: 'danger',
      disabled: busy || !canCancel(task.status),
    },
    {
      action: 'retry', label: task.status === 'completed' ? '重新上传' : '重试任务',
      description: task.status === 'completed' ? '将已完成任务重新入队上传。' : '将任务重新入队重试。',
      tone: 'warning', disabled: busy || !canRetry(task.status),
    },
    {
      action: 'delete', label: '删除任务',
      description: isActive(task.status)
        ? '执行中的任务不能删除，请先取消任务。'
        : '删除任务；本地文件是否清理由保留文件与做种保护策略决定。',
      tone: 'danger', disabled: busy || isActive(task.status),
    },
  )
  return actions
}
