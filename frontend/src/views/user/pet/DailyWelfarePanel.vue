<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { getPetBoostInventory, saveWelfareTime, claimDailyWelfare, getDailyWelfare, saveDailyWelfare, type DailyWelfare, type WelfareItem, type WelfareKey } from '../../../api/pet'
import { formatDateTime } from '../../../utils/format'

const props = defineProps<{ qq: string; active: boolean; manual?: boolean; group?: 'benefits' | 'boost' | 'care' | 'bagshare' | 'hire' }>()
const emit = defineEmits<{ saving: [value: boolean]; loaded: [value: DailyWelfare | null] }>()
const welfare = ref<DailyWelfare | null>(null)
const pending = ref<WelfareKey | 'batch' | 'clock'>()
const reading = ref(false)
const boostStock = ref<Record<string, number>>({})
const boostErrors = ref<Record<string, string>>({})
const boostNames: Partial<Record<WelfareKey, string>> = { study_milk: '高钙奶', study_yogurt: '咕噜酸奶', work_tea: '波波奶茶', work_coffee: '元气美式' }
let boostReading: { key: string; promise: Promise<void> } | undefined
let boostReadAt = 0
async function refreshBoost(force = false): Promise<void> {
  const qq = props.qq
  const current = generation
  const key = `${current}:${qq}`
  if (props.group !== 'boost' || !props.active || !qq) return
  if (boostReading?.key === key) {
    await boostReading.promise
    if (force && current === generation) await refreshBoost()
    return
  }
  const promise = readBoost(qq, current)
  const entry = { key, promise }
  boostReading = entry
  try { await promise } finally { if (boostReading === entry) boostReading = undefined }
}
async function readBoost(qq: string, current: number) {
  boostReadAt = Date.now()
  try {
    const { data } = await getPetBoostInventory(qq)
    if (qq !== props.qq || current !== generation) return
    boostStock.value = data?.stock || {}
    boostErrors.value = data?.errors || {}
  } catch (error) {
    if (qq === props.qq && current === generation) {
      boostStock.value = {}
      boostErrors.value = Object.fromEntries(Object.values(boostNames).map(name => [name, error instanceof Error ? error.message : '库存查询失败']))
    }
  }
}
const groupKeys = {
  hire: ['hire_feed'],
  boost: ['study_milk', 'study_yogurt', 'work_tea', 'work_coffee'],
  care: ['native_care', 'native_friend_care'],
  bagshare: ['coin_bag_self_share', 'coin_bag_friend_share'],
}
const visibleItems = computed(() => welfare.value?.items.filter(item => {
  if (!props.group) return true
  if (props.group === 'benefits') return !Object.values(groupKeys).flat().includes(item.key)
  return groupKeys[props.group].includes(item.key)
}) || [])
const readError = ref('')
const receipt = ref<{ label: string; message: string; elapsed: number; type: 'success' | 'warning' | 'error' }>()
const statuses: Record<WelfareItem['status'], string> = {
  idle: '未执行', pending: '待领取', running: '领取中', shared: '已分享，待领取', claimed: '已领取',
  failed: '执行失败', unavailable: '暂不可用', waiting: '等待中', unknown: '待确认',
}
const descriptions: Record<WelfareKey, string> = {
  hire_feed: '成功雇佣后喂好友至体力 80，最多 10 块饼干；无库存时自动购买并确认到账。仅对后续成功开工生效。',
  christmas: '自动领取今日元气值、分享给本号并领取元气值，最后一次领取全部已达成阶段奖励。',

  study_milk: '\u6bcf\u6b21\u5b66\u4e60\u4f7f\u7528\u4e00\u676f\u9ad8\u9499\u5976\uff0c\u4ec5\u4f7f\u7528\u5df2\u6709\u5e93\u5b58\u3002',
  study_yogurt: '\u6bcf\u6b21\u5b66\u4e60\u4f7f\u7528\u4e00\u676f\u5495\u565c\u9178\u5976\uff0c\u4e0d\u81ea\u52a8\u8d2d\u4e70\u3002',
  work_tea: '\u6bcf\u6b21\u6253\u5de5\u4f7f\u7528\u4e00\u676f\u6ce2\u6ce2\u5976\u8336\uff0c\u4e0d\u81ea\u52a8\u8d2d\u4e70\u3002',
  native_care: '持续检查体力和清洁，不高于 30 时使用现有道具一键护理。',
  native_friend_care: '轮巡宠物好友库，体力或清洁未满 80 时使用一键护理。每位好友检查间隔 180 分钟，每轮最多检查 10 位，结果待确认时暂停该好友重复消耗。',
  work_coffee: '每次打工最多使用一杯已有咖啡，确认库存减少和打工效果，不自动购买。',
  coin_bag_self_share: '开启后，领取自己的福袋成功会立即分享给本号并核对金币回执；每个福袋只发送一次。',
  coin_bag_friend_share: '开启后，领取好友福袋成功会立即分享给本号并核对金币回执；另保留名单轮巡补充检查。需同时开启领取好友福袋。',
  daily_share: '分享卡片发给本号后自动领取金币，并复查服务端领取状态。',
  work_ad_gold: '每次打工结算后自动检查，符合资格时执行看视频领金币流程并核对奖励。',
  free_milk: '领取每日免费的高钙奶。',
  ad_milk: '执行广告领奖流程，确认高钙奶库存增加 3 杯后显示成功。',
  daily_cookie: '领取每日入口的饼干。',
  member_reward: '\u6bcf\u5929\u81ea\u52a8\u63d0\u4ea4\u4e00\u6b21\u6e38\u620f\u7684\u4f1a\u5458\u4e00\u952e\u9886\u53d6\u8bf7\u6c42\uff0c\u8d44\u683c\u4e0e\u53d1\u5956\u7531\u6e38\u620f\u5224\u5b9a\uff1b\u5230\u8d26\u672a\u786e\u8ba4\u65f6\u663e\u793a\u5f85\u786e\u8ba4\u3002',
}
let generation = 0
let lastReadAt = 0
const completedStatuses = ['claimed', 'running', 'unknown']

