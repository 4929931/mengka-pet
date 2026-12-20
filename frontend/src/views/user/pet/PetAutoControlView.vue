<script setup lang="ts">
import { extractCatalogItems, inventoryStock, type CatalogOption } from '../../../utils/petCatalog'
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { onBeforeRouteLeave, useRoute, useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Calendar, FirstAidKit, Present, QuestionFilled, Trophy, User } from '@element-plus/icons-vue'

import type { DailyWelfare, WorkHireMode } from '../../../api/pet'
import { decodePlanId, encodePlanId, formatStartMinute, parseStartTime } from './planStart'
import { decodeSelection, loadHireSelection } from './hirePolicy'
import WorkHireSelector from './WorkHireSelector.vue'
import DailyWelfarePanel from './DailyWelfarePanel.vue'
import { saveHirePKConfig, runHirePK, saveAutoPKOpponent } from '../../../api/pet'
import RhythmPanel from './RhythmPanel.vue'
import { createRequestId } from '../../../api/client'
import { useActivityCountdown } from '../../../composables/useActivityCountdown'
import { formatDateTime } from '../../../utils/format'
import { getAutoPKConfig, getAutoPKLogs, getAutoPKState, getPetAccounts, getPetActivityOptions, getPetActivityOverview, getPetActivityStatus, getPetFriends,
  recallPetActivity, getPetAutoControlConfig, getPetAutoControlInventory, getPetAutoControlLogs, getPetAutoControlState, savePetAutoControlConfig, savePetAutoControlSwitch, saveAutoPKRecallConfig, startAutoPK, stopAutoPK, type AutoPKConfig, type AutoPKLog, type AutoPKState, type PetAccount, type PetFriend, type PetActivityOption, type PetActivityType, type PetAutoControlConfig, type PetAutoControlInventory, type PetAutoControlLog, type PetAutoControlState } from '../../../api/pet'

type ExecutionLog = {
  key: string
  module: string
  alsoInPlan?: boolean
  tag: string
  tagType: 'success' | 'warning' | 'info'
  label: string
  message: string
  created_at: string
}

type PlanItem = {
  id: string
  plan_start_minute: number
  activity_type: PetActivityType
  control_mode: 'count' | 'duration'
  count: number
  hours: number
  learning_target: string
  school_option: string
  school_sub_event_type?: number
  school_options: PetActivityOption[]
  school_options_loading: boolean
  work_career_type?: number
  work_hire_mode: WorkHireMode
  work_hire_friend_qq: string
  work_option: string
  work_sub_event_type?: number
  work_options: PetActivityOption[]
  work_options_loading: boolean
}
const props = defineProps<{ fixedQQ?: string }>()
const route = useRoute(); const router = useRouter()
const accounts = ref<PetAccount[]>([]); const activeQQ = ref(props.fixedQQ ?? String(route.query.qq || ''))
const config = ref<PetAutoControlConfig | null>(null); const state = ref<PetAutoControlState | null>(null); const autoPKConfig = ref<AutoPKConfig>({ enabled: false, target_starts: 10, start_time: '06:00', recall_on_hire: false, recall_on_hire_75: false, hire_recall_interval: 2 }); const autoPKState = ref<AutoPKState | null>(null); const inventory = ref<PetAutoControlInventory | null>(null)
const controlLogEntries = ref<PetAutoControlLog[]>([])
const pkLogEntries = ref<AutoPKLog[]>([])
const controlRead = ref('idle')
const pkRead = ref('idle')
const pkStatsError = ref(false)
let pkRequest = 0
const logRead = computed(() => activeTab.value === 'pk' ? pkRead.value : controlRead.value)
let logRequest = 0
const inventoryLoading = ref(false)
const careCooldownSeconds = ref(60)
let inventoryReadKey = ''
let inventoryReadAt = 0
let inventoryPendingKey = ''
const inventoryError = ref('')
const { status, remaining: countdown, awaitingConfirmation, sync: syncActivityStatus } =
  useActivityCountdown(activeQQ, async qq => (await getPetActivityStatus(qq)).data ?? null)
let activityProgressKey = ''
const saving = ref(false); const pkSaving = ref(false); const recallSaving = ref(false); const loading = ref(true); const labels: Record<PetActivityType, string> = { school: '学习', work: '打工', adventure: '冒险' }
const pkConfigReady = ref(false)
const pkConfigLoading = ref(false)
let loadGeneration = 0

const welfare = ref<DailyWelfare | null>(null)
const welfareSaving = ref(false)
const planDirty = ref(false)
const planPage = ref(1)
const planPageSize = 4
const planOffset = computed(() => (planPage.value - 1) * planPageSize)
const visiblePlans = computed(() => plan.value.slice(planOffset.value, planOffset.value + planPageSize))
const startProtection = computed(() => state.value?.start_protection)
// 框架实时活动状态码 → 活动类型（与后端 activityFromStateCode 口径一致：2=学习, 51=打工, 101=冒险）
function activityFromStateCode(code?: number): PetActivityType | '' {
  if (code === 2) return 'school'
  if (code === 51) return 'work'
  if (code === 101) return 'adventure'
  return ''
}
const realtimeActive = computed(() => countdown.value > 0)
const activityRemainingText = computed(() => {
  const seconds = countdown.value
  if (seconds > 0) {
    const hours = Math.floor(seconds / 3600)
    const minutes = Math.floor(seconds / 60) % 60
    return `${hours > 0 ? `${hours}小时` : ''}${minutes}分${seconds % 60}秒`
  }
  return awaitingConfirmation.value ? '待游戏确认' : !status.value && displayRunning.value ? '剩余时间未知' : '暂无活动'
})
// 统一运行状态：实时接口有数据时以实时为准，离线/无数据时回退 DB state，避免“等待中却有倒计时”的矛盾
const displayRunning = computed(() => {
  if (status.value) return realtimeActive.value
  return Boolean(state.value?.running)
})
// 统一当前活动：实时 state_code 优先，映射不到再回退 DB current_activity
const displayActivity = computed<PetActivityType | ''>(() => {
  if (realtimeActive.value) {
    return activityFromStateCode(status.value?.state_code) || state.value?.current_activity || ''
  }
  return state.value?.current_activity || ''
})
const hireEnabled = ref(false); const hireWhitelistText = ref('');
const hireSaving = ref(false)
const hireRunning = ref(false)
const hireFriends = ref<{friend_qq: string; nickname: string; pet_id: string}[]>([])
const hireMessage = ref('')
async function loadHireFriends() {
 const qq = activeQQ.value
 try { const result = await getPetFriends(qq); if (activeQQ.value === qq) hireFriends.value = (result.data || []).filter(f => f.pet_id && f.friend_qq !== qq) }
 catch (e) { if (activeQQ.value === qq) hireMessage.value = e instanceof Error ? e.message : '好友名单读取失败' }
}
async function saveHire() {
 const qq = activeQQ.value
 hireSaving.value = true
 try { const result = await saveHirePKConfig(qq, !!autoPKConfig.value.hire_pk_enabled, autoPKConfig.value.hire_pk_friend_qq || ''); if (activeQQ.value === qq && result.data) autoPKConfig.value = result.data; return true }
 catch (e) { ElMessage.error(e instanceof Error ? e.message : '雇佣设置保存失败'); await loadPKConfig(qq, loadGeneration); return false }
 finally { hireSaving.value = false }
}
async function executeHire() {
 const qq = activeQQ.value
 hireRunning.value = true
 try { if (!await saveHire()) return; await runHirePK(qq); if (activeQQ.value === qq) hireMessage.value = '手动执行已提交' }
 catch (e) { if (activeQQ.value === qq) hireMessage.value = e instanceof Error ? e.message : '雇佣执行失败' }
 finally { hireRunning.value = false; if (activeQQ.value === qq) await refreshPK() }
}
const opponentMode = ref<NonNullable<AutoPKConfig['opponent_mode']>>('safe')
const opponentQQ = ref('')
async function saveOpponent() {
  const qq = activeQQ.value
  if (!qq || !pkConfigReady.value || pkSaving.value || recallSaving.value) return
  if (opponentMode.value === 'specified' && !/^\d+$/.test(opponentQQ.value.trim())) {
    ElMessage.warning('请填写指定好友 QQ')
    return
  }
  pkSaving.value = true
  try {
    const { data } = await saveAutoPKOpponent(qq, opponentMode.value, opponentQQ.value.trim())
    if (activeQQ.value !== qq) return
    if (!data || data.opponent_mode !== opponentMode.value ||
      (opponentMode.value === 'specified' && (data.opponent_whitelist?.[0] || data.opponent_qq) !== opponentQQ.value.trim())) throw new Error('未确认对手设置')
    autoPKConfig.value = data
    opponentQQ.value = (data.opponent_whitelist?.[0] || data.opponent_qq) || ''
    ElMessage.success('PK 对手设置已保存')
  } catch {
    if (activeQQ.value === qq) {
      try {
        const { data } = await getAutoPKConfig(qq)
        if (activeQQ.value === qq && data) {
          autoPKConfig.value = data
          opponentMode.value = data.opponent_mode || 'safe'
          opponentQQ.value = (data.opponent_whitelist?.[0] || data.opponent_qq) || ''
        }
      } catch { /* Preserve the unresolved state for manual refresh. */ }
      ElMessage.error('保存结果未确认，请刷新核对')
    }
  } finally { pkSaving.value = false }
}
const enabled = ref(false); const autoPKEnabled = ref(false); const recallOnHire = ref(false); const recallOnHire75 = ref(false); const hireRecallInterval = ref(2); const order = ref<PetActivityType[]>(['school', 'work', 'adventure']); const plan = ref<PlanItem[]>([])
const workCareers = ref<{ career_type: number; name?: string; status_code?: number; message?: string }[]>([]); const feedEnabled = ref(false); const feedThreshold = ref(30); const feedFood = ref('饼干'); const batheEnabled = ref(false); const batheThreshold = ref(30); const bathItem = ref('香皂片'); const probability = ref(100); const autoPokeEnabled = ref(false); const autoPokeStartTime = ref('00:00'); const feedFriendEnabled = ref(false); const feedFriendDailyLimit = ref(0); const feedFriendInterval = ref(60); const feedFriendFoodID = ref(''); const feedFriendThreshold = ref(30); const feedFriendWhitelist = ref<string[]>([]); const batheFriendEnabled = ref(false); const batheFriendDailyLimit = ref(0); const batheFriendInterval = ref(60); const batheFriendItem = ref('香皂片'); const batheFriendThreshold = ref(30); const batheFriendWhitelist = ref<string[]>([]); const batheFriendPopVisible = ref(false); const coinBagSelfEnabled = ref(false); const coinBagFriendEnabled = ref(false); const coinBagScanIntervalMin = ref(5); const coinBagFriendWhitelistText = ref(''); const touchFriendEnabled = ref(false); const friendPopVisible = ref(false); const friendOptions = ref<PetFriend[]>([]); const friendOptionsLoaded = ref(false); const friendOptionsLoading = ref(false); let runtimeTimer: ReturnType<typeof setInterval> | null = null

const rhythmConfigured = ref<boolean | null>(null)
const rhythmSaving = ref(false)
const modules = computed(() => [
  { id: 'plan', title: '每日计划', icon: Calendar, enabled: config.value ? enabled.value : null },
  { id: 'care', title: '宠物照顾', icon: FirstAidKit, enabled: config.value ? feedEnabled.value || batheEnabled.value || feedFriendEnabled.value || batheFriendEnabled.value : null },
  { id: 'poke', title: '好友互动', icon: User, enabled: config.value ? autoPokeEnabled.value || touchFriendEnabled.value || coinBagSelfEnabled.value || coinBagFriendEnabled.value : null },
  { id: 'pk', title: '自动 PK/召回', icon: Trophy, enabled: pkConfigReady.value ? autoPKEnabled.value || recallOnHire.value || recallOnHire75.value : null },
  { id: 'welfare', title: '每日福利', icon: Present, enabled: welfare.value ? welfare.value.items.some(item => item.enabled && item.available) : null },
])
const legacyModules: Record<string, string> = { recall: 'pk', coinbag: 'poke', rhythm: 'plan' }
const requestedModule = String(!props.fixedQQ ? route.query.module || '' : '')
const activeTab = ref(modules.value.find(item => item.id === (legacyModules[requestedModule] || requestedModule))?.id || 'plan')
const activeModule = computed(() => modules.value.find(item => item.id === activeTab.value)!)

const pageSize = 100
const warningsOnly = ref(false)
const historyBusy = ref(false)
const historyError = ref('')
const history = ref<{ rows: ExecutionLog[]; cursor: number }[]>([])
const page = computed(() => history.value.at(-1))
const currentRows = computed(() => activeTab.value === 'pk'
  ? mergeLogs([], pkLogEntries.value) : mergeLogs(controlLogEntries.value, []))
const moduleLogs = computed(() => (page.value?.rows ?? currentRows.value).filter(entry =>
  (entry.module === activeTab.value || (activeTab.value === 'plan' && entry.alsoInPlan))
    && (!warningsOnly.value || entry.tagType === 'warning')))
function nextCursor(rows: { id: number }[]) {
  return rows.length === pageSize ? rows[pageSize - 1]!.id : 0
}
const cursor = computed(() => page.value?.cursor ?? nextCursor(activeTab.value === 'pk' ? pkLogEntries.value : controlLogEntries.value))
let historyRequest = 0
function resetHistory() {
  historyRequest++
  history.value = []
  historyError.value = ''
  historyBusy.value = false
  warningsOnly.value = false
}
watch([activeQQ, activeTab], resetHistory, { flush: 'sync' })
async function readOlder() {
  if (!cursor.value || historyBusy.value) return
  const request = ++historyRequest
  const before = cursor.value
  const qq = activeQQ.value
  historyBusy.value = true
  historyError.value = ''
  try {
    const pk = activeTab.value === 'pk'
    const rows = pk
      ? (await getAutoPKLogs(qq, pageSize, before)).data || []
      : (await getPetAutoControlLogs(qq, pageSize, before)).data || []
    if (request !== historyRequest) return
    if (rows.some(row => row.id >= before)) throw new Error('invalid cursor')
    const entries = pk ? mergeLogs([], rows as AutoPKLog[]) : mergeLogs(rows as PetAutoControlLog[], [])
    history.value.push({ rows: entries, cursor: nextCursor(rows) })
  } catch {
    if (request === historyRequest) historyError.value = '历史记录读取失败，请重试。'
  } finally {
    if (request === historyRequest) historyBusy.value = false
  }
}

