<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { extractCatalogItems, inventoryStock, type CatalogOption } from '../../../utils/petCatalog'
import { bathePet, buyPetBathItem, buyPetFood, feedPetByID, getPetAutoControlInventory, getPetCarePreview, getPetVitals, settlePetActivity, type PetAutoControlInventory } from '../../../api/pet'
import { ElMessage, ElMessageBox } from 'element-plus'
import type { ApiError } from '../../../api/client'
import { encouragePetActivity, getPetAccounts, getPetActivityOptions, getPetActivityOverview, getPetActivityStatus, getPetInteractionMessages, getPetMedalGallery, getPetProfile, startPetActivity, type PetAccount, type PetActivityCareer, type PetActivityOption, type PetActivityStatus, type PetActivityType, type PetFatigueStatus, type PetInteractionMessage, type PetMedalGalleryItem, type PetProfileItem } from '../../../api/pet'
import { getPetFatigue, recallPetActivity } from '../../../api/pet'
import { useRoute, useRouter } from 'vue-router'
import { copyToClipboard } from '../../../utils/clipboard'
import type { WorkActivitySettings, WorkHireMode } from '../../../api/pet'
import WorkHireSelector from './WorkHireSelector.vue'

const props = defineProps<{ fixedQQ?: string }>()
const router = useRouter()
const route = useRoute()
const careReceipt = ref<{ text: string; error: boolean }>()
const activityReceipt = ref<{ text: string; error: boolean }>()
const loading = ref(true)
const petLoading = ref(false)
const petError = ref('')
let petRequest = 0
const accounts = ref<PetAccount[]>([])
const pets = ref<PetProfileItem[]>([])
const activeQQ = ref('')
const fatigueLoadingQQ = ref('')
const liveFatigue = ref<{ qq: string; text: string } | null>(null)
const activePet = computed<PetProfileItem | null>(() => pets.value.find(item => item.qq_number === activeQQ.value) || null)
const activityVisible = ref(false)
const medalVisible = ref(false)
const medalLoading = ref(false)
const medals = ref<PetMedalGalleryItem[]>([])
const interactionVisible = ref(false)
const interactionLoading = ref(false)
const interactionMessages = ref<PetInteractionMessage[]>([])
const activityLoading = ref(false)
const activityType = ref<PetActivityType>('school')
const activityOptions = ref<PetActivityOption[]>([])
const activityCareers = ref<PetActivityCareer[]>([])
const activityCareer = ref('')
const activityCareerType = ref<number | undefined>()
const hireMode = ref<WorkHireMode>('none')
const hireFriendQQ = ref('')

function activityCareerItems(value: unknown): PetActivityCareer[] {
  if (!Array.isArray(value)) return []
  return value.map(item => item && typeof item === 'object' ? item as PetActivityCareer : null).filter((item): item is PetActivityCareer => !!item && typeof item.career_type === 'number')
}

function careerAvailable(item: PetActivityCareer) { return item.status_code === undefined || item.status_code === 0 }

async function changeActivityCareer() {
  activityOptions.value = []
  await loadActivityOptions()
}
const startingActivity = ref<string | null>(null)
const activityLabels: Record<PetActivityType, string> = { school: '学习', work: '打工', adventure: '冒险' }
const activityStatus = ref<PetActivityStatus | null>(null)
const encouragingActivity = ref(false)
const recallingActivity = ref(false)
const settlingActivity = ref(false)
const careVisible = ref(false)
const careInventory = ref<PetAutoControlInventory>()
const careInventoryLoading = ref(false)
const careInventoryError = ref('')
let careInventoryRequest = 0
let careRefresh = 0
const careFood = ref('')
const careBath = ref('')
const carePending = ref<'feed' | 'food' | 'bath' | 'buyBath' | 'care'>()
const carePreview = ref({ qq: '', text: '' })
const carePreviewLoading = ref(false)
const careFoods = computed(() => extractCatalogItems(careInventory.value?.food_shop, 'food_id'))
const careBathItems = computed(() => extractCatalogItems(careInventory.value?.bath_catalog, 'item_id'))

function careOptionLabel(item: CatalogOption, kind: 'food' | 'bath') {
  const inventory = kind === 'food' ? careInventory.value?.food_inventory : careInventory.value?.bath_inventory
  const id = kind === 'food' ? 'food_id' : 'item_id'
  const stock = inventoryStock(inventory, entry => String(entry[id]) === item.id)
    ?? (kind === 'bath' && Array.isArray(inventory) ? 0 : undefined)
  const price = kind === 'bath' && item.gold !== undefined ? ` · ${item.gold} 金币` : ''
  return `${item.name}${price} · ${stock === undefined ? '库存未提供' : `库存 ${stock}`}`
}

async function loadCareInventory(qq: string) {
  const request = ++careInventoryRequest
  const current = () => qq === activeQQ.value && request === careInventoryRequest
  careInventoryLoading.value = true
  careInventoryError.value = ''
  try {
    const result = await getPetAutoControlInventory(qq)
    if (current()) careInventory.value = result.data ?? undefined
  } catch (error) {
    if (current()) careInventoryError.value = error instanceof Error ? error.message : '照料目录加载失败'
  } finally {
    if (current()) careInventoryLoading.value = false
  }
}

async function openCare() {
  if (!activeQQ.value) return
  careVisible.value = true
  await loadCareInventory(activeQQ.value)
}

