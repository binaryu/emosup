<template>
  <div class="tmdb-picker">
    <el-form-item label="搜索影片 (TMDB)">
      <el-input v-model="query" :disabled="disabled" placeholder="剧名 / 电影名" clearable @keyup.enter="search">
        <template #append><el-button :loading="loading" :disabled="disabled" @click="search">搜索</el-button></template>
      </el-input>
    </el-form-item>
    <el-alert v-if="error" :title="error" type="warning" :closable="false" />
    <div v-if="results.length" class="tmdb-results">
      <el-button v-for="item in results" :key="`${item.media_type}-${item.tmdb_id}`" :disabled="disabled" :type="positiveTMDBId(id) === item.tmdb_id && type === item.media_type ? 'primary' : 'default'" plain @click="select(item)">
        {{ item.title }} · {{ item.year || '未知年份' }} · {{ item.media_type === 'movie' ? '电影' : '剧集' }} · #{{ item.tmdb_id }}
      </el-button>
    </div>
    <el-form-item label="TMDB ID" :error="id !== '' && !positiveTMDBId(id) ? '请输入正整数 TMDB ID' : ''">
      <el-input v-model="id" :disabled="disabled" inputmode="numeric" placeholder="可直接手填正整数 ID" clearable />
    </el-form-item>
    <el-form-item label="视频类型">
      <el-select v-model="type" :disabled="disabled" style="width: 100%">
        <el-option v-if="allowAuto" label="自动" value="" />
        <el-option label="剧集" value="tv" />
        <el-option label="电影" value="movie" />
      </el-select>
    </el-form-item>
  </div>
</template>

<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import { positiveTMDBId, requestGeneration, searchTMDB, type TMDBResult, type TMDBType } from '@/utils/tmdb'
const props = withDefaults(defineProps<{ allowAuto?: boolean; active?: boolean; disabled?: boolean }>(), { active: true })
const id = defineModel<string>('id', { required: true })
const type = defineModel<TMDBType>('type', { required: true })
const query = defineModel<string>('query', { default: '' })
const results = ref<TMDBResult[]>([])
const loading = ref(false)
const error = ref('')
const generation = requestGeneration()
let controller: AbortController | undefined
function invalidate() {
  generation.invalidate()
  controller?.abort()
  loading.value = false
  results.value = []
  error.value = ''
}
watch([query, type, id, () => props.active, () => props.disabled], invalidate, { flush: 'sync' })
onBeforeUnmount(invalidate)
async function search() {
  invalidate()
  if (!props.active || props.disabled || !query.value.trim()) return
  const current = generation.next()
  controller = new AbortController()
  loading.value = true
  try {
    const rows = await searchTMDB(query.value, type.value, controller.signal)
    if (!current()) return
    results.value = rows
    if (!rows.length) error.value = '未找到结果，可换标题搜索或手填 ID'
  } catch {
    if (current()) error.value = '搜索失败，可重试或直接手填 TMDB ID'
  } finally { if (current()) loading.value = false }
}
function select(item: TMDBResult) {
  if (!props.active || props.disabled) return
  id.value = String(item.tmdb_id)
  type.value = item.media_type
  invalidate()
}
</script>

<style scoped>
.tmdb-results { display: flex; flex-direction: column; gap: 6px; max-height: 240px; overflow: auto; margin: 12px 0; }
.tmdb-results .el-button { margin: 0; height: auto; min-height: 32px; white-space: normal; text-align: left; justify-content: flex-start; }
.tmdb-picker :deep(.el-alert) { margin-bottom: 12px; }
</style>