const recalling = ref(false)
async function recallCurrentActivity() {
  const qq = activeQQ.value
  const storyID = status.value?.story_id
  if (!qq || !storyID || recalling.value) { ElMessage.warning('未取得当前活动编号，请刷新状态'); return }
  recalling.value = true
  try {
    await recallPetActivity(qq, storyID)
    if (activeQQ.value !== qq) return
    await load()
    ElMessage.info('召回请求已提交，请核对最新活动状态')
  } catch (error) { ElMessage.error(error instanceof Error ? error.message : '召回结果待确认，请刷新状态') }
  finally { recalling.value = false }
}

const moduleNav = ref<HTMLElement | null>(null)
function showModule(id: string) {
  const nav = moduleNav.value
  if (nav && nav.parentElement && nav.parentElement.getBoundingClientRect().top < 0) {
    nav.parentElement?.scrollIntoView?.({ block: 'start' })
  }
  if (id === 'pk' && activeTab.value !== id) refreshPK()
  activeTab.value = id
  if (!props.fixedQQ) router.replace({ query: { ...route.query, qq: activeQQ.value, module: id } }).catch(() => {})
}

// 指定好友弹层的模糊搜索：按昵称或 QQ 号子串过滤，仅影响显示，不会取消已勾选的好友。
const friendPickKeyword = ref('')
const filteredFriendOptions = computed<PetFriend[]>(() => {
  const kw = friendPickKeyword.value.trim().toLowerCase()
  if (!kw) return friendOptions.value
  return friendOptions.value.filter(item => {
    const nick = (item.nickname || '').toLowerCase()
    return nick.includes(kw) || String(item.friend_qq).includes(kw)
  })
})

function applyForm(x: PetAutoControlConfig) {
  careCooldownSeconds.value = x.care_cooldown_seconds || 60
  enabled.value = x.enabled; order.value = x.activity_order || order.value
  plan.value = (x.plan || []).map((item, index) => {
    const id = item.id || `legacy-plan-${index}`
    const hire = loadHireSelection(item, x)
    return {
      id,
      plan_start_minute: decodePlanId(id).startMinute,
      activity_type: item.activity,
      control_mode: item.control_mode || 'duration',
      count: item.count || 1,
      hours: item.hours || 1,
      learning_target: item.learning_target || '力量',
      school_option: item.school_option || '',
      school_sub_event_type: item.school_sub_event_type,
      school_options: [],
      school_options_loading: false,
      work_career_type: item.work_career_type,
      work_option: item.work_option || '',
      work_sub_event_type: item.work_sub_event_type,
      work_hire_mode: hire.mode,
      work_hire_friend_qq: hire.friendQQ,
      work_options: [],
      work_options_loading: false,
    }
  })
  planPage.value = 1
  planDirty.value = false
  hireEnabled.value = Boolean(x.auto_hire_enabled); hireWhitelistText.value = (x.auto_hire_whitelist || []).join(', ');
  feedEnabled.value = x.auto_feed_enabled; feedThreshold.value = x.auto_feed_threshold ?? 30; feedFood.value = x.auto_feed_food || '饼干'; batheEnabled.value = x.auto_bathe_enabled; batheThreshold.value = x.auto_bathe_threshold ?? 30; bathItem.value = x.auto_bathe_item || '香皂片'; probability.value = x.encourage_probability ?? 100; autoPokeEnabled.value = x.auto_poke_enabled; autoPokeStartTime.value = '00:00'; feedFriendEnabled.value = x.auto_feed_friend_enabled; feedFriendDailyLimit.value = x.auto_feed_friend_daily_limit ?? 0; feedFriendInterval.value = x.auto_feed_friend_interval_seconds ?? 60; feedFriendFoodID.value = x.auto_feed_friend_food_id ?? ''; feedFriendThreshold.value = x.auto_feed_friend_threshold ?? 30; feedFriendWhitelist.value = x.auto_feed_friend_whitelist || []; batheFriendEnabled.value = Boolean(x.auto_bathe_friend_enabled); batheFriendDailyLimit.value = x.auto_bathe_friend_daily_limit ?? 0; batheFriendInterval.value = x.auto_bathe_friend_interval_seconds ?? 60; batheFriendItem.value = x.auto_bathe_friend_item || '香皂片'; batheFriendThreshold.value = x.auto_bathe_friend_threshold ?? 30; batheFriendWhitelist.value = x.auto_bathe_friend_whitelist || []; coinBagSelfEnabled.value = Boolean(x.auto_coin_bag_self_enabled); coinBagFriendEnabled.value = Boolean(x.auto_coin_bag_friend_enabled); coinBagScanIntervalMin.value = Math.min(30, Math.max(3, Math.round((x.auto_coin_bag_friend_interval_seconds ?? 300) / 60))); coinBagFriendWhitelistText.value = (x.auto_coin_bag_friend_whitelist || []).join(', '); touchFriendEnabled.value = Boolean(x.auto_touch_friend_enabled)
}
async function loadWorkCareers(qq: string) {
  const overview = await getPetActivityOverview(qq, 'work')
  const entries = Array.isArray(overview.data?.entries) ? overview.data.entries : []
  if (activeQQ.value !== qq) return
  workCareers.value = entries.filter(item => item && typeof item === 'object' && typeof (item as Record<string, unknown>).career_type === 'number' && (item as Record<string, unknown>).name !== '???').map(item => item as { career_type: number; name?: string; status_code?: number; message?: string })
}
async function fetchWorkOptions(qq: string, careerType: number) {
  return ((await getPetActivityOptions(qq, 'work', careerType)).data?.options || []).filter(item => item.name)
}
async function initializeWorkPlan(item: PlanItem, qq: string) {
  if (item.activity_type !== 'work') return
  item.work_options_loading = true
  try {
    if (item.work_career_type !== undefined) {
      item.work_options = await fetchWorkOptions(qq, item.work_career_type)
      return
    }
    if (!item.work_option) return
    for (const career of workCareers.value.filter(candidate => candidate.status_code === undefined || candidate.status_code === 0)) {
      const options = await fetchWorkOptions(qq, career.career_type)
      if (options.some(option => option.name === item.work_option && (item.work_sub_event_type === undefined || option.sub_event_type === item.work_sub_event_type))) {
        item.work_career_type = career.career_type
        item.work_options = options
        return
      }
    }
  } finally { item.work_options_loading = false }
}
async function changeWorkCareer(item: PlanItem) {
  item.work_option = ''
  item.work_sub_event_type = undefined
  item.work_options = []
  if (!activeQQ.value || item.work_career_type === undefined) return
  item.work_options_loading = true
  const career = item.work_career_type
  try {
    const options = await fetchWorkOptions(activeQQ.value, career)
    if (item.work_career_type === career) item.work_options = options
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '打工项目加载失败')
  } finally { if (item.work_career_type === career) item.work_options_loading = false }
}
async function fetchSchoolOptions(qq: string) {
  return ((await getPetActivityOptions(qq, 'school')).data?.options || []).filter(item => item.name)
}
const SCHOOL_SUB_TYPES_BY_TARGET: Record<string, number[]> = {
  力量: [6131003, 6131004, 6163001, 6163002],
  智力: [6131005, 6131006, 6163004, 6163006],
  魅力: [6131001, 6131002, 6163003, 6163005],
}
function schoolOptionAttribute(option: { reward?: string; sub_event_type?: number }): string {
  const reward = String(option.reward || '').replace(/\s+/g, '')
  if (reward.indexOf('随机') === 0) return '随机'
  for (const attr of ['力量', '智力', '魅力']) {
    if (reward.indexOf(attr) === 0) return attr
  }
  const sub = Number(option.sub_event_type)
  for (const [attr, list] of Object.entries(SCHOOL_SUB_TYPES_BY_TARGET)) {
    if (list.includes(sub)) return attr
  }
  return ''
}
function schoolOptionsFor(item: PlanItem) {
  const target = String(item.learning_target || '').trim()
  if (!target || target === '随机') return item.school_options
  return item.school_options.filter(option => {
    const attr = schoolOptionAttribute(option)
    return attr === '' || attr === '随机' || attr === target
  })
}
function resetSchoolOptionIfMismatch(item: PlanItem) {
  const target = String(item.learning_target || '').trim()
  if (!target || target === '随机') return
  const current = item.school_options.find(candidate => candidate.name === item.school_option)
  if (current) {
    const attr = schoolOptionAttribute(current)
    if (attr && attr !== '随机' && attr !== target) {
      item.school_option = ''
      item.school_sub_event_type = undefined
    }
  }
}
function changeLearningTarget(item: PlanItem) {
  resetSchoolOptionIfMismatch(item)
}
async function initializeSchoolPlan(item: PlanItem, qq: string) {
  if (item.activity_type !== 'school') return
  item.school_options_loading = true
  try {
    item.school_options = await fetchSchoolOptions(qq)
    resetSchoolOptionIfMismatch(item)
  } finally { item.school_options_loading = false }
}
function changeSchoolOption(item: PlanItem) {
  const option = item.school_options.find(candidate => candidate.name === item.school_option)
  item.school_sub_event_type = option?.sub_event_type
}

async function allowDiscardPlan() {
  if (!planDirty.value) return true
  try {
    await ElMessageBox.confirm('每日计划尚未保存，离开会丢弃本次修改。', '离开当前账号', {
      confirmButtonText: '丢弃修改', cancelButtonText: '继续编辑', type: 'warning',
    })
    return true
  } catch { return false }
}

defineExpose({
  allowAccountChange: async () => !switchWritesPending.value && !rhythmSaving.value && await allowDiscardPlan(),
})

async function switchAccount(qq: string) {
  const next = String(qq)
  if (!next || next === activeQQ.value || switchWritesPending.value) return
  if (planDirty.value && !(await allowDiscardPlan())) return
  planDirty.value = false
  cancelPendingPersist()
  activeQQ.value = next
  config.value = null
  autoPKState.value = null
  pkStatsError.value = false
  state.value = null
  activityProgressKey = ''
  inventory.value = null
  controlLogEntries.value = []
  pkLogEntries.value = []
  pkRead.value = controlRead.value = 'idle'
  plan.value = []
  friendOptions.value = []
  friendOptionsLoaded.value = false
  friendPopVisible.value = false
  batheFriendPopVisible.value = false
  friendPickKeyword.value = ''
  if (String(route.query.qq || '') !== next) {
    router.replace({ query: { ...route.query, qq: next } }).catch(() => {})
  }
  void load()
}

function isCurrentLoad(qq: string, generation: number) {
  return qq === activeQQ.value && generation === loadGeneration
}

async function loadPKConfig(qq: string, generation: number) {
  pkConfigReady.value = false
  pkConfigLoading.value = true
  try {
    const { data } = await getAutoPKConfig(qq)
    if (!isCurrentLoad(qq, generation) || !data) return
    autoPKConfig.value = data
    opponentMode.value = data.opponent_mode || 'safe'
    opponentQQ.value = (data.opponent_whitelist?.[0] || data.opponent_qq) || ''
    autoPKEnabled.value = data.enabled
    recallOnHire.value = Boolean(data.recall_on_hire)
    recallOnHire75.value = Boolean(data.recall_on_hire_75)
    hireRecallInterval.value = Number(data.hire_recall_interval) || 2
    pkConfigReady.value = true
    void loadHireFriends()
  } catch { /* unresolved configuration must not be presented as disabled */ }
  finally { if (isCurrentLoad(qq, generation)) pkConfigLoading.value = false }
}

