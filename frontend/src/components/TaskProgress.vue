<template>
  <div class="task-progress" :class="`task-progress--${progress.tone}`">
    <div class="task-progress__header">
      <span class="task-progress__stage">{{ progress.label }}</span>
      <span>
        {{ progress.message }}<template v-if="progress.percentage !== undefined"> · {{ progress.percentage }}%</template>
      </span>
    </div>
    <el-progress
      v-if="progress.percentage !== undefined"
      :percentage="progress.percentage"
      :stroke-width="6"
      :show-text="false"
      color="var(--task-progress-color)"
      :aria-label="`${progress.label}进度`"
    />
    <div v-if="progress.bytesText" class="task-progress__metrics">
      <span>{{ progress.bytesText }}</span>
      <span v-if="progress.speedText">
        {{ progress.speedText }}<template v-if="progress.etaText"> · {{ progress.etaText }}</template>
      </span>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { Task } from '@/types/api'
import { presentTaskProgress, type TaskProgressStage } from '@/utils/task-presentation'

const props = defineProps<{ task: Task; stage?: TaskProgressStage }>()
const progress = computed(() => presentTaskProgress(props.task, props.stage))
</script>

<style scoped>
.task-progress {
  --task-progress-color: var(--color-info);
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
  font-size: 12px;
  color: var(--text-subtle);
}
.task-progress--primary { --task-progress-color: var(--brand); }
.task-progress--success { --task-progress-color: var(--color-success); }
.task-progress--warning { --task-progress-color: var(--color-warning); }
.task-progress--danger { --task-progress-color: var(--color-danger); }
.task-progress__header,
.task-progress__metrics {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 4px 12px;
  overflow-wrap: anywhere;
  font-variant-numeric: tabular-nums;
}
.task-progress__stage { color: var(--text-main); font-weight: 500; }
.task-progress :deep(.el-progress-bar__outer) { background: var(--line-soft); }
.task-progress :deep(.el-progress-bar__outer),
.task-progress :deep(.el-progress-bar__inner) { border-radius: var(--el-border-radius-small); }
</style>
