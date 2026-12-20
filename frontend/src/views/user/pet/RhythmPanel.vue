<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { getPetAutoControlRhythm, savePetAutoControlRhythm, type PetAutoControlRhythm } from '../../../api/pet'

const props = defineProps<{ qq: string }>()
const emit = defineEmits<{ configured: [value: boolean | null]; saving: [value: boolean] }>()
const saved = ref<PetAutoControlRhythm>()
const settings = ref<PetAutoControlRhythm>()
const loading = ref(false)
const saving = ref(false)
const readError = ref(false)
const changed = computed(() => JSON.stringify(settings.value) !== JSON.stringify(saved.value))
const timings = [
  { key: 'task_interval_seconds', name: '任务间隔', min: 0, max: 600, detail: '上一项任务结算确认到下一项开始的最短间隔。填 0 使用默认的 5–20 秒随机间隔。' },
  { key: 'adventure_interval_seconds', name: '冒险间隔', min: 5, max: 30, detail: '冒险结算确认后到下一项任务开始的间隔，默认 15 秒。' },
  { key: 'settlement_wait_seconds', name: '结算等待', min: 0, max: 300, detail: '检测到活动结束后，等待多久再结算。填 0 在检测到结束后直接结算。' },
  { key: 'detection_interval_seconds', name: '检测间隔', min: 5, max: 300, detail: '检查每日计划和当前活动状态的常规间隔，默认 15 秒。' },
] as const

function apply(data: PetAutoControlRhythm) {
  data = { ...data, adventure_interval_seconds: data.adventure_interval_seconds ?? 15 }
  saved.value = { ...data }
  settings.value = { ...data }
  emit('configured', data.quiet_enabled || data.task_interval_seconds > 0 ||
    data.settlement_wait_seconds > 0 || data.detection_interval_seconds !== 15 || data.adventure_interval_seconds !== 15)
}

async function read() {
  const qq = props.qq
  settings.value = undefined
  saved.value = undefined
  emit('configured', null)
  readError.value = false
  if (!qq) return
  loading.value = true
  try {
    const { data } = await getPetAutoControlRhythm(qq)
    if (qq !== props.qq) return
    if (!data) throw new Error('作息设置为空')
    apply(data)
  } catch {
    if (qq === props.qq) readError.value = true
  } finally {
    if (qq === props.qq) loading.value = false
  }
}

async function save() {
  const qq = props.qq
  const current = settings.value
  if (!qq || !current || saving.value) return
  if (current.quiet_enabled && current.quiet_start === current.quiet_end) {
    ElMessage.warning('暂停开始和结束时间须不同')
    return
  }
  for (const { key, name, min, max } of timings) {
    const value = current[key]
    if (value === undefined || !Number.isInteger(value) || value < min || value > max) {
      ElMessage.warning(`${name}须为 ${min}–${max} 秒的整数`)
      return
    }
  }
  saving.value = true
  emit('saving', true)
  try {
    const { data } = await savePetAutoControlRhythm(qq, { ...current })
    if (qq !== props.qq) return
    if (!data) throw new Error('保存结果为空')
    apply(data)
    ElMessage.success('作息与节奏已保存')
  } catch {
    if (qq === props.qq) ElMessage.error('未能确认保存，请重试')
  } finally {
    saving.value = false
    emit('saving', false)
  }
}

watch(() => props.qq, read, { immediate: true })
</script>

<template>
  <div class="rhythm-panel">
    <p v-if="loading" role="status">正在读取作息与节奏…</p>
    <div v-else-if="readError" role="status">
      未能读取作息设置 <el-button size="small" @click="read">重新读取</el-button>
    </div>
    <form v-else-if="settings" class="rhythm-form" @submit.prevent="save">
      <div class="rhythm-card">
        <div class="rhythm-heading">
          <strong>夜间暂停</strong>
          <el-switch v-model="settings.quiet_enabled" aria-label="夜间暂停" :disabled="saving" />
        </div>
        <p>按北京时间暂停新计划、日常照料、好友互动、福袋和每日福利。进行中的计划活动仍可结算。</p>
        <div class="rhythm-fields">
          <label>开始时间 <input v-model="settings.quiet_start" type="time" required :disabled="saving" /></label>
          <label>结束时间 <input v-model="settings.quiet_end" type="time" required :disabled="saving" /></label>
        </div>
      </div>
      <div class="rhythm-card rhythm-timings">
        <div v-for="item in timings" :key="item.key">
          <label :for="item.key">{{ item.name }}</label>
          <div class="rhythm-number">
            <el-input-number v-model="settings[item.key]" :id="item.key" :min="item.min" :max="item.max" :precision="0" :disabled="saving" controls-position="right" />
            <span>秒</span>
          </div>
          <p>{{ item.detail }}</p>
        </div>
      </div>
      <div><el-button type="primary" native-type="submit" :loading="saving" :disabled="!changed">保存设置</el-button></div>
    </form>
  </div>
</template>

<style scoped>
.rhythm-form { display: grid; gap: 14px; }
.rhythm-card { padding: 12px; border: 1px solid var(--edge); border-radius: 10px; background: var(--wash); }
.rhythm-card p { margin: 6px 0; color: var(--hub-muted, #65788b); font-size: 13px; line-height: 1.6; }
.rhythm-heading, .rhythm-number { display: flex; align-items: center; gap: 8px; }
.rhythm-heading { justify-content: space-between; }
.rhythm-fields { display: flex; flex-wrap: wrap; gap: 12px; margin-top: 12px; }
.rhythm-fields label { display: grid; gap: 5px; }
.rhythm-fields input { font: inherit; color: inherit; padding: 5px 8px; border: 1px solid #dfe6ef; border-radius: 6px; background: white; }
.rhythm-timings { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 200px), 1fr)); gap: 16px; }
.rhythm-timings label { display: block; font-weight: 600; margin-bottom: 6px; }
.rhythm-panel { container-type:inline-size }
.rhythm-form > :last-child { text-align:right }
.rhythm-timings { grid-template-columns: repeat(auto-fit,minmax(min(100%,174px),1fr)); gap:12px }
.rhythm-number .el-input-number { width:128px }
@container (min-width: 810px) {
  .rhythm-form { grid-template-columns: 245px 1fr; gap:10px }
  .rhythm-form > :last-child { grid-column:1/-1 }
}
</style>