async function load() {
  const generation = ++loadGeneration
  loading.value = true
  pkConfigReady.value = false
  try {
    if (!accounts.value.length) {
      // The picker only needs local account names and expiry, not live bot state.
      const { data } = await getPetAccounts({ cached: true })
      if (generation !== loadGeneration) return
      accounts.value = data || []
    }
    if (!activeQQ.value) activeQQ.value = accounts.value.find(item => !item.expired)?.qq_number || ''
    const qq = activeQQ.value
    if (!qq) return
    if (!props.fixedQQ && String(route.query.qq || '') !== qq) router.replace({ query: { ...route.query, qq } }).catch(() => {})
    inventory.value = null
    friendOptions.value = []
    friendOptionsLoaded.value = false
    friendOptionsLoading.value = false
    friendPickKeyword.value = ''
    void loadInventory(qq, generation)
    const pendingConfig = getPetAutoControlConfig(qq)
    void loadPKConfig(qq, generation)
    void refreshLogs(true)
    const { data } = await pendingConfig
    if (!isCurrentLoad(qq, generation) || !data) return
    config.value = data
    applyForm(data)
    void loadActivityOptions(qq)
  } catch { /* the page exposes an inline retry, not an unchecked switch */ }
  finally {
    if (generation === loadGeneration) loading.value = false
  }
}
async function loadInventory(qq: string, generation = loadGeneration) {
  const key = `${generation}:${qq}`
  if (!qq || inventoryPendingKey === key) return
  inventoryPendingKey = key
  inventoryLoading.value = true
  inventoryReadAt = Date.now()
  inventoryError.value = ''
  try {
    const { data } = await getPetAutoControlInventory(qq)
    if (isCurrentLoad(qq, generation)) inventory.value = data
  } catch (error) {
    if (isCurrentLoad(qq, generation)) inventoryError.value = error instanceof Error ? error.message : '宠物库存加载失败'
  } finally {
    if (inventoryPendingKey === key) inventoryPendingKey = ''
    if (isCurrentLoad(qq, generation)) inventoryLoading.value = false
  }
}
async function loadActivityOptions(qq: string) {
  try {
    await loadWorkCareers(qq)
    if (qq !== activeQQ.value) return
    await Promise.all(plan.value.flatMap(item => [initializeWorkPlan(item, qq), initializeSchoolPlan(item, qq)]))
  } catch { /* 离线时职业分类/项目选项暂为空 */ }
}
async function ensureFriendOptions(qq: string) {
  if (!qq || friendOptionsLoaded.value || friendOptionsLoading.value) return
  friendOptionsLoading.value = true
  try {
    const response = await getPetFriends(qq)
    if (qq === activeQQ.value) {
      friendOptions.value = (response.data || []).filter(item => item.has_pet)
      friendOptionsLoaded.value = true
    }
  } catch { /* 弹层显示“暂无可选好友”，不弹全局错误 */ } finally { friendOptionsLoading.value = false }
}
function progressKey(latest: PetAutoControlState | null, entries: PetAutoControlLog[] | null) {
  const transition = entries?.find(item => item.success && (item.action === 'start' || item.action === 'complete'))
  return JSON.stringify([latest?.running, latest?.current_activity, latest?.current_option, transition?.id])
}
function refreshPK() {
  const qq = activeQQ.value
  if (!qq) return
  const generation = loadGeneration
  const request = ++pkRequest
  const isCurrent = () => request === pkRequest && isCurrentLoad(qq, generation)
  pkRead.value = 'loading'
  void getAutoPKState(qq).then(result => {
    if (!isCurrent()) return
    autoPKState.value = result.data
    pkStatsError.value = false
  }).catch(() => {
    if (isCurrent()) pkStatsError.value = true
  })
  void getAutoPKLogs(qq, pageSize).then(result => {
    if (!isCurrent()) return
    pkLogEntries.value = result.data || []
    pkRead.value = 'ready'
  }).catch(() => {
    if (isCurrent()) pkRead.value = 'error'
  })
}
async function refreshLogs(initial = false) {
  const qq = activeQQ.value.trim()
  const generation = loadGeneration
  if (!qq) return
  controlRead.value = 'loading'
  const request = ++logRequest
  const isCurrent = () => request === logRequest && isCurrentLoad(qq, generation)
  if (activeTab.value === 'pk') refreshPK()
  const [controlLogs, latestState] = await Promise.allSettled([
    getPetAutoControlLogs(qq, pageSize, 0).then(result => {
      if (isCurrent()) {
        controlLogEntries.value = result.data || []
        controlRead.value = 'ready'
      }
      return result
    }, error => {
      if (isCurrent()) controlRead.value = 'error'
      throw error
    }),
    getPetAutoControlState(qq).then(result => {
      if (isCurrent()) state.value = result.data
      return result
    }),
  ])
  if (!isCurrent()) return
  if (latestState.status !== 'fulfilled' || controlLogs.status !== 'fulfilled') return
  const nextKey = progressKey(latestState.value.data, controlLogs.value.data)
  const stockKey = JSON.stringify(controlLogs.value.data?.filter(item => ['feed', 'bathe', 'buy_food', 'buy_bath', 'native_care', 'native_friend_care', 'hire_feed'].includes(item.action)).map(item => item.id))
  if (stockKey !== inventoryReadKey || (activeTab.value === 'care' && Date.now() - inventoryReadAt >= 30_000)) {
    inventoryReadKey = stockKey
    if (!initial) void loadInventory(qq, generation)
  }
  if (nextKey !== activityProgressKey) {
    activityProgressKey = nextKey
    if (!initial) void syncActivityStatus()
  }
}
function changeStart(item: PlanItem, event: Event) {
  const input = event.target as HTMLInputElement
  try {
    item.plan_start_minute = parseStartTime(input.value)
    planDirty.value = true
  } finally {
    input.value = formatStartMinute(item.plan_start_minute)
  }
}

function movePlan(index: number, offset: number) {
  const target = index + offset
  if (target < 0 || target >= plan.value.length) return
  const [item] = plan.value.splice(index, 1)
  plan.value.splice(target, 0, item)
  planPage.value = Math.floor(target / planPageSize) + 1
  planDirty.value = true
}

function addPlan() {
  plan.value.push({
    id: createRequestId(), plan_start_minute: 0, activity_type: 'school',
    control_mode: 'count', count: 1, hours: 1, learning_target: '力量',
    school_option: '', school_options: [], school_options_loading: false,
    work_option: '', work_options: [], work_options_loading: false,
    work_hire_mode: 'none', work_hire_friend_qq: '',
  })
  planPage.value = Math.ceil(plan.value.length / planPageSize)
  planDirty.value = true
  if (activeQQ.value) void initializeSchoolPlan(plan.value[plan.value.length - 1], activeQQ.value)
}

function removePlan(index: number) {
  plan.value.splice(index, 1)
  planPage.value = Math.min(planPage.value, Math.ceil(plan.value.length / planPageSize) || 1)
  planDirty.value = true
}

function changeActivity(item: PlanItem) {
  item.work_hire_mode = 'none'
  item.work_hire_friend_qq = ''
  item.work_career_type = undefined
  item.work_option = ''
  item.work_sub_event_type = undefined
  item.work_options = []
  item.school_option = ''
  item.school_sub_event_type = undefined
  item.school_options = []
  if (activeQQ.value) {
    if (item.activity_type === 'school') void initializeSchoolPlan(item, activeQQ.value)
    else if (item.activity_type === 'work') void initializeWorkPlan(item, activeQQ.value)
  }
  planDirty.value = true
}
function changeWorkOption(item: PlanItem) {
  const option = item.work_options.find(candidate => candidate.name === item.work_option)
  item.work_sub_event_type = option?.sub_event_type
}

// 只有“保存每日计划”才提交计划草稿。照料设置的自动保存不能删除尚未选完的打工项。
function savePlan() {
  if (saving.value) return
  for (const [index, item] of plan.value.entries()) {
    const warn = (message: string) => {
      planPage.value = Math.floor(index / planPageSize) + 1
      ElMessage.warning(`第 ${index + 1} 项，${message}`)
    }
    if (item.control_mode === 'count' && (!Number.isInteger(item.count) || item.count < 1)) return warn('请输入有效次数')
    if (item.control_mode === 'duration' && (!Number.isInteger(item.hours) || item.hours < 1 || item.hours > 24)) return warn('请输入 1 到 24 小时')
    if (item.activity_type === 'work') {
      if (item.work_career_type === undefined || !item.work_option || item.work_sub_event_type === undefined) return warn('请选择职业分类和打工项目')
      const { policy, error } = decodeSelection(item.work_hire_mode, item.work_hire_friend_qq)
      if (error) return warn(error)
      if (policy.mode === 'specified' && !policy.friend) return warn('请选择雇佣好友')
    }
  }
  cancelPendingPersist()
  void doPersist(true)
}