async function loadNativeCarePreview() {
  const qq = activeQQ.value
  if (!qq || carePreviewLoading.value) return
  carePreviewLoading.value = true
  carePreview.value = { qq, text: '' }
  try {
    const { data } = await getPetCarePreview(qq)
    if (qq === activeQQ.value && data) {
      carePreview.value = { qq, text: [data.description, data.items].join(' ') }
    }
  } catch (error) {
    if (qq === activeQQ.value) ElMessage.error(error instanceof Error ? error.message : '原生护理说明加载失败')
  } finally {
    carePreviewLoading.value = false
  }
}

async function performCombinedCare(qq: string, food: string, bath: string) {
  const steps = [
    { name: '喂食', submit: () => feedPetByID(qq, food) },
    { name: '洗护', submit: () => bathePet(qq, bath) },
  ]
  const messages: string[] = []
  let error = false
  for (const step of steps) {
    try {
      const result = await step.submit()
      messages.push(result.message)
    } catch (failure) {
      error = true
      messages.push(step.name + '：' + (failure instanceof Error ? failure.message : '结果未确认'))
    }
  }
  return { message: messages.join(' / '), error }
}

async function performCare(action: NonNullable<typeof carePending.value>) {
  const qq = activeQQ.value
  if (!qq || carePending.value || (action === 'care' && !careBath.value)) return
  carePending.value = action
  const started = performance.now()
  careReceipt.value = undefined
  const refresh = ++careRefresh
  let shouldRefresh = true
  try {
    const actions = {
      feed: () => feedPetByID(qq, careFood.value),
      food: () => buyPetFood(qq),
      bath: () => bathePet(qq, careBath.value),
      buyBath: () => buyPetBathItem(qq, careBath.value),
      care: () => performCombinedCare(qq, careFood.value, careBath.value),
    }
    const result = await actions[action]()
    if (qq === activeQQ.value) {
      const failed = 'error' in result && result.error === true
      careReceipt.value = { text: result.message + ' · ' + Math.round(performance.now() - started) + ' ms', error: failed }
      if (failed) ElMessage.warning(result.message)
      else ElMessage.info(result.message)
    }
  } catch (error) {
    const status = (error as ApiError | undefined)?.status
    shouldRefresh = status === undefined || status >= 500
    if (qq === activeQQ.value) {
      const message = error instanceof Error ? error.message : '操作结果未知，请查看库存和宠物状态'
      careReceipt.value = { text: message, error: true }
      ElMessage.error(message)
    }
  } finally {
    carePending.value = undefined
    if (qq === activeQQ.value && shouldRefresh) {
      void loadCareInventory(qq)
      void getPetVitals(qq).then(result => {
        if (qq !== activeQQ.value || refresh !== careRefresh || !result.data) return
        const vitals = result.data
        pets.value = pets.value.map(pet => pet.qq_number === qq ? { ...pet, vitals: { ...pet.vitals, ...vitals } } : pet)
      }).catch(() => {})
    }
  }
}
const activityRemainingSeconds = ref(0)
const activityStatusLoading = ref(false)
let activityCountdownTimer: ReturnType<typeof setInterval> | null = null

async function load() {
  loading.value = true
  try {
    if (props.fixedQQ) {
      activeQQ.value = props.fixedQQ
      void loadPet(props.fixedQQ, true)
      return
    }
    const result = await getPetAccounts()
    accounts.value = result.data || []
    const firstAccount = accounts.value.find(account => account.qq_number === route.query.qq)
      || accounts.value.find(account => !account.expired) || accounts.value[0]
    if (firstAccount) {
      activeQQ.value = firstAccount.qq_number
      void loadPet(firstAccount.qq_number, true)
    }
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '账号加载失败')
  } finally {
    loading.value = false
  }
}

async function loadPet(qq: string, force = false) {
  if (!force && pets.value.some(item => item.qq_number === qq)) return
  const request = ++petRequest
  petError.value = ''
  petLoading.value = true
  try {
    const result = await getPetProfile(qq)
    if (request !== petRequest || activeQQ.value !== qq) return
    if (!result.data?.profile?.pet_id) throw new Error('宠物资料缺少宠物 ID')
    const account = accounts.value.find(item => item.qq_number === qq)
    pets.value = [...pets.value.filter(item => item.qq_number !== qq), { ...result.data, qq_nickname: account?.nickname || '' }]
  } catch (error) {
    if (request === petRequest && activeQQ.value === qq) {
      petError.value = error instanceof Error ? error.message : '宠物资料加载失败'
    }
  } finally {
    if (request === petRequest) petLoading.value = false
  }
}

function value(value: unknown, fallback = '未设置') {
  return typeof value === 'string' && value.trim() ? value : fallback
}

async function copyPetID() {
  const id = activePet.value?.profile.pet_id
  if (!id) return
  try {
    await copyToClipboard(String(id))
    ElMessage.success('已复制宠物 ID')
  } catch {
    ElMessage.warning('复制失败，请手动复制宠物 ID')
  }
}

function medalRecord(value: unknown): Record<string, unknown> {
  return value && typeof value === 'object' ? value as Record<string, unknown> : {}
}

function normalizeMedal(item: unknown): PetMedalGalleryItem {
  const record = medalRecord(item)
  const nested = medalRecord(record.medal)
  return { ...nested, ...record, medal: undefined }
}

function medalId(item: PetMedalGalleryItem, index: number) {
  return String(item.medal_id ?? item.id ?? index)
}

function medalName(item: PetMedalGalleryItem) {
  return value(item.name ?? item.medal_name, '未命名勋章')
}

function medalImage(item: PetMedalGalleryItem) {
  const image = item.image_url || item.icon_url
  return typeof image === 'string' && image.trim() ? image : ''
}

function medalDescription(item: PetMedalGalleryItem) {
  return value(item.description ?? item.requirement, '暂无描述')
}

