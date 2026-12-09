<template>
  <div class="task-actions" :aria-busy="busy" @click.stop>
    <template v-if="compact">
      <el-button
        v-if="detailAction"
        link
        size="small"
        :type="detailAction.tone"
        :disabled="detailAction.disabled"
        :title="detailAction.description"
        @click.stop="dispatch(detailAction.action)"
      >{{ detailAction.label }}</el-button>
      <el-popover
        v-model:visible="menuOpen"
        placement="bottom-end"
        :width="180"
        trigger="click"
        :disabled="busy"
        :teleported="true"
      >
        <template #reference>
          <el-button link size="small" :disabled="busy" :aria-expanded="menuOpen" @click.stop>管理</el-button>
        </template>
        <div class="task-actions__menu" role="group" aria-label="任务管理" @click.stop>
          <el-button
            v-for="item in managementActions"
            :key="item.action"
            text
            size="small"
            :type="item.tone"
            :disabled="item.disabled"
            :title="item.description"
            @click.stop="dispatch(item.action)"
          >{{ item.label }}</el-button>
        </div>
      </el-popover>
    </template>
    <template v-else>
      <el-button
        v-for="item in actions"
        :key="item.action"
        plain
        :type="item.tone"
        :disabled="item.disabled"
        :title="item.description"
        @click.stop="dispatch(item.action)"
      >{{ item.label }}</el-button>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { Task } from '@/types/api'
import { presentTaskActions, type TaskAction } from '@/utils/task-presentation'

const props = withDefaults(defineProps<{
  task: Task
  busy?: boolean
  compact?: boolean
  showDetail?: boolean
}>(), { busy: false, compact: true, showDetail: true })
const emit = defineEmits<{ action: [action: TaskAction] }>()

const menuOpen = ref(false)
const actions = computed(() => presentTaskActions(props.task, { busy: props.busy, showDetail: props.showDetail }))
const detailAction = computed(() => actions.value.find(item => item.action === 'detail'))
const managementActions = computed(() => actions.value.filter(item => item.action !== 'detail'))

function dispatch(action: TaskAction) {
  // Recheck current capabilities in case the task changed while the menu was open.
  if (!actions.value.some(item => item.action === action && !item.disabled)) return
  menuOpen.value = false
  emit('action', action)
}

watch([() => props.task.id, () => props.busy, () => props.compact], () => { menuOpen.value = false })
</script>

<style scoped>
.task-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}
.task-actions__menu {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.task-actions :deep(.el-button),
.task-actions__menu :deep(.el-button) {
  margin-left: 0;
  border-radius: var(--el-border-radius-base);
}
.task-actions__menu :deep(.el-button) {
  width: 100%;
  justify-content: flex-start;
}
</style>