function show(data: DailyWelfare | null) {
  const previous = welfare.value
  if (props.group === 'boost' && data?.items.some(item => boostNames[item.key] && previous?.items.find(old => old.key === item.key)?.last_run_at !== item.last_run_at)) void refreshBoost()
  if (data && previous && data.date === previous.date) {
    data = { ...data, items: data.items.map(item => {
      if (!item.can_check || item.status !== 'idle') return item
      const checked = previous.items.find(entry => entry.key === item.key && entry.can_check)
      return checked ?? item
    }) }
  }
  welfare.value = data
  emit('loaded', data)
}

async function readWelfare(current: number) {
  reading.value = true
  lastReadAt = Date.now()
  try {
    const { data } = await getDailyWelfare(props.qq)
    if (current !== generation) return
    if (!data || !Array.isArray(data.items)) throw new Error('福利设置为空')
    show(data)
    readError.value = ''
  } catch {
    if (current === generation) readError.value = '未能读取最新福利设置，请刷新后重试。'
  } finally {
    if (current === generation) reading.value = false
  }
}

async function refresh() {
  if (!props.qq || pending.value || reading.value) return
  void refreshBoost()
  await readWelfare(++generation)
}

async function toggle(item: WelfareItem, enabled: unknown) {
  if (!props.qq || pending.value || (!item.available && enabled) || typeof enabled !== 'boolean') return
  const current = ++generation
  reading.value = false
  pending.value = item.key
  emit('saving', true)
  try {
    const { data } = await saveDailyWelfare(props.qq, item.key, enabled)
    if (current !== generation) return
    if (!data || data.items.find(entry => entry.key === item.key)?.enabled !== enabled) throw new Error('服务器未确认开关状态')
    show(data)
    readError.value = ''
    ElMessage.success(`${item.name}已${enabled ? '开启' : '关闭'}`)
  } catch {
    if (current !== generation) return
    // 不重发可能已成功的更新，重新读取服务器保存的状态。
    await readWelfare(current)
    if (current !== generation) return
    if (readError.value) ElMessage.error('无法确认福利开关是否已保存，请刷新核对')
    else if (welfare.value?.items.find(entry => entry.key === item.key)?.enabled === enabled) ElMessage.success('开关已保存')
    else ElMessage.error('福利开关未保存，已显示服务器状态')
  } finally {
    if (current === generation) {
      pending.value = undefined
      emit('saving', false)
    }
  }
}