function medalItems(data: unknown): PetMedalGalleryItem[] {
  if (Array.isArray(data)) return data.map(normalizeMedal)
  const record = medalRecord(data)
  if (Array.isArray(record.medals)) return record.medals.map(normalizeMedal)
  if (record.data !== data) return medalItems(record.data)
  return []
}

function petAttributes(item: PetProfileItem) {
  return Array.isArray(item.attributes?.attributes)
    ? item.attributes.attributes
    : []
}

function overviewPet(qq: string) {
  return pets.value.find(item => item.qq_number === qq)
}

function metricChange(item: PetProfileItem, name: string) {
  return name === '金币'
    ? item.metric_changes?.gold || 0
    : item.metric_changes?.attributes?.[name] || 0
}

function changeText(change: number) {
  return change > 0 ? `+${change}` : String(change)
}

function dominantTypeLabel(value: number | null) {
  if (value === null) return '未获取'
  return ({ 1: '智力型', 2: '力量型', 3: '魅力型', 10: '综合型' } as Record<number, string>)[value] || String(value)
}

function fatigueStatus(value: unknown): PetFatigueStatus {
  const item = value && typeof value === 'object' ? value as Record<string, unknown> : {}
  const todayHours = Number(item.todayHours)
  const schoolHours = Number(item.schoolHours)
  const workHours = Number(item.workHours)
  return {
    todayHours: Number.isFinite(todayHours) ? todayHours : 0,
    schoolHours: Number.isFinite(schoolHours) ? schoolHours : 0,
    workHours: Number.isFinite(workHours) ? workHours : 0,
  }
}

function fatigueClass(value: unknown) {
  const hours = fatigueStatus(value).todayHours
  if (hours >= 12) return 'is-severe'
  if (hours >= 8) return 'is-warning'
  return 'is-normal'
}

function fatigueText(value: unknown) {
  const hours = fatigueStatus(value).todayHours
  if (hours >= 12) return '重度疲劳'
  if (hours >= 8) return '疲劳'
  return '正常'
}

function fatigueHoursText(value: unknown) {
  const status = fatigueStatus(value)
  return `今日学习 ${formatHours(status.schoolHours)} 小时 · 打工 ${formatHours(status.workHours)} 小时`
}

async function loadLiveFatigue() {
  const qq = activeQQ.value
  if (!qq || fatigueLoadingQQ.value) return
  fatigueLoadingQQ.value = qq
  try {
    const { data } = await getPetFatigue(qq)
    if (activeQQ.value !== qq) return
    const status = data?.known === true && typeof data.fatigued === 'boolean'
      ? data.fatigued ? '疲劳' : '正常'
      : '状态未知'
    const hours = data?.todayHours
    liveFatigue.value = { qq, text: [status, typeof hours === 'number' ? `今日 ${formatHours(hours)} 小时` : '', data?.reason].filter(Boolean).join(' · ') }
  } catch (error) {
    if (activeQQ.value === qq) ElMessage.error(error instanceof Error ? error.message : '实时疲劳状态读取失败')
  } finally {
    fatigueLoadingQQ.value = ''
  }
}

function formatHours(hours: number) {
  return Number.isInteger(hours) ? String(hours) : hours.toFixed(2).replace(/0+$/, '').replace(/\.$/, '')
}

function cleanActivityText(value: unknown, fallback = '暂无') {
  if (typeof value !== 'string') return fallback
  let cleaned = value
  let start = cleaned.indexOf('![')
  while (start >= 0) {
    const labelEnd = cleaned.indexOf(']', start + 2)
    const urlStart = labelEnd >= 0 ? cleaned.indexOf('(', labelEnd + 1) : -1
    if (labelEnd < 0 || urlStart < 0) break
    let depth = 0
    let end = -1
    for (let index = urlStart; index < cleaned.length; index += 1) {
      if (cleaned[index] === '(') depth += 1
      if (cleaned[index] === ')') {
        depth -= 1
        if (depth === 0) {
          end = index + 1
          break
        }
      }
    }
    if (end < 0) break
    cleaned = `${cleaned.slice(0, start)}${cleaned.slice(end)}`
    start = cleaned.indexOf('![', start)
  }
  cleaned = cleaned.replace(/\[\s*\]\([^)]*\)/g, '')
  cleaned = cleaned.replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
  cleaned = cleaned.replace(/<img\b[^>]*>/gi, '').replace(/\s+/g, ' ').trim()
  return cleaned || fallback
}

function formatActivityRemaining(seconds: number) {
  const safeSeconds = Math.max(0, Math.floor(seconds))
  const minutes = Math.floor(safeSeconds / 60)
  const remaining = safeSeconds % 60
  return `${minutes}:${String(remaining).padStart(2, '0')}`
}

function stopActivityCountdown() {
  if (activityCountdownTimer) {
    clearInterval(activityCountdownTimer)
    activityCountdownTimer = null
  }
}

function startActivityCountdown() {
  stopActivityCountdown()
  if (!activityVisible.value || activityRemainingSeconds.value <= 0) return
  activityCountdownTimer = setInterval(() => {
    if (activityRemainingSeconds.value <= 1) {
      activityRemainingSeconds.value = 0
      stopActivityCountdown()
      return
    }
    activityRemainingSeconds.value -= 1
  }, 1000)
}

function numberValue(value: unknown) {
  return typeof value === 'number' || (typeof value === 'string' && value.trim()) ? String(value) : '暂无数据'
}

function vitalValue(value: unknown) {
  return typeof value === 'number' ? Math.max(0, Math.min(100, value)) : 0
}