function buildNextConfig(old: PetAutoControlConfig, saveDraft: boolean): PetAutoControlConfig {
  const nextPlan = saveDraft ? plan.value.map(item => ({
    id: encodePlanId(item.id, item.plan_start_minute),
    activity: item.activity_type,
    control_mode: item.control_mode,
    count: item.control_mode === 'count' ? Math.trunc(item.count) : 0,
    hours: item.control_mode === 'duration' ? Math.trunc(item.hours) : 0,
    learning_target: item.activity_type === 'school' ? item.learning_target : undefined,
    school_option: item.activity_type === 'school' ? (item.school_option || undefined) : undefined,
    school_sub_event_type: item.activity_type === 'school' ? item.school_sub_event_type : undefined,
    work_career_type: item.activity_type === 'work' ? item.work_career_type : undefined,
    work_option: item.activity_type === 'work' ? item.work_option : undefined,
    work_sub_event_type: item.activity_type === 'work' ? item.work_sub_event_type : undefined,
    work_hire_mode: item.activity_type === 'work' ? item.work_hire_mode : undefined,
    work_hire_friend_qq: item.activity_type === 'work' && item.work_hire_mode === 'specified' ? item.work_hire_friend_qq : undefined,
    // 后端按计划 ID 保留最新进度。
    executed_count: 0, executed_seconds: 0, completed: false,
  })) : old.plan || []
  return {
    enabled: enabled.value, plan: nextPlan, learning_target: '', activity_order: order.value,
    school_count: 0, work_count: 0, adventure_count: 0, school_remaining: 0, work_remaining: 0, adventure_remaining: 0,
    school_executed: 0, work_executed: 0, adventure_executed: 0,
    school_control_mode: 'count', work_control_mode: 'count', adventure_control_mode: 'count',
    school_duration_seconds: 0, work_duration_seconds: 0, adventure_duration_seconds: 0,
    school_duration_executed: 0, work_duration_executed: 0, adventure_duration_executed: 0,
    work_option: '',
    auto_feed_enabled: feedEnabled.value, auto_feed_threshold: feedThreshold.value, auto_feed_food: feedFood.value,
    care_cooldown_seconds: careCooldownSeconds.value,
    auto_bathe_enabled: batheEnabled.value, auto_bathe_threshold: batheThreshold.value, auto_bathe_item: bathItem.value,
    encourage_probability: saveDraft ? probability.value : (old.encourage_probability ?? 100),
    auto_poke_enabled: autoPokeEnabled.value, auto_poke_start_time: autoPokeStartTime.value,
    auto_poke_daily_count: old?.auto_poke_daily_count || 0, auto_poke_interval_seconds: 1,
    auto_poke_last_run_at: old?.auto_poke_last_run_at || '', auto_poke_last_friend_qq: old?.auto_poke_last_friend_qq || '',
    auto_feed_friend_enabled: feedFriendEnabled.value, auto_feed_friend_daily_limit: feedFriendDailyLimit.value,
    auto_feed_friend_daily_count: old?.auto_feed_friend_daily_count || 0, auto_feed_friend_interval_seconds: feedFriendInterval.value,
    auto_feed_friend_last_run_at: old?.auto_feed_friend_last_run_at || '', auto_feed_friend_last_friend_qq: old?.auto_feed_friend_last_friend_qq || '',
    auto_feed_friend_food_id: feedFriendFoodID.value,
    auto_feed_friend_threshold: feedFriendThreshold.value,
    auto_hire_enabled: hireEnabled.value, auto_hire_whitelist: parseWhitelistText(hireWhitelistText.value), auto_poke_friend_enabled: false,
    auto_feed_friend_whitelist: feedFriendWhitelist.value,
    auto_bathe_friend_enabled: batheFriendEnabled.value,
    auto_bathe_friend_daily_limit: batheFriendDailyLimit.value,
    auto_bathe_friend_daily_count: old?.auto_bathe_friend_daily_count || 0,
    auto_bathe_friend_interval_seconds: batheFriendInterval.value,
    auto_bathe_friend_last_run_at: old?.auto_bathe_friend_last_run_at || '',
    auto_bathe_friend_last_friend_qq: old?.auto_bathe_friend_last_friend_qq || '',
    auto_bathe_friend_item: batheFriendItem.value,
    auto_bathe_friend_threshold: batheFriendThreshold.value,
    auto_bathe_friend_whitelist: batheFriendWhitelist.value,
    auto_coin_bag_self_enabled: coinBagSelfEnabled.value, auto_coin_bag_friend_enabled: coinBagFriendEnabled.value,
    auto_coin_bag_friend_interval_seconds: Math.min(30, Math.max(3, coinBagScanIntervalMin.value)) * 60,
    auto_coin_bag_friend_recheck_seconds: 10800,
    auto_coin_bag_friend_whitelist: parseWhitelistText(coinBagFriendWhitelistText.value),
    auto_daily_share_enabled: old.auto_daily_share_enabled,
    auto_touch_friend_enabled: touchFriendEnabled.value,
    last_reset_date: old?.last_reset_date || '',
  }
}
let persistTimer: ReturnType<typeof setTimeout> | null = null
let persistAgain = false
const switchPending = ref<Partial<Record<keyof PetAutoControlConfig, boolean>>>({})
const switchWritesPending = computed(() => Object.values(switchPending.value).some(Boolean) || pkSaving.value || recallSaving.value || welfareSaving.value || saving.value)
const switchDisabled = computed(() => loading.value || !config.value)
async function updateSwitch(field: keyof PetAutoControlConfig, next: unknown, apply: (value: boolean) => void) {
  const qq = activeQQ.value
  if (!qq || switchDisabled.value || switchPending.value[field] || typeof next !== 'boolean') return
  switchPending.value[field] = true
  try {
    const result = (await savePetAutoControlSwitch(qq, field, next)).data
    if (result?.enabled !== next) throw new Error('服务器未确认开关状态')
    if (activeQQ.value === qq) apply(result.enabled)
    ElMessage.success(next ? '开关已开启' : '开关已关闭')
  } catch {
    // The response may have been lost after a successful commit. Read back
    // the stored bit rather than blindly submitting another update.
    try {
      const saved = (await getPetAutoControlConfig(qq)).data
      if (!saved || typeof saved[field] !== 'boolean') throw new Error('未读到开关状态')
      if (activeQQ.value === qq) apply(Boolean(saved[field]))
      if (saved[field] === next) ElMessage.success('开关已保存')
      else ElMessage.error('开关未保存，已显示服务器状态')
    } catch {
      ElMessage.error('无法确认开关是否保存，请重新加载页面核对')
    }
  } finally {
    switchPending.value[field] = false
  }
}
function schedulePersist() {
  if (persistTimer) clearTimeout(persistTimer)
  persistTimer = setTimeout(() => { persistTimer = null; void doPersist() }, 500)
}
// 切换账号或离开页面时取消待发保存，避免把上一个账号的残留改动写入新账号
function cancelPendingPersist() {
  if (persistTimer) { clearTimeout(persistTimer); persistTimer = null }
  persistAgain = false
}
async function doPersist(saveDraft = false) {
  if (!activeQQ.value || !config.value) return
  const qq = activeQQ.value
  const generation = loadGeneration
  // 保存进行中又有新改动：标记后在本轮结束后补存，避免静默丢改动
  if (saving.value) { persistAgain = true; return }
  saving.value = true
  try {
    const saved = (await savePetAutoControlConfig(qq, buildNextConfig(config.value, saveDraft))).data
    if (!isCurrentLoad(qq, generation)) return
    if (!saved) throw new Error('未能确认保存结果')
    config.value = saved
    if (saveDraft) {
      for (const item of plan.value) item.id = encodePlanId(item.id, item.plan_start_minute)
      planDirty.value = false
    }
    coinBagScanIntervalMin.value = Math.min(30, Math.max(3, Math.round((saved.auto_coin_bag_friend_interval_seconds ?? 300) / 60)))
    ElMessage.success(saveDraft ? '每日计划已保存' : '已保存')
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '保存失败')
  } finally {
    saving.value = false
    if (persistAgain) { persistAgain = false; void doPersist() }
  }
}
function parseWhitelistText(text: string = ""): string[] {
  const seen = new Set<string>()
  const result: string[] = []
  for (const raw of text.split(/[,，、\s]+/)) {
    const qq = raw.trim()
    if (qq && !seen.has(qq)) { seen.add(qq); result.push(qq) }
  }
  return result
}
function friendLabel(qq: string) {
  const f = friendOptions.value.find(item => String(item.friend_qq) === qq)
  return f ? `${f.nickname || f.friend_qq}（${f.friend_qq}）` : `账号 ${qq}`
}
function removeFeedFriend(qq: string) {
  feedFriendWhitelist.value = feedFriendWhitelist.value.filter(item => item !== qq)
  schedulePersist()
}
function removeBatheFriend(qq: string) {
  batheFriendWhitelist.value = batheFriendWhitelist.value.filter(item => item !== qq)
  schedulePersist()
}
function formatDuration(seconds: number | undefined) { const hours = Math.max(0, Number(seconds) || 0) / 3600; return `${Number.isInteger(hours) ? hours : Number(hours.toFixed(2))} 小时` }
// 最近执行时间：RFC3339 转「MM-DD HH:mm」，空值显示暂无。
function formatLastRunTime(value?: string): string {
  if (!value) return '暂无'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return '暂无'
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`
}
function inventoryNameMatches(item: Record<string, unknown>, name: string) {
  return ['name', 'food_name', 'item_name', 'title'].some(key => item[key] === name)
}
const selectedFoodStock = computed(() => inventoryStock(inventory.value?.food_inventory, item => inventoryNameMatches(item, feedFood.value)))
const selectedBathStock = computed(() => {
  const stock = inventory.value?.bath_inventory
  if (stock == null) return
  const selected = bathCatalogItems.value.find(item => item.name === bathItem.value)
  const count = inventoryStock(stock, item => selected ? String(item.item_id) === selected.id : inventoryNameMatches(item, bathItem.value))
  return count ?? (selected && Array.isArray(stock) ? 0 : undefined)
})
const foodCatalogItems = computed<CatalogOption[]>(() => extractCatalogItems(inventory.value?.food_shop, 'food_id'))
const bathCatalogItems = computed<CatalogOption[]>(() => extractCatalogItems(inventory.value?.bath_catalog, 'item_id'))
function executed(type: PetActivityType) { return config.value?.[`${type}_executed` as 'school_executed'] || 0 }
function durationExecuted(type: PetActivityType) { return config.value?.[`${type}_duration_executed` as 'school_duration_executed'] || 0 }
const currentProgress = computed(() => {
  const items = config.value?.plan || []
  const index = items.findIndex(item => !item.completed)
  if (index < 0) return null
  const item = items[index]
  if (item.control_mode === 'count') {
    const current = Math.min(item.executed_count || 0, item.count)
    return { index: index + 1, activity: item.activity, text: `${current}次 / ${item.count}次`, percentage: item.count ? Math.min(100, current / item.count * 100) : 0 }
  }
  const current = Math.min(item.executed_seconds || 0, item.hours * 3600)
  return { index: index + 1, activity: item.activity, text: `${formatDuration(current)} / ${item.hours} 小时`, percentage: item.hours ? Math.min(100, current / (item.hours * 3600) * 100) : 0 }
})

// 今日主动 PK 收益：把后端汇总的各类奖励拼成「金币+98、心情值+4」，负数保留负号。
const todayPKRewardText = computed(() => {
  const rewards = autoPKState.value?.today_rewards || []
  if (!rewards.length) return '暂无'
  return rewards.map(item => {
    const sign = item.amount > 0 ? '+' : ''
    return `${item.name}${sign}${item.amount}`
  }).join('、')
})
const logLabels: Record<string, Record<string, string>> = {
  plan: {
    start: '启动', complete: '完成', settle: '结算', encourage: '鼓励', state: '活动状态', status: '状态查询',
    reset: '重置', config: '任务设置', options: '活动选项', overview: '宠物概况', precheck: '启动检查',
    study_milk: '学习 · 高钙奶', study_yogurt: '学习 · 咕噜酸奶', work_tea: '打工 · 波波奶茶', work_coffee: '打工 · 元气美式',
  },
  care: {
    feed: '喂食', bathe: '洗护', feed_friend: '喂好友', bathe_friend: '给好友清洁', buy_food: '食物补货',
    buy_bath: '洗护补货', feed_inventory: '读取食物库存', bath_inventory: '读取洗护库存', bath_catalog: '洗护目录',
    vitals: '读取宠物数值', pet_profile: '本人宠物资料', care_restricted: '照顾限制', native_care: '一键照顾', native_friend_care: '一键照顾好友',
  },
  poke: {
    poke: '踩一踩', poke_friend: '踩一踩', touch_friend: '摸一摸', hire: '雇佣好友', hire_check: '雇佣筛选', hire_feed: '雇佣后喂食',
    coin_bag_self: '自己福袋', coin_bag_friend: '好友福袋', coin_bag_self_share: '分享自己福袋', coin_bag_friend_share: '分享好友福袋',
    touch_check: '摸一摸前置检查', friend_sync: '好友宠物资料同步',
  },
  welfare: {
    welfare_check: '每日福利检查',
    daily_share: '每日分享金币', work_ad_gold: '打工广告金币', free_milk: '免费高钙奶', ad_milk: '广告高钙奶',
    daily_cookie: '每日入口饼干', member_reward: '会员奖励', christmas: '圣诞活动',
  },
}
const pkLabels = new Map(Object.entries({
  start: '发起挑战', settle: 'PK 结算', hire_detected: '检测到被雇佣', hire_recall: '被雇佣自动召回',
  care_bathe: 'PK 洗护', care_feed: 'PK 喂食', care_buy_food: 'PK 食物补货', care_buy_bath: 'PK 洗护补货',
  guard: 'PK 检查', skip: '跳过挑战', status: 'PK 状态', start_scheduler: '启动自动 PK', stop_scheduler: '停止自动 PK',
}))
function logStatus(log: PetAutoControlLog | AutoPKLog): Pick<ExecutionLog, 'tag' | 'tagType'> {
  if (log.action === 'skip') return { tag: '已跳过', tagType: 'info' }
  if (!log.success) {
    const pending = /待确认|未确认|未知|尚未确认/.test(log.message)
    return { tag: pending ? '待确认' : '未完成', tagType: 'warning' }
  }
  if (log.action === 'config') return { tag: '设置', tagType: 'info' }
  return { tag: '成功', tagType: 'success' }
}
function mergeLogs(controlLogs: PetAutoControlLog[], pkLogs: AutoPKLog[]): ExecutionLog[] {
  const tasks = controlLogs.map(log => {
    const configKey = log.action === 'config' ? log.details?.replace(/^auto_/, '').replace(/_enabled$/, '') : ''
    const action = configKey || log.action
    const group = Object.entries(logLabels).find(([, names]) => Object.hasOwn(names, action))
    const name = group?.[1][action] || (log.action === 'config' ? '任务设置' : log.action)
    const activity = log.activity && ['start', 'complete', 'settle', 'encourage'].includes(log.action) ? labels[log.activity] : ''
    return {
      key: 'control-' + log.id, module: group?.[0] || 'plan', ...logStatus(log),
      alsoInPlan: log.action === 'work_ad_gold',
      label: [activity, name, log.option_name].filter(Boolean).join(' · '),
      message: !log.success && log.details?.trim() && !/^[\[{]/.test(log.details.trim())
        && /失败|错误|至少需要|不可用|不支持|已移除|今日已|不足|超时|未连接|未授权|action|timeout|deadline|connection|error/i.test(log.details)
        && !log.message.includes(log.details.trim())
        ? `${log.message}：${log.details.trim()}` : log.message,
      created_at: log.created_at,
    }
  })
  const battles = pkLogs.map(log => ({
    key: 'pk-' + log.id, module: 'pk', ...logStatus(log), label: pkLabels.get(log.action) || log.action,
    message: log.message, created_at: log.created_at,
  }))
  return [...tasks, ...battles].sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at))
}

async function toggleAutoPK() {
  const qq = activeQQ.value
  if (!qq || !pkConfigReady.value || pkSaving.value) return
  const desired = autoPKEnabled.value
  pkSaving.value = true
  try {
    if (desired) await startAutoPK(qq)
    else await stopAutoPK(qq)
    if (activeQQ.value === qq) autoPKConfig.value = { ...autoPKConfig.value, enabled: desired }
    ElMessage.success(desired ? '自动 PK 已启用' : '自动 PK 已停用')
  } catch (error) {
    if (activeQQ.value === qq) {
      const current = await getAutoPKConfig(qq).then(r => r.data).catch(() => null)
      if (current) autoPKConfig.value = current
      autoPKEnabled.value = autoPKConfig.value.enabled
      ElMessage.error(current ? '请核对服务器返回的自动 PK 开关状态' : '无法确认自动 PK 开关，请重新加载页面核对')
    }
  } finally { pkSaving.value = false }
}
async function saveRecallConfig() {
  const qq = activeQQ.value
  if (!qq || !pkConfigReady.value || recallSaving.value) return
  recallSaving.value = true
  try {
    const saved = await saveAutoPKRecallConfig(qq, recallOnHire.value, recallOnHire75.value, hireRecallInterval.value)
    if (saved.data) {
      autoPKConfig.value = { ...autoPKConfig.value, recall_on_hire: saved.data.recall_on_hire, recall_on_hire_75: saved.data.recall_on_hire_75, hire_recall_interval: saved.data.hire_recall_interval }
      recallOnHire.value = Boolean(saved.data.recall_on_hire)
      recallOnHire75.value = Boolean(saved.data.recall_on_hire_75)
      hireRecallInterval.value = Number(saved.data.hire_recall_interval) || 2
    }
    ElMessage.success('召回设置已保存')
  } catch (error) {
    const current = await getAutoPKConfig(qq).then(r => r.data).catch(() => null)
    if (current) autoPKConfig.value = current
    recallOnHire.value = Boolean(autoPKConfig.value.recall_on_hire)
    recallOnHire75.value = Boolean(autoPKConfig.value.recall_on_hire_75)
    hireRecallInterval.value = Number(autoPKConfig.value.hire_recall_interval) || 2
    ElMessage.error(current ? '请核对服务器返回的召回设置' : '无法确认召回设置，请重新加载页面核对')
  } finally { recallSaving.value = false }
}
onBeforeRouteLeave(() => {
  if (!switchWritesPending.value) return allowDiscardPlan()
  ElMessage.warning('正在确认开关状态，请稍候')
  return false
})
function confirmLeavingWhileSaving(event: BeforeUnloadEvent) {
  event.preventDefault()
  event.returnValue = true
}
watch(() => switchWritesPending.value || planDirty.value, pending => {
  if (pending) window.addEventListener('beforeunload', confirmLeavingWhileSaving)
  else window.removeEventListener('beforeunload', confirmLeavingWhileSaving)
}, { flush: 'sync' })
function refreshVisible() {
  if (!document.hidden && !loading.value) void refreshLogs()
}
onMounted(() => {
  void load()
  runtimeTimer = setInterval(refreshVisible, 15000)
  document.addEventListener('visibilitychange', refreshVisible)
})
onUnmounted(() => {
  loadGeneration++
  historyRequest++
  document.removeEventListener('visibilitychange', refreshVisible)
  if (runtimeTimer) clearInterval(runtimeTimer)
  cancelPendingPersist()
  window.removeEventListener('beforeunload', confirmLeavingWhileSaving)
})
</script>
<template>
  <el-card v-loading="loading" class="auto-hub">
    <header v-if="!fixedQQ" class="control-head">
      <h1>自动控制</h1>
    <div class="pet-account-switcher" role="group" aria-label="切换账号">
      <button v-for="account in accounts" :key="account.qq_number" type="button" class="pet-account-button"
        :disabled="switchWritesPending || rhythmSaving" :class="{ 'is-active': activeQQ === account.qq_number }" @click="switchAccount(account.qq_number)">
        <span class="pet-account-button-name">{{ account.nickname || account.qq_number }}</span>
        <span class="pet-account-button-qq">QQ {{ account.qq_number }}</span>
      </button>
    </div>
      <el-button @click="router.push('/pet')">返回小屋</el-button>
    </header>
    <el-empty v-if="!fixedQQ && !loading && !accounts.length" description="先添加一位在线的 QQ 伙伴，再来安排照料吧" />
    <template v-if="activeQQ">
      <nav ref="moduleNav" class="auto-module-nav" aria-label="自动控制功能">
        <button v-for="item in modules" :key="item.id" class="auto-module-tab" type="button"
          :aria-label="item.title" :disabled="switchWritesPending || rhythmSaving || recalling" :class="{ 'is-active': activeTab === item.id }" :aria-current="activeTab === item.id ? 'page' : undefined"
          @click="showModule(item.id)">
          <el-icon aria-hidden="true"><component :is="item.icon" /></el-icon>
          <span v-if="item.id === 'pk'" class="compact-pk">PK/召回</span>
          <span :class="{ 'full-pk': item.id === 'pk' }">{{ item.title }}</span>
          <i v-if="item.enabled" class="module-dot" title="有功能已开启" aria-hidden="true"></i>
        </button>
      </nav>
      <section class="auto-module-panel" :class="'is-' + activeTab" :aria-label="activeModule.title">
        <div v-if="!config && !loading && !['pk', 'welfare'].includes(activeTab)" role="status">
          未能读取开关状态 <el-button size="small" @click="load">重新读取</el-button>
        </div>
        <div v-if="config" v-show="activeTab === 'plan'" class="plan-dashboard">
          <section class="dashboard-card runtime-card"><div class="runtime-heading"><h3>账号与运行状态</h3><el-button size="small" :loading="recalling" :disabled="!displayRunning || recalling || switchWritesPending" @click="recallCurrentActivity">召回当前活动</el-button></div>
            <label class="runtime-main"><el-switch aria-label="主活动" :model-value="enabled" :loading="switchPending.enabled" :disabled="switchDisabled" @change="updateSwitch('enabled', $event, v => enabled = v)" /><strong>主活动</strong><span>{{ enabled ? '已开启' : '已停用' }}</span></label>
          <div class="auto-plan-runtime">
            <div><span>运行状态</span><strong>{{ awaitingConfirmation ? '待确认' : displayRunning ? '运行中' : startProtection?.paused ? '主活动已暂停' : startProtection ? '等待重试' : enabled ? '等待中' : '已停用' }}</strong></div>
            <div><span>当前活动</span><strong>{{ displayActivity ? labels[displayActivity] : '暂无' }}</strong></div>
            <div><span>活动剩余</span><strong role="timer" style="font-variant-numeric: tabular-nums" title="本地实时倒计时，定期同步游戏状态">{{ activityRemainingText }}</strong></div>
          </div>
          <p v-if="enabled && state?.message" class="auto-module-note">{{ state.message }}</p>
</section>
          <section class="dashboard-card daily-strip">
          <div v-if="currentProgress" class="auto-plan-progress">
            <span>当前条目进度<strong>第 {{ currentProgress.index }} 项 · {{ labels[currentProgress.activity] }} · {{ currentProgress.text }}</strong></span>
            <el-progress :percentage="currentProgress.percentage" :show-text="false" />
          </div>
          <p v-else-if="config.plan?.length" class="auto-module-note">今日计划已完成</p>
          <div class="auto-stat-grid">
            <div v-for="type in (['school', 'work', 'adventure'] as PetActivityType[])" :key="type">
              <span>今日{{ labels[type] }}</span>
              <strong>{{ executed(type) }} <small>次</small></strong>
              <small>累计 {{ formatDuration(durationExecuted(type)) }}</small>
            </div>
          </div>
</section>
          <section class="dashboard-card plan-editor"><div class="auto-section-title">
            <div><h3>每日活动计划</h3><p>主活动开关只控制学习、打工和冒险。其他模块独立运行。</p></div>
            <el-button size="small" type="primary" :disabled="saving" @click="addPlan">新增条目</el-button>
          </div>
          <el-alert v-if="startProtection" type="warning" :closable="false" show-icon
            :title="startProtection.paused ? '游戏端限制（135080）：主活动已暂停' : `游戏端限制（135080）：连续失败 ${startProtection.failures}/3`">
            <span v-if="startProtection.paused">连续失败 3 次。确认游戏端限制已解除后，重新添加一条有效任务并保存，才会解除本站暂停；不会解除游戏端限制。</span>
            <span v-else>失败后暂停 2 分钟，最早 {{ formatDateTime(startProtection.retry_at) }}（北京时间）在下一轮检查时再试。</span>
          </el-alert>
          <button v-if="!plan.length" class="plan-empty" type="button" :disabled="saving" @click="addPlan">＋ 添加第一项计划</button>
          <div v-for="(item,index) in visiblePlans" :key="item.id" class="auto-plan-item">
            <div class="auto-plan-item-top">
              <span class="auto-plan-number">{{ planOffset + index + 1 }}</span>
              <strong>{{ labels[item.activity_type] }}</strong>
              <div>
                <el-button text :disabled="saving || planOffset + index === 0" @click="movePlan(planOffset + index,-1)">上移</el-button>
                <el-button text :disabled="saving || planOffset + index === plan.length - 1" @click="movePlan(planOffset + index,1)">下移</el-button>
                <el-button text type="danger" :disabled="saving" @click="removePlan(planOffset + index)">删除</el-button>
              </div>
            </div>
            <el-form class="auto-plan-fields" label-position="top" :disabled="saving">
              <el-form-item label="活动类型">
                <el-select v-model="item.activity_type" @change="changeActivity(item)">
                  <el-option v-for="(label,type) in labels" :key="type" :label="label" :value="type" />
                </el-select>
              </el-form-item>
              <el-form-item label="开始判断时间">
                <div class="plan-start-control">
                  <input class="plan-start-time" type="time" step="60" min="00:00" max="23:59"
                    :value="formatStartMinute(item.plan_start_minute)" :disabled="saving" aria-label="开始判断时间"
                    title="北京时间，未到该时间时，本项和后续安排等待。" @change="changeStart(item, $event)" />
                  <small class="plan-start-zone">北京时间</small>
                </div>
              </el-form-item>
              <el-form-item label="完成方式">
                <el-radio-group v-model="item.control_mode" @change="planDirty = true">
                  <el-radio-button value="count">按次数</el-radio-button>
                  <el-radio-button value="duration">按时长</el-radio-button>
                </el-radio-group>
              </el-form-item>
              <el-form-item :label="item.control_mode === 'count' ? '执行次数' : '累计时长（小时）'">
                <el-input-number v-if="item.control_mode === 'count'" v-model="item.count" :min="1" :precision="0" @change="planDirty = true" />
                <el-input-number v-else v-model="item.hours" :min="1" :max="24" :precision="0" @change="planDirty = true" />
              </el-form-item>
              <template v-if="item.activity_type === 'school'">
                <el-form-item label="学习属性">
                  <el-select v-model="item.learning_target" @change="changeLearningTarget(item); planDirty = true">
                    <el-option v-for="target in ['力量','智力','魅力','随机']" :key="target" :value="target" :label="target" />
                  </el-select>
                </el-form-item>
                <el-form-item label="课程">
                  <el-select v-model="item.school_option" placeholder="可选课程" clearable :loading="item.school_options_loading" @change="changeSchoolOption(item); planDirty = true">
                    <el-option v-for="option in schoolOptionsFor(item)" :key="`${option.name}-${option.sub_event_type}`" :label="`${option.name}（${option.duration || ''}）`" :value="option.name || ''" :disabled="option.can_do === false" />
                  </el-select>
                </el-form-item>
              </template>
              <template v-else-if="item.activity_type === 'work'">
                <el-form-item label="职业分类">
                  <el-select v-model="item.work_career_type" placeholder="选择职业分类" @change="planDirty = true; changeWorkCareer(item)">
                    <el-option v-for="career in workCareers" :key="career.career_type" :label="career.name || `职业 ${career.career_type}`" :value="career.career_type" :disabled="career.status_code !== undefined && career.status_code !== 0">
                      <span>{{ career.name || `职业 ${career.career_type}` }}</span><small v-if="career.status_code !== undefined && career.status_code !== 0"> · {{ career.message || '暂不可用' }}</small>
                    </el-option>
                  </el-select>
                </el-form-item>
                <el-form-item label="打工项目">
                  <el-select v-model="item.work_option" placeholder="选择打工项目" :disabled="saving || item.work_career_type === undefined" :loading="item.work_options_loading" @change="changeWorkOption(item); planDirty = true">
                    <el-option v-for="option in item.work_options" :key="`${option.name}-${option.sub_event_type}`" :label="`${option.name}（${option.duration || option.duration_seconds || 0}）`" :value="option.name" />
                  </el-select>
                </el-form-item>
              </template>
            </el-form>
            <WorkHireSelector v-if="item.activity_type === 'work'" :qq="activeQQ" :disabled="saving"
              v-model:mode="item.work_hire_mode" v-model:friendQQ="item.work_hire_friend_qq" @change="planDirty = true" />
          </div>
          <el-pagination v-if="plan.length > planPageSize" class="auto-pagination" v-model:current-page="planPage"
            :page-size="planPageSize" :total="plan.length" layout="prev, pager, next" />
          <div class="auto-plan-encourage">
            <strong>活动鼓励概率 · {{ probability }}%</strong>

            <el-slider v-model="probability" :min="0" :max="100" :disabled="saving" show-input @change="planDirty = true" />
          </div>
          <div class="auto-save-row">
            <span>{{ planDirty ? '有未保存的修改' : '计划和鼓励概率在保存后生效' }}</span>
            <el-button type="primary" :loading="saving" :disabled="!planDirty" @click="savePlan">保存每日计划</el-button>
          </div>
</section>
          <section class="dashboard-card"><h3>任务加成道具</h3>
              <DailyWelfarePanel :qq="activeQQ" :active="activeTab === 'plan'" group="boost" @saving="welfareSaving = $event" />
            </section>
          <section class="dashboard-card"><h3>作息与节奏</h3><RhythmPanel :key="activeQQ" :qq="activeQQ" @configured="rhythmConfigured = $event" @saving="rhythmSaving = $event" /></section>
        </div>

        <div v-if="config" v-show="activeTab === 'care'" class="care-settings">
        <div class="dashboard-card" style="display:flex;align-items:center;gap:12px;flex-wrap:wrap">
          <strong>自动养护冷却</strong>
          <el-input-number v-model="careCooldownSeconds" aria-label="自动养护冷却秒数" :min="5" :max="3600" @change="schedulePersist" />
          <span>秒 · 喂食和洗护共用，修改后自动保存</span>
          <el-button :loading="inventoryLoading" @click="loadInventory(activeQQ)">刷新库存</el-button>
        </div>
        <el-alert v-if="inventoryError" :title="inventoryError" type="error" :closable="false" show-icon>
          <el-button text type="primary" @click="loadInventory(activeQQ)">重试</el-button>
        </el-alert>
        <div class="pet-auto-care-grid">
          <div class="pet-auto-care-card pet-auto-care-card-food">
            <div class="pet-auto-care-head">
              <span class="pet-auto-care-icon">食</span>
              <div><strong>自动喂食</strong><small>按阈值喂食，饼干用完自动购买</small></div>
              <el-switch :model-value="feedEnabled" :loading="switchPending.auto_feed_enabled" :disabled="switchDisabled" @change="updateSwitch('auto_feed_enabled', $event, v => feedEnabled = v)" />
            </div>
            <div class="pet-auto-care-item">
              <label>选择食物</label>
              <el-select v-model="feedFood" placeholder="选择食物" :loading="inventoryLoading" @change="schedulePersist">
                <el-option v-for="item in foodCatalogItems" :key="item.id" :value="item.name" :label="item.name">
                  <template #default><span>{{ item.name }}</span><small v-if="item.description"> · {{ item.description }}</small></template>
                </el-option>
              </el-select>
            </div>
            <div class="pet-auto-care-stock"><span>当前库存</span><strong>{{ selectedFoodStock ?? '未知' }}<small v-if="selectedFoodStock !== undefined"> 份{{ feedFood }}</small></strong></div>
            <div class="pet-auto-care-threshold"><label>饥饿值低于</label><el-input-number v-model="feedThreshold" :min="0" :max="100" :precision="0" controls-position="right" @change="schedulePersist" /><span>时喂食</span></div>
          </div>
          <div class="pet-auto-care-card pet-auto-care-card-bath">
            <div class="pet-auto-care-head">
              <span class="pet-auto-care-icon">洗</span>
              <div><strong>自动洗护</strong><small>按阈值洗护，用品用完自动购买</small></div>
              <el-switch :model-value="batheEnabled" :loading="switchPending.auto_bathe_enabled" :disabled="switchDisabled" @change="updateSwitch('auto_bathe_enabled', $event, v => batheEnabled = v)" />
            </div>
            <div class="pet-auto-care-item">
              <label>洗护用品</label>
              <el-select v-model="bathItem" placeholder="选择洗护用品" :loading="inventoryLoading" @change="schedulePersist">
                <el-option v-for="item in bathCatalogItems" :key="item.id" :value="item.name" :label="item.name">
                  <template #default><span>{{ item.name }}</span><small v-if="item.description"> · {{ item.description }}</small></template>
                </el-option>
              </el-select>
            </div>
            <div class="pet-auto-care-stock"><span>当前库存</span><strong>{{ selectedBathStock ?? '未知' }}<small v-if="selectedBathStock !== undefined"> 份{{ bathItem }}</small></strong></div>
            <div class="pet-auto-care-threshold"><label>清洁值低于</label><el-input-number v-model="batheThreshold" :min="0" :max="100" :precision="0" controls-position="right" @change="schedulePersist" /><span>时洗护</span></div>
          </div>
        </div>
          <div class="friend-care-pair">
        <div class="pet-auto-control-section">
          <div class="pet-auto-control-section-title pet-auto-control-section-title-row"><span>自动喂食好友</span>
            <el-tooltip placement="top" content="循环为有宠物且好友管理刷新绑定了pet ID的好友喂食"><el-icon class="pac-info"><QuestionFilled /></el-icon></el-tooltip>
            <el-switch :model-value="feedFriendEnabled" :loading="switchPending.auto_feed_friend_enabled" :disabled="switchDisabled" style="margin-left:auto" @change="updateSwitch('auto_feed_friend_enabled', $event, v => feedFriendEnabled = v)" />
          </div>
          <div class="pac-feed-grid">
            <div class="pac-feed-field">
              <span class="pac-inline-label">每日次数上限</span>
              <el-input-number v-model="feedFriendDailyLimit" :min="0" :step="1" @change="schedulePersist" />
              <small>0 表示不限</small>
            </div>
            <div class="pac-feed-field">
              <span class="pac-inline-label">执行间隔（秒）</span>
              <el-input-number v-model="feedFriendInterval" :min="1" :step="1" @change="schedulePersist" />
            </div>
            <div class="pac-feed-field">
              <span class="pac-inline-label">饥饿值低于</span>
              <el-input-number v-model="feedFriendThreshold" :min="0" :max="100" :precision="0" controls-position="right" @change="schedulePersist" />
              <small>才喂食</small>
            </div>
            <div class="pac-feed-field">
              <span class="pac-inline-label">喂食食物</span>
              <el-select v-model="feedFriendFoodID" placeholder="默认饼干" clearable :loading="inventoryLoading" @change="schedulePersist">
                <el-option v-for="item in foodCatalogItems" :key="item.id" :value="item.id" :label="item.name">
                  <template #default><span>{{ item.name }}</span><small v-if="item.description"> · {{ item.description }}</small></template>
                </el-option>
              </el-select>
              <small>留空默认喂食饼干，可自行选择</small>
            </div>
          </div>
          <el-popover v-model:visible="friendPopVisible" :width="300" placement="bottom-start" trigger="click" popper-class="friend-pick-popover" @show="ensureFriendOptions(activeQQ)">
            <template #reference><div class="friend-pick-box" :class="{ 'is-placeholder': !feedFriendWhitelist.length }"><template v-if="feedFriendWhitelist.length"><span v-for="qq in feedFriendWhitelist" :key="qq" class="friend-pick-tag">{{ friendLabel(qq) }}<i class="friend-pick-tag-x" @click.stop="removeFeedFriend(qq)">×</i></span></template><span v-else class="friend-pick-placeholder">点这里勾选好友，留空喂食全部</span></div></template>
            <div class="friend-pick-panel"><div v-if="friendOptionsLoading" class="friend-pick-empty">好友加载中…</div><div v-else-if="!friendOptions.length" class="friend-pick-empty">暂无可选好友（仅列有宠物的）</div><template v-else><div class="friend-pick-search"><el-input v-model="friendPickKeyword" size="small" clearable placeholder="搜索昵称或 QQ 号" /></div><el-checkbox-group v-if="filteredFriendOptions.length" v-model="feedFriendWhitelist" class="friend-pick-group"><div v-for="f in filteredFriendOptions" :key="f.friend_qq" class="friend-pick-item"><el-checkbox :value="String(f.friend_qq)">{{ f.nickname || f.friend_qq }}（{{ f.friend_qq }}）</el-checkbox></div></el-checkbox-group><div v-else class="friend-pick-empty">没有匹配的好友</div></template><div class="friend-pick-actions"><el-button size="small" text @click="feedFriendWhitelist = []">清空</el-button><el-button size="small" type="primary" @click="friendPopVisible = false; schedulePersist()">完成</el-button></div></div>
          </el-popover>
          <div class="pac-mini-stats"><div><span>今日已执行</span><strong>{{ config?.auto_feed_friend_daily_count || 0 }} 次</strong></div><div><span>最近好友</span><strong>{{ config?.auto_feed_friend_last_friend_qq || '暂无' }}</strong></div></div>
        </div>

        <div class="pet-auto-control-section">
          <div class="pet-auto-control-section-title pet-auto-control-section-title-row"><span>自动给好友清洁</span>
            <el-tooltip placement="top" content="循环为有宠物且好友管理刷新绑定了pet ID的好友洗护，消耗自己的洗护用品，库存不足自动补货"><el-icon class="pac-info"><QuestionFilled /></el-icon></el-tooltip>
            <el-switch :model-value="batheFriendEnabled" :loading="switchPending.auto_bathe_friend_enabled" :disabled="switchDisabled" style="margin-left:auto" @change="updateSwitch('auto_bathe_friend_enabled', $event, v => batheFriendEnabled = v)" />
          </div>
          <div class="pac-feed-grid">
            <div class="pac-feed-field">
              <span class="pac-inline-label">每日次数上限</span>
              <el-input-number v-model="batheFriendDailyLimit" :min="0" :step="1" @change="schedulePersist" />
              <small>0 表示不限</small>
            </div>
            <div class="pac-feed-field">
              <span class="pac-inline-label">执行间隔（秒）</span>
              <el-input-number v-model="batheFriendInterval" :min="30" :step="10" @change="schedulePersist" />
            </div>
            <div class="pac-feed-field">
              <span class="pac-inline-label">清洁值低于</span>
              <el-input-number v-model="batheFriendThreshold" :min="0" :max="100" :precision="0" controls-position="right" @change="schedulePersist" />
              <small>才洗护</small>
            </div>
            <div class="pac-feed-field">
              <span class="pac-inline-label">洗护用品</span>
              <el-select v-model="batheFriendItem" placeholder="香皂片" clearable :loading="inventoryLoading" @change="schedulePersist">
                <el-option v-for="item in bathCatalogItems" :key="item.id" :value="item.name" :label="item.name">
                  <template #default><span>{{ item.name }}</span><small v-if="item.description"> · {{ item.description }}</small></template>
                </el-option>
              </el-select>
              <small>留空默认香皂片</small>
            </div>
          </div>
          <el-popover v-model:visible="batheFriendPopVisible" :width="300" placement="bottom-start" trigger="click" popper-class="friend-pick-popover" @show="ensureFriendOptions(activeQQ)">
            <template #reference><div class="friend-pick-box" :class="{ 'is-placeholder': !batheFriendWhitelist.length }"><template v-if="batheFriendWhitelist.length"><span v-for="qq in batheFriendWhitelist" :key="qq" class="friend-pick-tag">{{ friendLabel(qq) }}<i class="friend-pick-tag-x" @click.stop="removeBatheFriend(qq)">×</i></span></template><span v-else class="friend-pick-placeholder">点这里勾选好友，留空清洁全部</span></div></template>
            <div class="friend-pick-panel"><div v-if="friendOptionsLoading" class="friend-pick-empty">好友加载中…</div><div v-else-if="!friendOptions.length" class="friend-pick-empty">暂无可选好友（仅列有宠物的）</div><template v-else><div class="friend-pick-search"><el-input v-model="friendPickKeyword" size="small" clearable placeholder="搜索昵称或 QQ 号" /></div><el-checkbox-group v-if="filteredFriendOptions.length" v-model="batheFriendWhitelist" class="friend-pick-group"><div v-for="f in filteredFriendOptions" :key="f.friend_qq" class="friend-pick-item"><el-checkbox :value="String(f.friend_qq)">{{ f.nickname || f.friend_qq }}（{{ f.friend_qq }}）</el-checkbox></div></el-checkbox-group><div v-else class="friend-pick-empty">没有匹配的好友</div></template><div class="friend-pick-actions"><el-button size="small" text @click="batheFriendWhitelist = []">清空</el-button><el-button size="small" type="primary" @click="batheFriendPopVisible = false; schedulePersist()">完成</el-button></div></div>
          </el-popover>
          <div class="pac-mini-stats"><div><span>今日已执行</span><strong>{{ config?.auto_bathe_friend_daily_count || 0 }} 次</strong></div><div><span>最近好友</span><strong>{{ config?.auto_bathe_friend_last_friend_qq || '暂无' }}</strong></div></div>
        </div>
          </div>
        </div>

        <div v-show="activeTab === 'poke'" class="friend-settings">
          <div class="interaction-column">
        <div v-if="config" class="pet-auto-control-section">
          <div class="pet-auto-control-section-title coin-bag-title">
            <span>金币福袋</span>
            <span class="coin-bag-today">今日领取 <strong>{{ state?.coin_bag_today_count ?? 0 }}</strong> 个 · 收获金币 <strong>{{ state?.coin_bag_today_coins ?? 0 }}</strong></span>
            <el-tooltip placement="top" content="学习/打工完成后宠物主页地上会出现金币福袋，可自动领取自己和好友的，无福袋时静默等待"><el-icon class="pac-info"><QuestionFilled /></el-icon></el-tooltip>
          </div>
          <div class="pac-inline-row">
            <label class="pac-inline-switch"><span>领取自己福袋</span><el-switch :model-value="coinBagSelfEnabled" :loading="switchPending.auto_coin_bag_self_enabled" :disabled="switchDisabled" @change="updateSwitch('auto_coin_bag_self_enabled', $event, v => coinBagSelfEnabled = v)" /></label>
            <label class="pac-inline-switch"><span>领取好友福袋</span><el-switch :model-value="coinBagFriendEnabled" :loading="switchPending.auto_coin_bag_friend_enabled" :disabled="switchDisabled" @change="updateSwitch('auto_coin_bag_friend_enabled', $event, v => coinBagFriendEnabled = v)" /></label>
          </div>
          <div class="pac-inline-line">
            <span class="pac-inline-label">检测间隔（分钟）</span>
            <el-input-number v-model="coinBagScanIntervalMin" :min="3" :max="30" :step="1" @change="schedulePersist" />
            <small>按宠物等级好友列表筛选有福袋提示的好友，默认 5；领取前复查</small>
          </div>
          <el-input v-model="coinBagFriendWhitelistText" class="pac-whitelist-input" type="textarea" :rows="1" placeholder="指定好友账号（可选，逗号分隔，留空领全部）" @change="schedulePersist" />
        </div>
        <section class="dashboard-card"><h3>福袋分享金币</h3><DailyWelfarePanel :qq="activeQQ" :active="activeTab === 'poke'" group="bagshare" @saving="welfareSaving = $event" /></section>
          </div>
          <div class="interaction-column">


        <div v-if="config" class="pet-auto-control-section">
          <div class="pet-auto-control-section-title pet-auto-control-section-title-row"><span>自动踩一踩</span>
            <el-tooltip placement="top" content="每天 00:00 起给每位好友宠物点赞，每位当天一次，只在宠物内点赞，不戳聊天、不震动"><el-icon class="pac-info"><QuestionFilled /></el-icon></el-tooltip>
            <el-switch :model-value="autoPokeEnabled" :loading="switchPending.auto_poke_enabled" :disabled="switchDisabled" style="margin-left:auto" @change="updateSwitch('auto_poke_enabled', $event, v => autoPokeEnabled = v)" />
          </div>
          <div class="pac-mini-stats"><div><span>今日已执行</span><strong>{{ config?.auto_poke_daily_count || 0 }} 次</strong></div><div><span>最近好友</span><strong>{{ config?.auto_poke_last_friend_qq || '暂无' }}</strong></div></div>
        </div>
        <div v-if="config" class="pet-auto-control-section">
          <div class="pet-auto-control-section-title pet-auto-control-section-title-row"><span>自动摸一摸火花好友</span>
            <span class="coin-bag-today pac-touch-today">今日已摸 <strong>{{ state?.touch_friend_today_count ?? 0 }}</strong> 个</span>
            <el-tooltip placement="top" content="每天对固定好友库里标记有火花的好友执行摸一摸。请先在好友库刷新名单，夜间暂停开启后按所设作息执行。"><el-icon class="pac-info"><QuestionFilled /></el-icon></el-tooltip>
            <el-switch aria-label="摸火花好友" :model-value="touchFriendEnabled" :loading="switchPending.auto_touch_friend_enabled" :disabled="switchDisabled" style="margin-left:auto" @change="updateSwitch('auto_touch_friend_enabled', $event, v => touchFriendEnabled = v)" />
          </div>
          <p class="auto-module-note" role="status">{{ state?.touch_friend_notice || '金币奖励流程待验证，互动回执不代表金币已到账。' }}</p>
          <div class="pac-mini-stats"><div><span>摸的范围</span><strong>火花好友</strong></div><div><span>最近执行</span><strong>{{ formatLastRunTime(config?.auto_touch_friend_last_run_at) }}</strong></div></div>
        </div>


        <section v-if="config" class="pet-auto-control-section">
          <div class="pet-auto-control-section-title pet-auto-control-section-title-row"><span>打工自动雇佣好友</span>
            <el-switch aria-label="自动雇佣" :model-value="hireEnabled" :disabled="switchDisabled" :loading="switchPending.auto_hire_enabled" @change="updateSwitch('auto_hire_enabled', $event, v => hireEnabled = v)" />
          </div>
            <DailyWelfarePanel :qq="activeQQ" :active="activeTab === 'poke'" group="hire" @saving="welfareSaving = $event" />
          <p class="auto-module-note">主活动开始打工时从名单选择空闲好友；留空随机选择有宠物的好友。</p>
          <el-input v-model="hireWhitelistText" placeholder="指定好友 QQ，逗号分隔；留空按金币加成优先雇佣" @change="schedulePersist" />
        </section>
          </div>
        </div>
        <section v-show="activeTab === 'care'" class="dashboard-card"><h3>一键照顾</h3><DailyWelfarePanel :qq="activeQQ" :active="activeTab === 'care'" group="care" @saving="welfareSaving = $event" /></section>

        <DailyWelfarePanel v-show="activeTab === 'welfare'" :qq="activeQQ" :active="activeTab === 'welfare'" group="benefits"
          @saving="welfareSaving = $event" @loaded="welfare = $event" />


        <div v-show="activeTab === 'pk'" class="pk-dashboard">
        <div v-if="!pkConfigReady" class="pet-auto-control-section" role="status">
          {{ pkConfigLoading ? '正在读取 PK 和召回设置' : '未能读取 PK 和召回开关状态' }}
          <el-button v-if="activeQQ && !pkConfigLoading" size="small" @click="loadPKConfig(activeQQ, loadGeneration)">重新读取</el-button>
        </div>
        <template v-else>
        <div v-show="activeTab === 'pk'" class="pet-auto-pk-section pet-auto-control-section">
          <div class="pet-auto-pk-heading"><div><div class="pet-auto-control-section-title">自动 PK</div><small>每天 06:00 开始，固定执行 10 次；PK 护理也遵守喂食和洗护开关。</small></div><el-switch aria-label="自动 PK" v-model="autoPKEnabled" :loading="pkSaving" :disabled="recallSaving" @change="toggleAutoPK" /></div>
          <el-button size="small" @click="router.push({ path: '/pet/pk', query: { qq: activeQQ } })">手动 PK</el-button>
          <h3>对手选择</h3>
          <el-radio-group v-model="opponentMode" :disabled="pkSaving || recallSaving">
            <el-radio-button value="safe">稳妥碾压</el-radio-button>
            <el-radio-button value="lower">只打战力比我低</el-radio-button>
            <el-radio-button value="specified">指定好友</el-radio-button>
            <el-radio-button value="random">随机好友</el-radio-button>
          </el-radio-group>
          <el-input v-if="opponentMode === 'specified'" v-model="opponentQQ" placeholder="指定好友 QQ（须在宠物好友库中）" :disabled="pkSaving" />
          <p class="auto-module-note">稳妥、指定及随机模式保留 110% 战力门槛；所有模式均受每日次数、开局间隔和服务端雇佣限制约束。</p>
          <el-button size="small" type="primary" :loading="pkSaving" :disabled="recallSaving" @click="saveOpponent">保存对手设置</el-button>
          <p v-if="pkStatsError" role="status" class="auto-log-error">PK 统计读取失败，{{ autoPKState ? '以下为上次读取的结果' : '请刷新记录重试' }}。</p>
          <div v-if="autoPKState" class="pk-today-row">
            <span class="coin-bag-today pk-today">今日已执行 <strong>{{ autoPKState?.today_starts || 0 }}</strong> 次</span>
            <span class="coin-bag-today pk-today pk-reward-today">今日 PK 收益 <strong>{{ todayPKRewardText }}</strong></span>
          </div>
        </div>
        <div class="pet-auto-control-section">
 <div class="pet-auto-pk-heading"><div><div class="pet-auto-control-section-title">雇佣 PK</div><small>普通自动 PK 结束后，雇佣所选好友挑战陌生人。</small></div><el-switch v-model="autoPKConfig.hire_pk_enabled" :loading="hireSaving" @change="saveHire" /></div>
 <div class="recall-interval-row"><el-select v-model="autoPKConfig.hire_pk_friend_qq" filterable placeholder="选择雇佣好友" :disabled="hireSaving" @change="saveHire"><el-option v-for="f in hireFriends" :key="f.friend_qq" :value="f.friend_qq" :label="`${f.nickname || f.friend_qq} · ${f.friend_qq}`" /></el-select><el-button size="small" @click="loadHireFriends">刷新好友</el-button></div>
 <p>每位被雇好友每天分别计数，最多成功完成 5 轮；每个对手最多挑战 3 次，失败换人，连续 3 次失败停止。</p>
 <div v-if="autoPKState?.hire_pk"><strong>{{ autoPKState.hire_pk.day }} · 已完成 {{ autoPKState.hire_pk.completed }}/5 次</strong><p>{{ autoPKState.hire_pk.message }}</p></div>
 <p v-if="hireMessage" role="status">{{ hireMessage }}</p>
 <el-button type="primary" size="small" :loading="hireRunning" :disabled="hireSaving || !autoPKConfig.hire_pk_friend_qq" @click="executeHire">手动执行</el-button>
</div>
        <div v-show="activeTab === 'pk'" class="pet-auto-recall-section pet-auto-control-section">
          <div class="pet-auto-control-section-title">自动召回</div>
          <small class="recall-hint">检测到被别人雇佣打工时按开关召回；两个同时开启时优先处理「雇佣即召回」。</small>
          <div class="recall-switch-row">
            <div class="recall-switch-text"><div class="recall-switch-name">雇佣即召回（冲榜用）</div><small>检测到被雇佣打工中，直接召回，不看进度</small></div>
            <el-switch v-model="recallOnHire" :loading="recallSaving" :disabled="pkSaving" @change="saveRecallConfig" />
          </div>
          <div class="recall-switch-row">
            <div class="recall-switch-text"><div class="recall-switch-name">雇佣召回（75%状态召回）</div><small>被雇佣打工且进度达到 75% 才召回</small></div>
            <el-switch v-model="recallOnHire75" :loading="recallSaving" :disabled="pkSaving" @change="saveRecallConfig" />
          </div>
          <div class="recall-interval-row">
            <div class="recall-switch-text"><div class="recall-switch-name">检测间隔</div><small>每隔多少秒检测一次被雇佣，可设 2~20 秒</small></div>
            <div class="recall-interval-control">
              <el-input-number v-model="hireRecallInterval" :min="2" :max="20" :step="1" :step-strictly="true" :disabled="recallSaving || pkSaving" size="small" controls-position="right" @change="saveRecallConfig" />
              <span class="recall-interval-unit">秒</span>
            </div>
          </div>
        </div>
        </template>
        </div>
      </section>
      <section class="auto-module-logs" :aria-label="activeModule.title + '记录'">
        <div class="auto-section-title log-toolbar">
          <h3>{{ activeModule.title }}记录</h3>
          <label><input v-model="warningsOnly" type="checkbox" /> 只看异常</label>
          <el-button v-if="page" size="small" @click="resetHistory">返回最新</el-button>
          <el-button v-else size="small" @click="refreshLogs()">刷新记录</el-button>
        </div>
        <div v-if="cursor || page" class="log-pages">
          <span>第 {{ history.length + 1 }} 页 · 每页最多 {{ pageSize }} 条{{ activeTab === 'pk' ? ' PK' : '自动任务' }}记录</span>
          <el-button v-if="page" size="small" :disabled="historyBusy" @click="history.pop(); historyError = ''">上一页</el-button>
          <el-button v-if="cursor" size="small" :loading="historyBusy" @click="readOlder">更早记录</el-button>
        </div>
        <p v-if="historyError" role="status" class="auto-log-error">{{ historyError }}</p>
        <p v-if="!page && logRead === 'error'" role="status" class="auto-log-error">记录读取失败，请刷新重试。{{ moduleLogs.length ? '以下保留上次读取的记录。' : '' }}</p>
        <p v-else-if="!page && logRead === 'loading' && !moduleLogs.length" role="status">正在读取记录…</p>
        <p v-else-if="!moduleLogs.length" class="empty-history">本页暂无{{ activeModule.title }}{{ warningsOnly ? '异常' : '' }}记录</p>
        <div v-if="moduleLogs.length" :key="activeTab + history.length + warningsOnly" class="auto-log-list">
          <div v-for="log in moduleLogs" :key="log.key" class="auto-log-item">
            <span class="auto-log-dot" :class="{ 'is-warning': log.tagType === 'warning' }"></span>
            <div>
              <div class="auto-log-title"><el-tag :type="log.tagType" size="small">{{ log.tag }}</el-tag><strong>{{ log.label }}</strong></div>
              <p v-if="log.message">{{ log.message }}</p>
              <time>{{ formatDateTime(log.created_at) }}</time>
            </div>
          </div>
        </div>
      </section>
    </template>
  </el-card>
</template>

<style scoped>
.auto-section-title p,.auto-plan-encourage p{margin:5px 0 0;color:var(--hub-muted);line-height:1.7;font-size:13px}
.auto-module-panel{min-width:0}
.auto-plan-runtime{gap:12px}
.auto-plan-runtime>div{display:grid;gap:8px}
.auto-plan-runtime strong{font-size:14px;color:#365774}
.auto-plan-runtime span{color:var(--hub-muted);font-size:12px}
.auto-plan-progress{margin-top:18px}
.auto-plan-progress>span{display:flex;justify-content:space-between;color:var(--hub-muted);font-size:12px;margin-bottom:10px}
.auto-plan-progress strong{color:var(--hub-accent)}
.auto-section-title{display:flex;align-items:center;justify-content:space-between;gap:16px;margin:24px 0 16px}
.auto-section-title h3{font-size:15px;margin:0;color:#355374}
.auto-plan-item{border:1px solid #e5ebf2;border-radius:12px;padding:14px 16px 0;margin-bottom:12px}
.auto-plan-item-top{display:flex;align-items:center;gap:9px;margin-bottom:14px}
.auto-plan-number{background:#eaf1fa;color:var(--hub-accent);font-size:12px;border-radius:7px;padding:4px 8px}
.auto-plan-item-top strong{color:#536b85;font-size:13px}
.auto-plan-item-top>div{margin-left:auto;display:flex}
.auto-plan-fields{display:flex;flex-wrap:wrap;gap:0 16px}
.auto-plan-fields .el-form-item{margin:0 0 16px}
.auto-plan-fields :deep(.el-form-item__label){color:var(--hub-muted);font-size:12px}
.auto-plan-fields .el-select{width:170px}
.auto-plan-fields .el-input-number{width:150px}
.auto-plan-encourage{margin-top:22px;padding:18px;background:#f8f9fc;border-radius:12px}
.auto-plan-encourage strong{font-size:13px;color:#536b85}
.auto-plan-encourage .el-slider{margin-top:12px}
.auto-save-row{display:flex;align-items:center;justify-content:space-between;gap:12px;margin-top:20px}
.auto-save-row>span{font-size:12px;color:var(--hub-muted)}
.auto-module-note{padding:14px 16px;border-radius:10px;background:#f4f7fb;color:#72849b;font-size:12px;line-height:1.8;margin:16px 0 0}
.auto-module-logs{margin-top:24px;border-top:1px solid #edf0f5}
.log-toolbar,.log-pages{display:flex;flex-wrap:wrap;align-items:center;gap:10px}
.log-toolbar label,.log-pages{font-size:13px;color:var(--hub-muted)}
.log-toolbar label{margin-left:auto;cursor:pointer}
.log-pages{margin:12px 0}
.log-pages span{margin-right:auto}
.auto-log-list{min-height:90px;max-height:520px;overflow-y:auto;padding-right:6px}
.auto-log-item{display:flex;gap:12px;padding:16px 4px;border-bottom:1px solid #f0f3f8}
.auto-log-dot{width:7px;height:7px;flex-shrink:0;border-radius:50%;margin-top:7px;background:#77a992}
.auto-log-dot.is-warning{background:#d4a863}
.auto-log-item>div{min-width:0;flex:1}
.auto-log-title{display:flex;align-items:center;gap:10px}
.auto-log-title strong{font-size:13px;color:#506984}
.auto-log-item p{margin:8px 0;font-size:13px;color:#738297;line-height:1.7;overflow-wrap:anywhere}
.auto-log-item time{font-size:11px;color:#98a4b5}
.auto-log-error{color:var(--el-color-danger)}
.auto-pagination{display:flex;justify-content:center;margin-top:20px}
@media(max-width:600px){
.auto-plan-runtime{gap:6px}
.auto-plan-runtime>div{align-content:start;overflow-wrap:anywhere}
.auto-plan-item{padding:12px 10px 0}
.auto-plan-item-top{gap:6px}
.auto-plan-item-top .el-button{padding:5px;margin-left:2px}
.auto-plan-fields{gap:0 10px}
.auto-plan-fields .el-select,.auto-plan-fields .el-input-number{width:138px}
.auto-plan-fields :deep(.el-radio-button__inner){padding:8px 10px}
.auto-save-row{align-items:flex-start;flex-direction:column}
.auto-feature-story{flex-direction:column;align-items:flex-start;padding:20px;gap:15px}
.auto-feature-mark{width:50px;height:50px;font-size:24px}
.auto-steps{display:grid;grid-template-columns:1fr 16px 1fr}
.auto-steps i:nth-of-type(2){display:none}
.auto-care-card{padding:14px}
.auto-care-top small{font-size:11px}
.auto-care-top{gap:8px}
.auto-care-mark{padding:8px}
.auto-plan-progress>span{flex-wrap:wrap;gap:6px}
}
.plan-start-control{display:flex;align-items:center;gap:8px;max-width:100%}
.plan-start-time{box-sizing:border-box;width:120px;min-width:0;height:32px;border:1px solid var(--el-border-color,#dcdfe6);border-radius:var(--el-border-radius-base,4px);padding:0 10px;color:var(--el-text-color-regular,#606266);background:var(--el-fill-color-blank,#fff);font:inherit;font-size:14px;outline:none;color-scheme:light}
.plan-start-time:focus{border-color:var(--el-color-primary,#409eff);box-shadow:0 0 0 1px var(--el-color-primary,#409eff)}
.plan-start-time:disabled{color:var(--el-disabled-text-color,#a8abb2);background:var(--el-disabled-bg-color,#f5f7fa);cursor:not-allowed}
.plan-start-zone{color:var(--hub-muted,#7d8da2);font-size:11px;white-space:nowrap}
@media(max-width:600px){.plan-start-control{flex-wrap:wrap;gap:4px 7px}
.plan-start-time{width:118px}
}

.pac-info { color: var(--hub-muted); cursor: help; }
.auto-plan-fields .el-form-item { min-width: 0; }
.auto-plan-item-top > div { flex-shrink: 0; }
@media(max-width: 480px) {
  .auto-plan-item-top .el-button { font-size: 12px; padding: 4px; margin: 0; }
}
/* 紧凑行：开关/字段并排 */
.pac-inline-row { display: flex; flex-wrap: wrap; gap: 8px; }
.pac-inline-switch { display: flex; align-items: center; justify-content: space-between; gap: 8px; flex: 1 1 calc(50% - 8px); min-width: 0; padding: 7px 10px; border-radius: 9px; background: #f7f9fb; color: #355374; font-size: 12px; font-weight: 600; }
.pac-inline-line { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; min-width: 0; }
.pac-inline-half { flex: 1 1 calc(50% - 8px); min-width: 0; }
.pac-inline-half .el-input-number { width: 108px; }
.pac-inline-half .el-input { width: 100%; }
.pac-inline-half .el-select { width: 100%; }
.pac-inline-label { color: #355374; font-size: 12px; font-weight: 600; white-space: nowrap; }
.pac-inline-line small { color: var(--hub-muted); font-size: 11px; }
.pac-whitelist-input { width: 100%; }
.pac-fields { display: flex; flex-wrap: wrap; gap: 12px; }
.pac-field { display: flex; flex-direction: column; gap: 4px; color: var(--hub-muted); font-size: 12px; font-weight: 600; }
.pac-field small { color: var(--hub-muted); font-weight: 400; }
.pac-field-col { flex: 1 1 260px; width: 100%; }
.pac-field .el-input-number { width: 130px; }
.pac-field .el-select { width: 150px; }
.pac-field .el-input { width: 180px; }
.pac-field-col .el-input { width: 100%; }
/* 自动喂食好友：卡片式两列字段 */
.pac-feed-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 8px; }
.pac-feed-field { display: flex; flex-direction: column; gap: 5px; padding: 9px 10px; border-radius: 10px; background: #f7f9fb; border: 1px solid #e7edf4; min-width: 0; }
.pac-feed-field .el-input-number { width: 100%; }
.pac-feed-field .el-input, .pac-feed-field .el-select { width: 100%; }
.pac-feed-field small { color: var(--hub-muted); font-size: 11px; }
.pac-mini-stats { display: flex; flex-wrap: wrap; gap: 10px; }
.pac-mini-stats > div { display: flex; flex-direction: column; gap: 3px; flex: 1 1 120px; padding: 10px 12px; border-radius: 10px; background: #f7f9fb; border: 1px solid #e7edf4; }
.pac-mini-stats span { color: var(--hub-muted); font-size: 11px; }
.pac-mini-stats strong { color: var(--hub-accent); font-size: 15px; }
.coin-bag-title { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.coin-bag-today {
  display: inline-flex; align-items: center; gap: 4px;
  font-size: 12px; font-weight: 400; color: var(--hub-muted);
  background: #f7f9fb;
  border: 1px solid #e7edf4;
  border-radius: 999px; padding: 2px 10px; white-space: nowrap;
}
.coin-bag-today strong { color: var(--hub-accent); font-size: 13px; font-weight: 700; }
.pac-touch-today { max-width: 100%; white-space: normal; }
.pk-today { margin-top: 2px; }
.pk-today-row { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 4px; }
.pk-reward-today strong { white-space: nowrap; }
.friend-pick-box {
  min-height: 36px; width: 100%; min-width: 0; box-sizing: border-box;
  border: 1px solid #e7edf4; border-radius: 10px;
  padding: 4px 10px; display: flex; flex-wrap: wrap; gap: 4px; align-items: center;
  background: #f7f9fb; cursor: pointer; font-size: 13px; line-height: 1.4;
}
.friend-pick-box.is-placeholder { justify-content: flex-start; }
.friend-pick-placeholder { color: var(--el-text-color-placeholder, #a8abb2); line-height: 24px; }
.friend-pick-tag {
  display: inline-flex; align-items: center; gap: 4px;
  background: var(--el-fill-color, #f4f4f5); border: 1px solid var(--el-border-color-light, #e9e9eb);
  color: var(--el-text-color-regular, #606266); border-radius: 4px; padding: 0 6px; height: 24px; line-height: 22px;
}
.friend-pick-tag-x { font-style: normal; cursor: pointer; color: #909399; padding: 0 2px; border-radius: 3px; }
.friend-pick-tag-x:hover { color: #f56c6c; background: rgba(245, 108, 108, 0.1); }
.pet-auto-recall-section { display: grid; gap: 10px; }
.recall-hint { color: var(--hub-muted); font-size: 12px; line-height: 1.5; }
.recall-switch-row {
  display: flex; align-items: center; justify-content: space-between; gap: 12px;
  border: 1px solid #e7edf4; border-radius: 10px;
  padding: 10px 12px; background: #f7f9fb; min-width: 0;
}
.recall-switch-text { min-width: 0; display: grid; gap: 2px; }
.recall-switch-name { color: #355374; font-size: 14px; font-weight: 600; }
.recall-switch-text small { color: var(--hub-muted); font-size: 12px; line-height: 1.45; }
.recall-switch-row .el-switch { flex: 0 0 auto; }
.recall-interval-row {
  display: flex; align-items: center; justify-content: space-between; gap: 12px;
  border: 1px solid #e7edf4; border-radius: 10px;
  padding: 10px 12px; background: #f7f9fb; min-width: 0;
}
.recall-interval-control { display: flex; align-items: center; gap: 6px; flex: 0 0 auto; }
.recall-interval-control .el-input-number { width: 112px; }
.recall-interval-unit { color: var(--hub-muted); font-size: 13px; }
@media (max-width: 380px) {
  .recall-interval-control .el-input-number { width: 96px; }
}
@media (max-width: 640px) {
      .pac-field { flex: 1 1 100%; }
  .pac-field .el-select, .pac-field .el-input, .pac-field .el-input-number { width: 100%; }
}
/* Five-tab dashboard, shared by the full page and the account drawer. */
.auto-hub { --hub-accent: var(--el-color-primary); --hub-muted: #62766e; --el-switch-on-color: var(--el-color-primary); background: transparent; border: 0; box-shadow: none; }
.control-head { display: flex; align-items: center; gap: 24px; margin: 0 0 12px; }
.control-head h1 { margin: 0; font-size: 24px; color: #163339; white-space: nowrap; }
.control-head .pet-account-switcher { flex: 1; min-width: 0; margin: 0; padding: 3px; overflow-x: auto; }
.control-head .pet-account-button { min-height: 34px; border-radius: 20px; }
.auto-hub { overflow: visible; container-type: inline-size; }
.auto-hub > :deep(.el-card__body) { overflow: visible; scroll-margin-top: 64px; padding: 4px 0; }
.auto-module-nav { display: grid; grid-template-columns: repeat(5,minmax(0,1fr)); gap: 3px; padding: 4px; margin-bottom: 16px; background: white; border: 1px solid #dfe8e2; border-radius: 14px; position: sticky; top: 6px; z-index: 12; box-shadow: 0 4px 12px #15393608; }
.auto-module-tab { display: flex; justify-content: center; align-items: center; gap: 10px; position: relative; padding: 12px 2px; border: none; background: transparent; color: #405951; border-radius: 10px; font: inherit; font-size: 14px; font-weight: 600; cursor: pointer; }
.auto-module-tab .el-icon { font-size: 19px; }
.auto-module-tab:hover { background: #eef5f1; }
.auto-module-tab.is-active { background: var(--ink-accent); color: white; }
.auto-module-tab:disabled { cursor: wait; }
.module-dot { position: absolute; right: 9px; top: 10px; width: 6px; height: 6px; border-radius: 50%; background: #158162; }
.is-active .module-dot { background: #ffc48b; }
.compact-pk { display: none; }
@media(max-width: 880px) {
  .auto-module-nav { top: 60px; gap: 1px; margin-bottom: 10px; }
}
@container (max-width: 710px) {
  .control-head { flex-wrap: wrap; gap: 10px; margin-bottom: 10px; justify-content: space-between; }
  .control-head h1 { font-size: 20px; }
  .control-head .pet-account-switcher { order: 1; flex-basis: 100%; }
  .compact-pk { display: inline; }
  .full-pk { display: none; }
  .auto-module-tab { flex-direction: column; gap: 4px; padding: 8px 0; font-size: 12px; }
}

.plan-dashboard, .pk-dashboard { display: grid; grid-template-columns: minmax(0, 1.1fr) minmax(0, 1fr); gap: 16px; align-items: start; }
@media(max-width: 900px) {
  .plan-dashboard { gap: 12px; }
}
.dashboard-column { display: grid; gap: 14px; min-width: 0; }
.dashboard-card, .auto-hub .pet-auto-control-section { box-shadow: 0 4px 15px #203a3106; padding: 20px; background: #fff; border: 1px solid #dfe8e2; border-radius: 15px; min-width: 0; margin: 0; }
.dashboard-card h3 { color: #303c35; font-size: 16px; margin: 0 0 14px; }
.dashboard-card h3::before { content: ""; display: inline-block; width: 5px; height: 14px; border-radius: 4px; background: var(--ink-accent); margin-right: 9px; vertical-align: -1px; }
.runtime-heading, .runtime-main { display: flex; align-items: center; gap: 10px; justify-content: space-between; }
.runtime-heading h3 { margin: 0; }
.runtime-main { justify-content: flex-start; margin: 14px 0; padding: 10px; border: 1px solid #cce0d7; border-radius: 12px; background: #eff7f2; font-size: 13px; }
.runtime-main span { color: var(--hub-muted); }
.plan-dashboard .daily-strip { border: 0; background: linear-gradient(120deg, color-mix(in srgb,var(--ink-accent) 52%,#132432),var(--ink-accent)); align-self:stretch; display:grid; align-content:center; color: white; }
.auto-stat-grid { display: grid; grid-template-columns: repeat(3,minmax(0,1fr)); }
.auto-stat-grid > div { display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 5px; }
.auto-stat-grid > div + div { border-left: 1px solid #ffffff35; }
.auto-stat-grid span { font-size: 14px; }
.auto-stat-grid strong { color: #ffce92; font-size: 30px; font-variant-numeric: tabular-nums; }
.auto-stat-grid small { font-size: 12px; color: #fff; font-weight: 400; }
.daily-strip .auto-plan-progress { margin: 0 0 18px; }
.daily-strip .auto-plan-progress span, .daily-strip .auto-plan-progress strong, .daily-strip .auto-module-note { color: #fff; }
.runtime-card .auto-plan-runtime { margin: 0; display: grid; grid-template-columns: repeat(3,minmax(0,1fr)); padding: 0; border: 0; text-align: center; }
.runtime-card .auto-plan-runtime > div + div { border-left: 1px solid #dae7df; }
@container (min-width: 901px) {
  .plan-dashboard { grid-template-columns: minmax(0, 1.35fr) minmax(0, 1fr); }
}
@media(min-width: 550px) {
  .runtime-card { display: grid; grid-template-columns: auto minmax(0,1fr); align-items: center; gap: 14px; }
  .runtime-heading, .runtime-card .auto-module-note { grid-column: 1 / -1; }
  .runtime-card .runtime-main { margin: 0; }
}
@media(max-width: 549px) {
  .runtime-main { padding: 4px 10px; margin: 10px 0; }
  .auto-stat-grid strong { font-size: 22px; }
}
.plan-dashboard { gap:12px }
.plan-dashboard > .dashboard-card { padding:15px 17px }
.plan-dashboard > :not(.runtime-card,.daily-strip) { grid-column:1/-1 }
.plan-dashboard h3 { margin-bottom:8px }
.plan-empty { width:100%; padding:13px; border:1px dashed var(--el-color-primary-light-5); border-radius:9px; color:var(--ink-accent); background:var(--wash); cursor:pointer }
.plan-empty:hover { background:var(--el-color-primary-light-9) }
.plan-editor .auto-save-row { margin-top:10px }
.plan-editor .auto-plan-encourage { display:flex; gap:22px; align-items:center; padding:0; margin:12px 0 0; background:transparent }
.plan-editor .auto-plan-encourage strong { white-space:nowrap; color:var(--ink-accent) }
.plan-editor .auto-plan-encourage .el-slider { margin:0; min-width:0; max-width:540px }
@media(max-width:650px) {
  .plan-editor .auto-plan-encourage { display:grid; gap:6px; padding:0 6px }
  .plan-dashboard > .dashboard-card { padding:12px }
}
.auto-section-title { margin-top: 0; }
.friend-settings, .friend-care-pair { display:grid; grid-template-columns:repeat(2,minmax(0,1fr)); gap:12px }
.interaction-column,.care-settings { display:grid; min-width:0; align-content:start; gap:12px }
.care-settings { margin-bottom:12px }
.auto-hub .pet-auto-control-section, .auto-hub .dashboard-card { padding:15px; gap:10px; border-color:var(--edge); border-radius:13px }
.auto-hub .pet-auto-control-section { grid-template-columns:minmax(0,1fr); align-content:start }
.auto-hub .auto-module-note { margin:0; padding:8px 10px; line-height:1.55; color:#586b79; background:var(--wash) }
.auto-hub .pet-auto-control-section-title { margin:0; gap:8px }
.auto-hub .pet-auto-control-section-title-row > .el-switch { margin-left:auto }
.auto-hub .pac-mini-stats > div { flex-direction:row; align-items:center; justify-content:space-between; background:var(--wash); border:0; padding:7px 10px }
.auto-hub .pac-mini-stats strong { color:var(--ink-accent); font-size:13px }
.auto-hub .pac-feed-field { padding:0; background:none; border:0 }
.auto-hub .pac-feed-grid { gap:12px }
.auto-hub .pac-inline-switch,.auto-hub .friend-pick-box { background:var(--wash); border-color:var(--edge) }
.auto-hub .pet-auto-pk-section h3 { font-size:14px; margin:4px 0 }
.auto-hub .pet-auto-pk-section > .el-button { justify-self:start }
.auto-hub .pk-dashboard { gap:12px; align-items:stretch }
.auto-hub .auto-module-logs { margin-top:12px; padding:14px 16px }
.empty-history { margin:0; text-align:center; font-size:13px; color:var(--hub-muted); padding:12px }
@container(max-width:650px) {
  .auto-hub .pet-auto-care-grid { grid-template-columns:minmax(0,1fr) }
  .auto-hub .pet-auto-pk-section .el-radio-group { display:grid; grid-template-columns:1fr 1fr; gap:6px }
  .auto-hub .pet-auto-pk-section :deep(.el-radio-button__inner) { width:100%; border:1px solid var(--edge); border-radius:8px; font-size:12px; padding:8px 4px }
}
.auto-hub .pet-auto-care-card { background: #fff; border: 1px solid #dfe8e2; border-radius: 14px; }
.auto-hub .pet-auto-control-section-title { color: #303c35; font-size: 14px; }
.auto-hub .pet-auto-control-section-title-row { justify-content: space-between; }
.auto-hub .recall-switch-row, .auto-hub .recall-interval-row { background:var(--wash); border-color:var(--edge); }

.auto-module-logs { padding: 16px; background: #fff; border: 1px solid #dfe8e2; border-radius: 14px; }
@container (max-width: 900px) {
  .plan-dashboard, .pk-dashboard, .friend-settings, .friend-care-pair { grid-template-columns: minmax(0, 1fr); }
  .dashboard-card, .auto-hub .pet-auto-control-section { padding: 14px; }
}
</style>
<style>
.friend-pick-popover { padding: 10px !important; }
.friend-pick-panel { display: flex; flex-direction: column; max-height: 360px; }
.friend-pick-search { margin-bottom: 8px; }
.friend-pick-search .el-input { width: 100%; }
.friend-pick-group { overflow-y: auto; max-height: 240px; margin: 0; display: block; }
.friend-pick-item { padding: 7px 6px; border-bottom: 1px solid #f2f3f5; }
.friend-pick-item .el-checkbox { width: 100%; height: auto; margin-right: 0; }
.friend-pick-empty { color: #909399; text-align: center; padding: 22px 0; font-size: 13px; }
.friend-pick-actions { display: flex; justify-content: flex-end; gap: 8px; padding-top: 8px; margin-top: 6px; border-top: 1px solid #f2f3f5; }
</style>