async function claim(item: WelfareItem) {
  if (!props.qq || pending.value || reading.value || !canRun(item)) return
  const current = ++generation
  const started = performance.now()
  pending.value = item.key
  receipt.value = undefined
  emit('saving', true)
  try {
    const { data } = await claimDailyWelfare(props.qq, item.key)
    if (current !== generation) return
    const updated = data?.receipt ?? data?.items.find(entry => entry.key === item.key)
    if (!data || !updated) throw new Error('服务器未返回本次领取状态')
    show(data)
    if (props.group === 'boost') await refreshBoost(true)
    receipt.value = { label: item.name, message: updated.message || statuses[updated.status],
      elapsed: Math.round(performance.now() - started), type: updated.status === 'claimed' ? 'success' : updated.status === 'failed' ? 'error' : 'warning' }
  } catch (error) {
    if (current !== generation) return
    receipt.value = { label: item.name, message: error instanceof Error ? error.message : '领取结果未确认，请先刷新状态',
      elapsed: Math.round(performance.now() - started), type: 'error' }
    await readWelfare(current)
  } finally {
    if (current === generation) {
      pending.value = undefined
      emit('saving', false)
    }
  }
}

function canRun(item: WelfareItem) {
  if (['study_milk', 'study_yogurt', 'work_tea', 'native_care', 'native_friend_care', 'hire_feed', 'work_coffee', 'coin_bag_self_share', 'coin_bag_friend_share'].includes(item.key)) {
    return item.available && item.status !== 'running' && (!item.last_run_at || Date.now() - Date.parse(item.last_run_at) >= 60_000)
  }
  return item.can_check || (item.available && !completedStatuses.includes(item.status))
}

const clock = ref('08:00')
watch(() => welfare.value?.run_time, value => { clock.value = value || '08:00' })
const progress = ref('')
async function runPanel(action: 'batch' | 'clock') {
  if (!props.qq || pending.value || reading.value || !welfare.value) return
  const current = generation
  const qq = props.qq
  pending.value = action
  receipt.value = undefined
  emit('saving', true)
  try {
    if (action === 'clock') {
      const { data } = await saveWelfareTime(qq, clock.value)
      if (current !== generation) return
      if (!data?.run_time) throw new Error('未确认保存时间')
      show(data)
      ElMessage.success('已保存每日执行时间')
      return
    }
    await readWelfare(current)
    if (current !== generation || readError.value) return
    const tasks = visibleItems.value.filter(item => item.enabled && item.key !== 'work_ad_gold' && canRun(item))
    if (!tasks.length) { ElMessage.info('已开启的每日福利中没有可执行项'); return }
    const start = performance.now()
    let done = 0
    for (const [index, item] of tasks.entries()) {
      if (current !== generation) return
      if (!visibleItems.value.some(i => i.key === item.key && i.enabled && canRun(i))) continue
      progress.value = (index + 1) + '/' + tasks.length + ' ' + item.name
      try {
        const { data } = await claimDailyWelfare(qq, item.key)
        if (current !== generation) return
        if (!data) continue
        show(data)
        if ((data.receipt ?? data.items.find(i => i.key === item.key))?.status === 'claimed') done++
      } catch {
        if (current !== generation) return
        await readWelfare(current)
        if (current !== generation || readError.value) break
      }
    }
    if (current === generation) receipt.value = { label: '一键执行', message: '确认领取 ' + done + ' / ' + tasks.length + ' 项，详情见下方',
      elapsed: Math.round(performance.now() - start), type: done === tasks.length ? 'success' : 'warning' }
  } catch (error) {
    if (current === generation) ElMessage.error(error instanceof Error ? error.message : '操作失败')
  } finally {
    if (current === generation) {
      pending.value = undefined
      emit('saving', false)
    }
  }
}