let optionsRequest = 0
async function loadActivityOptions() {
  const qq = activePet.value?.qq_number
  if (!qq) return
  const request = ++optionsRequest
  const type = activityType.value
  const stillSelected = () => request === optionsRequest && qq === activeQQ.value && type === activityType.value
  activityLoading.value = true
  activityOptions.value = []
  activityCareer.value = ''
  try {
    if (activityType.value === 'work' && activityCareerType.value === undefined) {
      const overview = await getPetActivityOverview(qq, 'work')
      if (!stillSelected()) return
      activityCareers.value = activityCareerItems(overview.data?.entries).filter(item => item.name !== '???')
      const preferred = overview.data?.current_career_type
      const firstAvailable = activityCareers.value.find(careerAvailable)
      activityCareerType.value = activityCareers.value.some(item => item.career_type === preferred && careerAvailable(item)) ? preferred : firstAvailable?.career_type
      activityCareer.value = ''
      if (activityCareerType.value === undefined) return
    }
    if (activityType.value !== 'work') {
      activityCareerType.value = undefined
      activityCareers.value = []
    }
    const result = await getPetActivityOptions(qq, type, activityCareerType.value)
    if (!stillSelected()) return
    activityOptions.value = result.data?.options || []
    activityCareer.value = result.data?.career_name || ''
  } catch (error) {
    if (stillSelected()) ElMessage.error(error instanceof Error ? error.message : '活动选项加载失败')
  } finally {
    if (request === optionsRequest) activityLoading.value = false
  }
}

function interactionEventLabel(type: number) {
  return ({ 1: '喂食', 2: '来访', 4: '抚摸', 6900: '宠物 PK' } as Record<number, string>)[type] || `互动 ${type}`
}

function interactionEventType(type: number) {
  return ({ 1: 'success', 2: 'primary', 4: 'warning', 6900: 'danger' } as const)[type as 1 | 2 | 4 | 6900] || 'info'
}

function formatInteractionTime(timestamp: number) {
  if (!Number.isFinite(timestamp)) return '时间未知'
  return new Intl.DateTimeFormat('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false }).format(new Date(timestamp))
}

function qqAvatarUrl(qq: string) {
  return `https://q1.qlogo.cn/g?b=qq&nk=${encodeURIComponent(qq)}&s=100`
}

async function openInteractions() {
  if (!activePet.value) return
  interactionVisible.value = true
  interactionLoading.value = true
  interactionMessages.value = []
  try {
    const result = await getPetInteractionMessages(activePet.value.qq_number)
    interactionMessages.value = Array.isArray(result.data?.messages) ? result.data.messages : []
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '互动记录加载失败')
  } finally {
    interactionLoading.value = false
  }
}

async function openMedals() {
  if (!activePet.value) return
  medalVisible.value = true
  medalLoading.value = true
  try {
    const result = await getPetMedalGallery(activePet.value.qq_number)
    medals.value = medalItems(result.data)
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '宠物勋章加载失败')
  } finally {
    medalLoading.value = false
  }
}

async function openActivity() {
  if (!activePet.value) return
  activityVisible.value = true
  await Promise.all([loadActivityOptions(), loadActivityStatus()])
}

async function loadActivityStatus() {
  if (!activePet.value) return
  const qq = activePet.value.qq_number
  activityStatusLoading.value = true
  try {
    const result = await getPetActivityStatus(qq)
    if (qq !== activeQQ.value) return
    activityStatus.value = result.data
    activityRemainingSeconds.value = Math.max(0, Number(result.data?.remaining_seconds || 0))
    startActivityCountdown()
  } catch (error) {
    if (qq !== activeQQ.value) return
    activityStatus.value = null
    activityRemainingSeconds.value = 0
    stopActivityCountdown()
    ElMessage.error(error instanceof Error ? error.message : '活动状态加载失败')
  } finally {
    if (qq === activeQQ.value) activityStatusLoading.value = false
  }
}

async function settleActivity() {
  const qq = activeQQ.value
  const current = activityStatus.value
  if (!qq || !current?.finished || !current.story_id || settlingActivity.value || startingActivity.value) return
  settlingActivity.value = true
  activityReceipt.value = undefined
  try {
    const result = await settlePetActivity(qq, current.story_id)
    if (qq === activeQQ.value) {
      const gold = result.data?.effect_verified && result.data.reward_gold
      const message = gold ? result.message + '，获得 ' + gold + ' 金币' : result.message
      activityReceipt.value = { text: message, error: false }
      ElMessage.info(message)
    }
  } catch (error) {
    if (qq === activeQQ.value) {
      const message = error instanceof Error ? error.message : '结算结果未知，请查看活动状态'
      activityReceipt.value = { text: message, error: true }
      ElMessage.error(message)
    }
  } finally {
    if (qq === activeQQ.value) await Promise.all([loadActivityStatus(), loadPet(qq, true)])
    settlingActivity.value = false
  }
}

async function encourageActivity() {
  if (!activePet.value) return
  encouragingActivity.value = true
  try {
    const result = await encouragePetActivity(activePet.value.qq_number)
    activityReceipt.value = { text: result.message, error: false }
    ElMessage.info(result.message)
    await loadActivityStatus()
  } catch (error) {
    const message = error instanceof Error ? error.message : '鼓励失败'
    activityReceipt.value = { text: message, error: true }
    ElMessage.error(message)
  } finally {
    encouragingActivity.value = false
  }
}

