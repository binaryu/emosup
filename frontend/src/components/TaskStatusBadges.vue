<template>
  <div class="task-status-badges">
    <StatusTag :status="presentation.status" />
    <el-tag
      v-for="badge in presentation.badges"
      :key="badge.key"
      :type="badge.tone"
      size="small"
      effect="plain"
      :title="badge.description"
      :aria-label="`${badge.label}：${badge.description}`"
    >{{ badge.label }}</el-tag>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import StatusTag from '@/components/StatusTag.vue'
import type { Task } from '@/types/api'
import { presentTaskStatus } from '@/utils/task-presentation'

const props = defineProps<{ task: Task }>()
const presentation = computed(() => presentTaskStatus(props.task))
</script>

<style scoped>
.task-status-badges {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  min-width: 0;
}
.task-status-badges :deep(.el-tag) {
  max-width: 100%;
  height: auto;
  min-height: var(--el-tag-height);
  padding-block: 2px;
  white-space: normal;
  overflow-wrap: anywhere;
  border-radius: var(--el-border-radius-small);
}
</style>