watch(() => props.qq, () => {
  generation++
  boostStock.value = {}
  boostErrors.value = {}
  boostReadAt = 0
  clock.value = "08:00"
  if (pending.value) emit("saving", false)
  reading.value = false
  pending.value = undefined
  readError.value = ''
  receipt.value = undefined
  show(null)
  if (props.active) void refresh()
}, { immediate: true })
watch(() => props.active, active => { if (active) void refresh() })
// This reads persisted results only; it never starts or repeats a reward claim.
const timer = setInterval(() => {
  if (!props.active || document.hidden) return
  if (props.group === 'boost' && Date.now() - boostReadAt >= 30_000) void refreshBoost()
  if (visibleItems.value.some(item => item.status === 'running') || Date.now() - lastReadAt >= 30_000) void refresh()
}, 5_000)
onUnmounted(() => {
  generation++
  clearInterval(timer)
})
</script>

<template>
  <div class="welfare-panel" :class="group && 'is-' + group">
    <div v-if="group === 'benefits' && !manual" class="daily-clock">
      <label>每日执行（北京时间） <input type="time" v-model="clock" :disabled="!!pending || reading || !welfare" /></label>
      <el-button size="small" :disabled="!!pending || reading || !welfare || !clock || clock === welfare.run_time" @click="runPanel('clock')">保存时间</el-button>
      <el-button type="primary" :loading="pending === 'batch'" :disabled="!!pending || reading || !welfare || !!readError" @click="runPanel('batch')">{{ pending === 'batch' ? progress || '准备中' : '一键执行' }}</el-button>
    </div>
    <div class="welfare-bar">
      <span v-if="manual || group === 'benefits' || !group"><template v-if="welfare?.date">{{ welfare.date }} · </template>{{ manual ? '单次执行使用当前 QQ，领取结果以节点回执为准。' : '仅执行已开启且未完成的每日项目，打工广告随结算处理。' }}</span>
      <el-button v-if="readError || !visibleItems.length || manual || !group || group === 'benefits' || group === 'hire'" size="small" :loading="reading" :disabled="!!pending" @click="refresh">刷新状态</el-button>
    </div>
    <el-alert v-if="readError" :title="readError" type="warning" :closable="false" show-icon />
    <el-alert v-if="receipt" :title="receipt.label + ' · ' + receipt.message + ' · ' + receipt.elapsed + ' ms'" :type="receipt.type" :closable="false" show-icon />
    <p v-else-if="!welfare" role="status">正在读取每日福利…</p>
    <div v-if="welfare" class="welfare-grid" :class="{ 'is-compact': group && group !== 'benefits' }">
      <section v-for="item in visibleItems" :key="item.key" class="welfare-card" :class="{ 'is-enabled': item.enabled && item.available }">
        <div class="welfare-title">
          <strong>{{ item.name }}</strong>
          <el-button v-if="manual || item.can_check" size="small" :loading="pending === item.key"
            :disabled="reading || !!pending || !!readError || !canRun(item)"
            @click="claim(item)">{{ item.key === 'christmas' ? '一键领取全部' : item.can_check ? '查询领取状态' : '立即执行' }}</el-button>
          <el-switch v-else :model-value="item.enabled" :aria-label="item.name" :loading="pending === item.key"
            :disabled="!!pending || (!item.available && !item.enabled) || !!readError" @change="toggle(item, $event)" />
        </div>
        <p>{{ !item.can_check && item.status === 'idle' && item.message ? item.message : descriptions[item.key] }}</p>
        <p v-if="boostNames[item.key]" :title="boostErrors[boostNames[item.key]!]" role="status">当前库存：<strong>{{ boostStock[boostNames[item.key]!] ?? '未知' }}</strong> 杯<span v-if="boostErrors[boostNames[item.key]!]"> · {{ boostErrors[boostNames[item.key]!] }}</span></p>
        <div class="welfare-state">
          <el-tag size="small" :type="item.status === 'claimed' ? 'success' : item.status === 'failed' ? 'danger' : 'info'">
            {{ statuses[item.status] || '待确认' }}
          </el-tag>
          <span v-if="item.last_run_at">最近执行 {{ formatDateTime(item.last_run_at) }}</span>
        </div>
        <p v-if="item.message && item.status !== 'idle'" role="status">{{ item.message }}</p>
        <div v-if="!manual && !item.can_check && item.key !== 'hire_feed'" class="welfare-actions">
          <el-button size="small" :disabled="reading || !!pending" @click="refresh">刷新状态</el-button>
          <el-button size="small" type="primary" :loading="pending === item.key" :disabled="reading || !!pending || !!readError || !canRun(item)" @click="claim(item)">{{ item.key === 'christmas' ? '一键领取全部' : '立即执行' }}</el-button>
        </div>
      </section>
    </div>
  </div>