async function recallActivity() {
  const qq = activeQQ.value
  const current = activityStatus.value
  if (!qq || !current?.story_id || !current.recallable || recallingActivity.value || encouragingActivity.value || !!startingActivity.value) return
  try {
    await ElMessageBox.confirm('提前召回会结束当前活动。', '召回宠物', { type: 'warning', confirmButtonText: '确认召回' })
  } catch {
    return
  }
  recallingActivity.value = true
  activityReceipt.value = undefined
  try {
    const result = await recallPetActivity(qq, current.story_id)
    activityReceipt.value = { text: result.message, error: false }
  } catch (error) {
    activityReceipt.value = { text: error instanceof Error ? error.message : '召回结果未知，请查看活动状态', error: true }
  } finally {
    await loadActivityStatus()
    recallingActivity.value = false
  }
}

async function startActivity(option: PetActivityOption) {
  if (!activePet.value || option.can_do !== true || !option.name || activityLoading.value || startingActivity.value || settlingActivity.value || activityStatusLoading.value || activityStatus.value?.story_id) return
  let work: WorkActivitySettings | undefined
  if (activityType.value === 'work') {
    if (activityCareerType.value === undefined) return ElMessage.warning('请选择职业分类')
    if (hireMode.value === 'specified' && !hireFriendQQ.value) return ElMessage.warning('请选择雇佣好友')
    work = {
      career_type: activityCareerType.value,
      hire_mode: hireMode.value,
      hire_friend_qq: hireMode.value === 'specified' ? hireFriendQQ.value : undefined,
    }
  }
  const qq = activePet.value.qq_number
  startingActivity.value = option.name
  activityReceipt.value = undefined
  try {
    const result = await startPetActivity(qq, activityType.value, option.name, option.sub_event_type, work)
    if (qq !== activeQQ.value) return
    activityReceipt.value = { text: result.message, error: false }
    ElMessage.info(result.message)
    if (props.fixedQQ) {
      await Promise.all([loadActivityStatus(), loadPet(qq, true)])
    } else {
      activityVisible.value = false
      stopActivityCountdown()
      await loadPet(qq, true)
    }
  } catch (error) {
    if (qq === activeQQ.value) {
      const message = error instanceof Error ? error.message : '启动结果未知，请查看活动状态'
      activityReceipt.value = { text: message, error: true }
      ElMessage.error(message)
      await loadActivityStatus()
    }
  } finally {
    startingActivity.value = null
  }
}


function selectQQ(qq: string) {
  if (qq !== activeQQ.value) {
    careVisible.value = false
    ++careRefresh
    ++careInventoryRequest
    careInventory.value = undefined
    careFood.value = ''
    careBath.value = ''
    activityStatus.value = null
    activityStatusLoading.value = false
    ++optionsRequest
    ++petRequest
    petError.value = ''
    petLoading.value = false
    activityLoading.value = false
    hireMode.value = 'none'
    hireFriendQQ.value = ''
    activityCareerType.value = undefined
    activityCareers.value = []
  }
  activeQQ.value = qq
  const account = accounts.value.find(item => item.qq_number === qq)
  if (!account?.expired) void loadPet(qq, true)
  else if (!overviewPet(qq)) void loadPet(qq, true)
}

onMounted(load)
onUnmounted(stopActivityCountdown)
</script>

