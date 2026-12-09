<template>
  <section class="glass-panel header-card">
    <div class="header-copy">
      <p v-if="eyebrow" class="header-eyebrow">{{ eyebrow }}</p>
      <h1 class="page-title">{{ title }}</h1>
      <p v-if="subtitle" class="page-subtitle">{{ subtitle }}</p>
    </div>
    <div v-if="$slots.default" class="header-extra">
      <slot />
    </div>
  </section>
</template>

<script setup lang="ts">
defineProps<{
  title: string
  subtitle: string
  eyebrow?: string
}>()
</script>

<style scoped>
.header-card {
  display: flex;
  justify-content: space-between;
  gap: 16px;
  align-items: center;
  padding: 16px;
  min-width: 0;
}

.header-copy {
  flex: 1;
  min-width: 0;
  overflow-wrap: anywhere;
}

.header-eyebrow {
  margin: 0 0 4px;
  color: var(--text-subtle);
  font-size: 12px;
  font-weight: 600;
  line-height: 1.5;
}

.header-extra {
  display: flex;
  align-items: center;
  gap: 16px;
  flex-wrap: wrap;
  min-width: 0;
  max-width: 100%;
}

.header-extra :deep(.el-button + .el-button) {
  margin-left: 0;
}

@media (max-width: 768px) {
  .header-card {
    flex-direction: column;
    align-items: stretch;
  }
  .header-extra {
    width: 100%;
    justify-content: flex-start;
  }

  .header-extra > :deep(*) {
    min-width: 0;
    max-width: 100%;
    flex-wrap: wrap;
  }

  .header-extra :deep(.el-button) {
    flex-wrap: nowrap;
    height: auto;
    min-height: 40px;
    max-width: 100%;
    white-space: normal;
  }

  .header-extra :deep(.el-button > span) {
    min-width: 0;
    white-space: normal;
    overflow-wrap: anywhere;
    line-height: 1.5;
  }
}
</style>