</template>

<style scoped>
.daily-clock { display:flex; align-items:center; flex-wrap:wrap; gap:10px; font-size:14px; font-weight:600 }
.daily-clock input { color:inherit; background:var(--el-bg-color); border:1px solid var(--el-border-color); border-radius:8px; padding:6px 9px; font:inherit }
.daily-clock .el-button:last-child { margin-left:auto }
.welfare-panel { display: grid; gap: 16px; font-size: 13px; color: var(--hub-muted, #7d8da2); }
.welfare-bar, .welfare-title, .welfare-state { display: flex; align-items: center; gap: 10px; justify-content: space-between; }
.welfare-bar, .welfare-state { flex-wrap: wrap; }
.welfare-state { justify-content: flex-start; font-size: 12px; }
.welfare-title strong { font-size: 15px; color: #304b67; }
.welfare-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 14px; }
.welfare-grid.is-compact { grid-template-columns: 1fr; }
.welfare-card { display: grid; align-content: start; gap: 10px; padding: 15px; border: 1px solid #e5eaf0; border-radius: 14px; background: #fff; }
.welfare-card.is-enabled { border-color: #b7d5e8; }
.welfare-actions { display: flex; justify-content: flex-end; gap: 8px; padding-top: 10px; border-top: 1px dashed #e5eaf0; }
@media (max-width: 760px) { .welfare-grid { grid-template-columns: 1fr; } }
.welfare-card p { margin: 0; line-height: 1.6; overflow-wrap: anywhere; }
.is-boost { gap: 10px; }
.is-boost .welfare-bar { font-size: 12px; }
.is-boost .welfare-grid { grid-template-columns: repeat(auto-fit,minmax(min(100%,228px),1fr)); gap: 10px; }
.is-boost .welfare-card { padding: 10px; gap: 6px; border-radius: 10px; }
.is-boost .welfare-title { gap: 5px; }
.is-boost .welfare-title strong { font-size: 13px; }
.is-boost .welfare-actions { padding-top: 6px; flex-wrap: wrap; }
.is-boost .welfare-card p { font-size: 12px; }
@media (max-width: 600px) { .is-boost .welfare-grid { grid-template-columns: 1fr; } }
.welfare-bar:empty { display:none }
.welfare-panel .welfare-card { border-color:var(--edge); min-width:0; display:flex; flex-direction:column; gap:8px; padding:13px; overflow-wrap:anywhere }
.welfare-card .welfare-actions { margin-top:auto; flex-wrap:wrap; border-color:var(--edge) }
.welfare-panel .welfare-card.is-enabled { border-color:var(--el-color-primary-light-7); background:var(--wash) }
.is-care .welfare-grid { grid-template-columns:repeat(auto-fit,minmax(min(100%,300px),1fr)) }
.is-benefits .welfare-grid { grid-template-columns:repeat(auto-fit,minmax(min(100%,300px),1fr)); gap:12px }
.is-hire { position:relative }
.is-hire:has(.welfare-card) .welfare-bar { position:absolute; right:12px; bottom:10px }
.is-hire .welfare-state { padding-right:88px }
</style>