<template>
  <div v-if="!fixedQQ" class="page-heading">
    <div><h1>宠物小屋</h1></div>
  </div>
  <el-card v-loading="loading" class="pet-page-card">
    <el-empty v-if="!fixedQQ && !accounts.length && !loading" description="暂无在线且已绑定的宠物" />
    <template v-else>
      <div v-if="!fixedQQ" class="pet-account-switcher" role="group" aria-label="切换账号">
        <button v-for="account in accounts" :key="account.qq_number" type="button" class="pet-account-button" :class="{ 'is-active': activeQQ === account.qq_number }" @click="selectQQ(account.qq_number)">
          <span class="pet-account-button-name">{{ value(account.nickname, account.qq_number) }}</span>
          <span class="pet-account-button-qq">{{ account.qq_number }}</span>
          <span class="pet-account-button-status" :class="account.online ? 'is-online' : 'is-offline'">{{ account.online ? '在线' : '离线' }}</span>
        </button>
      </div>
      <el-alert v-if="petError" :title="petError" type="error" :closable="false" show-icon>
        <el-button text type="primary" @click="loadPet(activeQQ, true)">重试</el-button>
      </el-alert>
      <div v-if="!activePet && !petError" v-loading="petLoading" class="pet-empty-state"><el-empty v-if="!petLoading" description="暂无宠物资料" /></div>
      <div v-if="activePet" class="pet-detail-view">
        <el-alert v-if="activePet.cached || activePet.profile.partial" :title="activePet.cached ? '正在显示上次保存的宠物资料' : '当前仅返回部分宠物资料'" :description="activePet.profile_notice" type="warning" :closable="false" show-icon />
        <div class="pet-detail-toolbar">
          <span>{{ value(activePet.qq_nickname, activePet.qq_number) }} · {{ activePet.qq_number }}</span>
          <button v-if="activePet.profile.pet_id" type="button" class="pet-id-copy" :title="String(activePet.profile.pet_id)" @click="copyPetID">
            <span>宠物 ID</span><strong>{{ activePet.profile.pet_id }}</strong><small><svg aria-hidden="true" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round"><rect x="8" y="8" width="13" height="13" rx="3"/><path d="M15 5a2 2 0 0 0-2-2H6a3 3 0 0 0-3 3v7a2 2 0 0 0 2 2" stroke-linecap="round"/></svg>复制</small>
          </button>
        </div>
        <div class="pet-profile">
          <div class="pet-profile-header">
            <el-avatar class="pet-profile-avatar" :size="88" :src="value(activePet.profile.avatar_url, '')">{{ value(activePet.profile.pet_name, '宠').slice(0, 1) }}</el-avatar>
            <div class="pet-profile-title">
              <div>
                <h2>{{ value(activePet.profile.pet_name) }}</h2>
                <div class="pet-profile-facts">
                  <span>{{ value(activePet.profile.species, '未知种族') }}</span>
                  <span v-if="activePet.profile.level">等级 {{ activePet.profile.level }}</span>
                </div>
              </div>
              <div class="pet-profile-summary">
                <span><small>职业</small><strong>{{ value(activePet.profile.job_name) }}</strong></span>
                <span><small>性格</small><strong>{{ value(activePet.profile.personality) }}</strong></span>
                <span><small>类型</small><strong>{{ dominantTypeLabel(activePet.dominant_type) }}</strong></span>
              </div>
            </div>
          </div>
          <div class="pet-metrics">
            <div class="pet-vitals-title">成长与财富</div>
            <div class="pet-metrics-grid">
              <div v-for="attribute in petAttributes(activePet)" :key="String(attribute.group ?? attribute.name)" class="pet-metric-card">
                <span class="pet-metric-label">{{ attribute.name || '属性' }}</span>
                <strong>{{ attribute.value ?? 0 }}</strong>
                <small v-if="metricChange(activePet, attribute.name || '')" class="pet-metric-change" :class="metricChange(activePet, attribute.name || '') > 0 ? 'is-up' : 'is-down'">{{ changeText(metricChange(activePet, attribute.name || '')) }}</small>
              </div>
              <div class="pet-metric-card is-gold">
                <span class="pet-metric-label">金币</span>
                <strong>{{ numberValue(activePet.vitals?.gold) }}</strong>
                <small v-if="metricChange(activePet, '金币')" class="pet-metric-change" :class="metricChange(activePet, '金币') > 0 ? 'is-up' : 'is-down'">{{ changeText(metricChange(activePet, '金币')) }}</small>
              </div>
              <div class="pet-metric-card is-power">
                <span class="pet-metric-label">战力</span>
                <strong>{{ numberValue(activePet.power) }}</strong>
                <small v-if="activePet.power_change" class="pet-metric-change" :class="activePet.power_change > 0 ? 'is-up' : 'is-down'">{{ changeText(activePet.power_change) }}</small>
              </div>
              <div class="pet-metric-card fatigue-metric" :class="fatigueClass(activePet.fatigue)">
                <span class="pet-metric-label">疲劳状态</span>
                <strong>{{ fatigueText(activePet.fatigue) }}</strong>
                <small>{{ fatigueHoursText(activePet.fatigue) }}</small>
                <small v-if="liveFatigue?.qq === activeQQ">{{ liveFatigue.text }}</small>
                <el-button link type="primary" :loading="fatigueLoadingQQ === activeQQ" @click="loadLiveFatigue">查询实时疲劳</el-button>
              </div>
            </div>
          </div>
          <div class="pet-vitals">
            <div class="pet-vitals-title">宠物状态</div>
            <div class="pet-vitals-grid">
              <div v-for="status in [{ label: '心情', value: activePet.vitals?.mood, color: '#7b93cf' }, { label: '饥饿', value: activePet.vitals?.hunger, color: '#e4a45f' }, { label: '清洁', value: activePet.vitals?.cleanliness, color: '#73b6a2' }, { label: '综合状态', value: typeof activePet.vitals?.total === 'number' ? Math.round(activePet.vitals.total) : activePet.vitals?.total, color: '#8c82c5' }]" :key="status.label" class="pet-vital-item"><el-progress v-if="typeof status.value === 'number'" type="dashboard" :percentage="vitalValue(status.value)" :color="status.color" :width="92" :stroke-width="9" /><span>{{ status.label }}</span><strong>{{ numberValue(status.value) }}<small v-if="typeof status.value === 'number'">/100</small></strong></div>
            </div>
          </div>
          <div class="pet-action-bar">
            <el-button type="primary" plain @click="openCare">手动照料</el-button>
            <el-button v-if="!fixedQQ" type="success" plain @click="router.push({ path: '/pet/auto-control', query: { qq: activePet.qq_number } })">自动照料</el-button>
            <el-button type="primary" plain @click="openMedals">宠物勋章</el-button>
            <el-button type="info" plain @click="openInteractions">互动记录</el-button>
            <el-button type="primary" plain @click="openActivity">宠物活动</el-button>
            <el-button v-if="!fixedQQ" type="warning" plain @click="router.push({ path: '/pet/daily-stats', query: { qq: activePet.qq_number } })">成长日报</el-button>
            <el-button v-if="!fixedQQ" type="primary" plain @click="router.push({ path: '/pet/friends', query: { qq: activePet.qq_number } })">好友乐园</el-button>
          </div>
        </div>
      </div>
    </template>
  </el-card>
  <el-dialog v-model="careVisible" title="手动照料" width="min(540px, calc(100vw - 32px))" :close-on-click-modal="!carePending">
    <el-alert v-if="fixedQQ && careReceipt" class="test-receipt" :title="careReceipt.text" :type="careReceipt.error ? 'error' : 'info'" :closable="false" show-icon />
    <el-alert v-if="careInventoryError" :title="careInventoryError" type="warning" :closable="false" />
    <div class="pet-care-controls">
      <el-select v-model="careFood" aria-label="喂食食物" :loading="careInventoryLoading && !careInventory" :disabled="!!carePending">
        <el-option label="默认食物" value="" />
        <el-option v-for="item in careFoods" :key="item.id" :label="careOptionLabel(item, 'food')" :value="item.id" />
      </el-select>
      <el-button :disabled="!!carePending" :loading="carePending === 'feed'" @click="performCare('feed')">喂食一次</el-button>
      <el-button :disabled="!!carePending" :loading="carePending === 'food'" @click="performCare('food')">购买默认食物</el-button>
      <el-select v-model="careBath" placeholder="选择洗护用品" aria-label="洗护用品" :loading="careInventoryLoading && !careInventory" :disabled="!!carePending">
        <el-option v-for="item in careBathItems" :key="item.id" :label="careOptionLabel(item, 'bath')" :value="item.name" />
      </el-select>
      <el-button :disabled="!careBath || !!carePending" :loading="carePending === 'bath'" @click="performCare('bath')">洗护一次</el-button>
      <el-button :disabled="!careBath || !!carePending" :loading="carePending === 'care'" @click="performCare('care')">各喂洗一次</el-button>
      <el-button :loading="carePreviewLoading" @click="loadNativeCarePreview">原生护理说明</el-button>
      <p v-if="carePreview.qq === activeQQ && carePreview.text">{{ carePreview.text }}</p>
      <el-button :disabled="!careBath || !!carePending" :loading="carePending === 'buyBath'" @click="performCare('buyBath')">购买洗护用品</el-button>
    </div>
  </el-dialog>
  <el-dialog v-model="medalVisible" title="宠物勋章" width="min(760px, calc(100vw - 32px))">
    <div v-loading="medalLoading" class="pet-medal-gallery">
      <el-empty v-if="!medals.length && !medalLoading" description="暂无宠物勋章" />
      <el-tooltip v-for="(item, index) in medals" :key="medalId(item, index)" :content="medalDescription(item)" placement="top">
        <div class="pet-medal-item" :class="{ 'is-locked': !item.acquired, 'is-equipped': item.equipped }">
          <img v-if="medalImage(item)" :src="medalImage(item)" :alt="medalName(item)">
          <span v-else>{{ medalName(item).slice(0, 1) }}</span>
          <strong>{{ medalName(item) }}</strong>
        </div>
      </el-tooltip>
    </div>
  </el-dialog>
  <el-dialog v-model="interactionVisible" width="min(780px, calc(100vw - 24px))" class="pet-interaction-dialog" align-center>
    <template #header>
      <div class="pet-interaction-dialog-title">
        <img v-if="activePet" class="pet-interaction-title-avatar" :src="qqAvatarUrl(activePet.qq_number)" :alt="`${activePet.qq_number} 的头像`">
        <div><strong>互动记录</strong><small>{{ value(activePet?.profile.pet_name, '宠物') }} 的访客动态</small></div>
      </div>
    </template>
    <div v-loading="interactionLoading" class="pet-interaction-content">
      <div class="pet-interaction-summary">
        <span>最近互动</span>
        <span class="pet-interaction-count">共 <strong>{{ interactionMessages.length }}</strong> 条记录</span>
      </div>
      <el-empty v-if="!interactionMessages.length && !interactionLoading" description="暂时还没有好友来互动" :image-size="88" />
      <div v-else class="pet-interaction-list">
        <article v-for="message in interactionMessages" :key="message.message_id" class="pet-interaction-item">
          <img class="pet-interaction-avatar" :src="qqAvatarUrl(message.user_id)" :alt="`${value(message.pet_name, '访客')}的头像`">
          <div class="pet-interaction-body">
            <header>
              <div class="pet-interaction-user"><strong>{{ value(message.pet_name, '神秘访客') }}</strong><small>{{ message.user_id }}</small></div>
              <time>{{ formatInteractionTime(message.timestamp) }}</time>
            </header>
            <p class="pet-interaction-message"><template v-for="(segment, index) in message.segments" :key="index"><strong v-if="segment.font_weight === '2'">{{ segment.text }}</strong><span v-else>{{ segment.text }}</span></template></p>
          </div>
          <el-tag class="pet-interaction-event" :type="interactionEventType(message.event_type)" size="small" effect="light" round>{{ interactionEventLabel(message.event_type) }}</el-tag>
        </article>
      </div>
    </div>
  </el-dialog>
  <el-dialog v-model="activityVisible" title="宠物活动" width="min(760px, calc(100vw - 32px))" class="pet-activity-dialog">
    <div v-loading="activityLoading" class="pet-activity-content">
      <el-alert v-if="fixedQQ && activityReceipt" class="test-receipt" :title="activityReceipt.text" :type="activityReceipt.error ? 'error' : 'info'" :closable="false" show-icon />
      <div class="pet-activity-status">
        <div><span>当前活动状态</span><strong>{{ activityStatus?.story_id ? `${activityStatus.finished ? '待结算' : '进行中'} · ${cleanActivityText(activityStatus.story_id)}` : '暂无进行中的活动' }}</strong></div>
        <div class="pet-activity-status-meta"><span v-if="activityStatusLoading">状态加载中</span><span v-else-if="activityStatus?.finished">活动已结束</span><span v-else-if="activityStatus?.story_id">剩余 {{ formatActivityRemaining(activityRemainingSeconds) }}</span><span v-else>暂无倒计时</span><el-button size="small" :loading="activityStatusLoading" @click="loadActivityStatus">刷新</el-button><el-button v-if="activityStatus?.finished" size="small" type="primary" :disabled="activityStatusLoading || !!startingActivity || settlingActivity" :loading="settlingActivity" @click="settleActivity">结算</el-button><el-button v-else-if="activityStatus?.story_id" size="small" :loading="encouragingActivity" @click="encourageActivity">鼓励</el-button></div>
      </div>
      <div class="pet-activity-types">
        <el-button v-for="(label, type) in activityLabels" :key="type" :disabled="!!startingActivity" :type="activityType === type ? 'primary' : 'default'" @click="activityType = type; loadActivityOptions()">{{ label }}</el-button>
        <el-button v-if="fixedQQ && activityStatus?.story_id && activityStatus.recallable && !activityStatus.finished"
          :loading="recallingActivity" :disabled="activityStatusLoading || encouragingActivity || !!startingActivity" @click="recallActivity">提前召回</el-button>
      </div>
      <div v-if="activityType === 'work'" class="pet-activity-career-selector">
        <span>职业分类</span>
        <el-select v-model="activityCareerType" :disabled="!!startingActivity" placeholder="选择职业分类" @change="changeActivityCareer">
          <el-option v-for="career in activityCareers" :key="career.career_type" :label="career.name || `职业 ${career.career_type}`" :value="career.career_type" :disabled="!careerAvailable(career)">
            <span>{{ career.name || `职业 ${career.career_type}` }}</span><small v-if="!careerAvailable(career)"> · {{ career.message || '暂不可用' }}</small>
          </el-option>
        </el-select>
      </div>
      <WorkHireSelector v-if="activityType === 'work' && activePet" :qq="activePet.qq_number"
        v-model:mode="hireMode" v-model:friendQQ="hireFriendQQ" :disabled="activityLoading || !!startingActivity" />
      <div class="pet-activity-career">{{ cleanActivityText(activityCareer, '当前活动') }}</div>
      <el-empty v-if="!activityOptions.length && !activityLoading" description="暂无可进行的活动" :image-size="72" />
      <div v-else class="pet-activity-options">
        <div v-for="(option, index) in activityOptions" :key="option.name || index" class="pet-activity-option" :class="{ 'is-unavailable': option.can_do !== true }" @click="startActivity(option)">
          <div class="pet-item-image pet-activity-icon"><img v-if="option.icon_url" :src="option.icon_url" :alt="cleanActivityText(option.name, '活动')"><span v-else>活</span></div>
          <div class="pet-activity-option-body">
            <div class="pet-activity-option-head"><strong>{{ cleanActivityText(option.name, '未命名活动') }}</strong><el-tag v-if="option.can_do === true" type="success" size="small">可以进行</el-tag><el-tag v-else type="info" size="small">暂不可用</el-tag></div>
            <div class="pet-activity-meta"><span>消耗：{{ cleanActivityText(option.cost) }}</span><span>时间：{{ cleanActivityText(option.duration) }}</span><span>获得：{{ cleanActivityText(option.reward) }}</span></div>
            <p>{{ cleanActivityText(option.description) }}</p>
            <small v-if="option.can_do !== true">{{ cleanActivityText(option.unavailable_reason, '当前无法进行') }}</small>
          </div>
          <el-button v-if="option.can_do === true" type="primary" size="small" :disabled="activityStatusLoading || !!activityStatus?.story_id || settlingActivity || !!startingActivity" :loading="startingActivity === option.name" @click.stop="startActivity(option)">开始</el-button>
        </div>
      </div>
    </div>
  </el-dialog>
</template>

<style scoped>
.pet-id-copy {
  display:inline-flex; align-items:center; min-width:0; max-width:min(100%,340px);
  gap:10px; padding:7px 11px; cursor:pointer; font:inherit; white-space:nowrap;
  background:var(--wash); border:1px solid var(--edge); border-radius:10px;
  color:var(--ink-accent); transition:background .15s,border-color .15s;
}
.pet-id-copy:hover { background:var(--el-color-primary-light-9); border-color:var(--ink-accent) }
.pet-id-copy:focus-visible { outline:2px solid var(--ink-accent); outline-offset:3px }
.pet-id-copy strong { min-width:0; overflow:hidden; text-overflow:ellipsis; font:12px/1.5 Consolas,monospace; color:#475569 }
.pet-id-copy small { display:flex; align-items:center; gap:5px; padding-left:10px; border-left:1px solid var(--edge); font-size:12px; font-weight:600 }
.test-receipt { margin-bottom: 12px; }
.pet-detail-view, .pet-profile-title, .pet-detail-toolbar > span { min-width: 0; }
.pet-profile-avatar { flex-shrink: 0; color: var(--portal-accent); }
.pet-profile-title h2, .pet-detail-toolbar > span { overflow-wrap: anywhere; }
.pet-activity-career-selector { display: grid; grid-template-columns: auto minmax(0,1fr); align-items: center; gap: 12px; margin-bottom: 12px; }
.pet-activity-status-meta { flex-wrap: wrap; }
.pet-care-controls { display: grid; grid-template-columns: minmax(9rem, 1fr) auto auto; gap: 10px; align-items: center; }
.pet-care-controls .el-button { margin: 0; }
@media (max-width: 480px) {
  .pet-care-controls { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .pet-care-controls .el-select { grid-column: 1 / -1; }
}
.pet-activity-content .pet-activity-types .el-button { margin: 0; }
@media(max-width: 480px) {
  .pet-detail-toolbar { flex-wrap: wrap; gap: 8px; }
  .pet-detail-toolbar .pet-id-copy { width:100%; max-width:100%; }
  .pet-id-copy strong { flex:1; text-align:left; }
  .pet-profile-header { align-items: flex-start; }
  .pet-profile-avatar { width: 64px; height: 64px; }
  .pet-profile-summary { gap: 10px 12px; }
  .pet-profile-summary span { min-width: 0; }
  .pet-profile-summary strong { font-size: 13px; }
  .pet-activity-types .el-button { flex: 1; }
}
</style>
