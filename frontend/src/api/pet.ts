import { get, patch, post, put } from './client'

export interface PetProfile {
  pet_name?: string
  partial?: boolean
  pet_id?: string | number
  user_id?: string
  avatar_url?: string
  personality?: string
  species?: string
  job_name?: string
  traits?: string[]
  [key: string]: unknown
}

export interface PetVitals {
  mood?: number
  hunger?: number
  cleanliness?: number
  total?: number
  gold?: number
  [key: string]: unknown
}

export interface PetFoodCatalog {
  [key: string]: unknown
}

export interface PetAttribute {
  group?: number
  name?: string
  value?: number
  [key: string]: unknown
}

export interface PetAttributes {
  pet_id?: string | number
  attributes?: PetAttribute[]
  [key: string]: unknown
}

export interface PetMetricChanges {
  gold: number
  attributes: Record<string, number>
}

export interface PetDailyStat {
  date: string
  attributes: Record<string, number>
  gold: number | null
  power: number | null
}

export interface PetFatigueStatus {
  todayHours: number
  schoolHours: number
  workHours: number
}

export interface PetMedal {
  medal_id?: string | number
  id?: string | number
  name?: string
  medal_name?: string
  progress?: string | number
  category?: string
  image_url?: string
  icon_url?: string
  requirement?: string
  description?: string
  [key: string]: unknown
}

export interface PetMedalGalleryItem extends PetMedal {
  acquired?: boolean
  equipped?: boolean
  medal?: PetMedal
}

export interface PetMedalGallery {
  pet_id?: string | number
  medals: PetMedalGalleryItem[]
}

export interface PetInteractionSegment {
  text: string
  font_weight?: string
}

export interface PetInteractionMessage {
  user_id: string
  segments: PetInteractionSegment[]
  timestamp: number
  message_id: string
  pet_name: string
  event_type: number
}

export interface PetInteractionMessages {
  limit: number
  messages: PetInteractionMessage[]
}

export interface PetPKStartResult {
  success: boolean
  pet_id: string
  friend_id: string
  friend_pet_id: string
  friend_pet_name: string
  story_id: string
  started: boolean
}

export interface PetPKStatusResult {
  success: boolean
  pet_id: string
  story_id: string
  status_received: boolean
  response_empty: boolean
  [key: string]: unknown
}

export interface AutoPKConfig {
  opponent_whitelist?: string[]
  hire_pk_enabled?: boolean
  hire_pk_friend_qq?: string
  opponent_mode?: 'safe' | 'lower' | 'specified' | 'random'
  opponent_qq?: string
  enabled: boolean
  target_starts: number
  start_time: string
  recall_on_hire: boolean
  recall_on_hire_75: boolean
  hire_recall_interval: number
}

export interface AutoPKState {
  hire_pk?: { day: string; friend_qq: string; completed: number; phase: string; message: string }
  running: boolean
  successful_starts: number
  today_starts: number
  target_starts: number
  start_time: string
  last_opponent_user_id?: string
  message: string
  last_error?: string
  last_run_at?: string
  today_rewards?: { name: string; amount: number }[]
}

export interface AutoPKLog {
  id: number
  action: string
  opponent_user_id?: string
  opponent_pet_id?: string
  opponent_power: number
  success: boolean
  message: string
  details?: string
  created_at: string
}

export interface PetPKFriend {
  pet_id: string
  pet_name: string
  user_id: string
  nickname: string
  dominant_type: number
  power: number
  pet_resolved: boolean
  [key: string]: unknown
}

export interface PetProfileItem {
  qq_number: string
  qq_nickname: string
  profile: PetProfile
  cached?: boolean
  profile_notice?: string
  vitals: PetVitals | null
  attributes: PetAttributes | null
  metric_changes: PetMetricChanges
  power: number | null
  baseline: number | null
  dominant_type: number | null
  power_change: number
  fatigue: PetFatigueStatus | null
}

export type PetActivityType = 'school' | 'work' | 'adventure'

export interface PetActivityOption {
  name?: string
  icon_url?: string
  cost?: string
  duration?: string
  duration_seconds?: number
  sub_event_type?: number
  reward?: string
  description?: string
  can_do?: boolean
  unavailable_reason?: string
  [key: string]: unknown
}

export interface PetActivityCareer {
  career_type?: number
  name?: string
  status_code?: number
  message?: string
  [key: string]: unknown
}

export interface PetActivityOverview {
  activity?: PetActivityType
  current_stage?: number
  current_career_type?: number
  last_sub_event_type?: number
  entries?: PetActivityCareer[]
  attributes?: unknown[]
  [key: string]: unknown
}

export interface PetActivityOptionsResult {
  activity?: PetActivityType
  career_name?: string
  options?: PetActivityOption[]
  overview?: PetActivityOverview | null
  current_career_type?: number
  [key: string]: unknown
}

export interface PetActivityStartResult {
  success?: boolean
  pet_id?: string
  activity?: PetActivityType
  option_name?: string
  story_id?: string
  started?: boolean
  [key: string]: unknown
}

export interface PetActivityStatus {
  story_id?: string
  state_code?: number
  remaining_seconds?: number
  duration_seconds?: number
  started_at?: number
  recallable?: boolean
  finished?: boolean
  [key: string]: unknown
}

export type WorkHireMode = 'none' | 'random' | 'specified'

export interface WorkActivitySettings {
  career_type: number
  hire_mode: WorkHireMode
  hire_friend_qq?: string
}

export interface PetAutoControlPlanItem {
  id: string
  activity: PetActivityType
  control_mode: 'count' | 'duration'
  count: number
  hours: number
  learning_target?: string
  school_option?: string
  school_sub_event_type?: number
  work_career_type?: number
  work_option?: string
  work_sub_event_type?: number
  work_hire_mode?: WorkHireMode
  work_hire_friend_qq?: string
  executed_count: number
  executed_seconds: number
  completed: boolean
}

export interface PetAutoControlConfig {
  enabled: boolean
  plan: PetAutoControlPlanItem[]
  learning_target: string
  activity_order: PetActivityType[]
  school_count: number
  work_count: number
  adventure_count: number
  school_remaining: number
  work_remaining: number
  adventure_remaining: number
  school_executed: number
  work_executed: number
  adventure_executed: number
  school_control_mode: 'count' | 'duration'
  work_control_mode: 'count' | 'duration'
  adventure_control_mode: 'count' | 'duration'
  school_duration_seconds: number
  work_duration_seconds: number
  adventure_duration_seconds: number
  school_duration_executed: number
  work_duration_executed: number
  adventure_duration_executed: number
  work_option: string
  auto_feed_enabled: boolean
  auto_feed_threshold: number
  care_cooldown_seconds?: number
  auto_feed_food: string
  auto_bathe_enabled: boolean
  auto_bathe_threshold: number
  auto_bathe_item: string
  encourage_probability: number
  auto_poke_enabled: boolean
  auto_poke_start_time: string
  auto_poke_daily_count: number
  auto_poke_interval_seconds: number
  auto_poke_last_run_at?: string
  auto_poke_last_friend_qq?: string
  auto_feed_friend_enabled: boolean
  auto_feed_friend_daily_limit: number
  auto_feed_friend_daily_count: number
  auto_feed_friend_interval_seconds: number
  auto_feed_friend_last_run_at?: string
  auto_feed_friend_last_friend_qq?: string
  auto_feed_friend_food_id: string
  // 喂食好友阈值：好友饥饿度低于等于该值才喂食，高于则跳过
  auto_feed_friend_threshold: number
  // 自动打工雇佣好友开关
  auto_hire_enabled: boolean
  // 指定雇佣好友名单（QQ 号数组）；空数组表示在空闲好友中按金币加成优先雇佣
  auto_hire_whitelist: string[]
  // 历史遗留字段（原“提醒时是否同时戳好友”子开关）；新版提醒仅在宠物内、不戳聊天，已不使用，保留兼容
  auto_poke_friend_enabled: boolean
  // 指定喂食好友名单（QQ 号数组）；空数组表示喂食全部好友
  auto_feed_friend_whitelist: string[]
  // 自动领取自己福袋
  auto_coin_bag_self_enabled: boolean
  // 自动领取好友福袋
  auto_coin_bag_friend_enabled: boolean
  auto_coin_bag_friend_interval_seconds: number
  // 同一好友福袋滚动复查间隔（秒），默认 10800（3 小时）
  auto_coin_bag_friend_recheck_seconds: number
  auto_coin_bag_friend_whitelist: string[]
  // 自动给好友清洁：与自动喂好友对称，支持白名单选择、每日上限、间隔与洗护用品
  auto_bathe_friend_enabled: boolean
  auto_bathe_friend_daily_limit: number
  auto_bathe_friend_daily_count: number
  auto_bathe_friend_interval_seconds: number
  auto_bathe_friend_last_run_at?: string
  auto_bathe_friend_last_friend_qq?: string
  auto_bathe_friend_item: string
  // 洗护好友阈值：好友清洁度低于等于该值才洗护，高于则跳过
  auto_bathe_friend_threshold: number
  auto_bathe_friend_whitelist: string[]
  // 每日分享领金币：把 Ark 卡片发给本号自身后上报领取，每日一次
  auto_daily_share_enabled: boolean
  auto_daily_share_last_run_at?: string
  // 摸一摸火花好友：每日遍历有火花的好友，先取真实 pet_id 再摸，系统可能奖励金币/心情
  auto_touch_friend_enabled: boolean
  auto_touch_friend_last_run_at?: string
  last_reset_date: string
}

export type WelfareKey = 'christmas' | 'study_milk' | 'study_yogurt' | 'work_tea' | 'daily_share' | 'work_ad_gold' | 'free_milk' | 'ad_milk' | 'daily_cookie' | 'member_reward' | 'native_care' | 'native_friend_care' | 'hire_feed' | 'work_coffee' | 'coin_bag_self_share' | 'coin_bag_friend_share'

export interface WelfareItem {
  can_check?: boolean
  key: WelfareKey
  name: string
  enabled: boolean
  available: boolean
  status: 'idle' | 'pending' | 'running' | 'shared' | 'claimed' | 'failed' | 'unavailable' | 'waiting' | 'unknown'
  message: string
  last_run_at: string
}

export interface DailyWelfare {
  run_time?: string
  date: string
  items: WelfareItem[]
  receipt?: WelfareItem
}

export interface PetAutoControlInventory {
  food_inventory: PetFoodCatalog | PetFoodCatalog[]
  // 食物商店目录（qqpet_get_food_shop）：含官方 name/food_id/gold，用于下拉选择
  food_shop: PetFoodCatalog | PetFoodCatalog[]
  bath_inventory: PetFoodCatalog | PetFoodCatalog[]
  bath_catalog: PetFoodCatalog | PetFoodCatalog[]
}

export interface PetAutoControlState {
  running: boolean
  current_activity: PetActivityType | ''
  current_option: string
  message: string
  last_action: string
  last_error?: string
  last_run_at?: string
  coin_bag_today_count?: number
  coin_bag_today_coins?: number
  touch_friend_notice?: string
  touch_friend_today_count?: number
  touch_friend_today_coins?: number
  start_protection?: {
    code: number
    failures: number
    paused: boolean
    retry_at?: string
  }
}

export interface PetAutoControlLog {
  id: number
  action: string
  activity: PetActivityType | ''
  option_name: string
  success: boolean
  message: string
  details: string
  created_at: string
}

export interface PetAccount { qq_number: string; nickname: string; service_months: number; service_expires_at: string; expired: boolean; online: boolean }

export interface PetFriend {
  friend_qq: string
  nickname: string
  has_pet: boolean
  pet_id: string
  friend_data?: Record<string, unknown>
  pet_data?: Record<string, unknown>
  updated_at?: string
}

export interface FriendLibraryEntry {
  friend_qq: string
  nickname: string
  has_pet: boolean
  pet_known: boolean
  pet_id: string
  pet_checked_at: string
  has_spark: boolean
}

export interface FriendLibrarySnapshot {
  initialized: boolean
  revision: number
  refreshed_at: string
  friends: FriendLibraryEntry[]
  diagnostics?: {
    received: number
    unique: number
    duplicates: number
    excluded_self: number
    excluded_official_prefix: number
    published: number
    relation_unique: number
    relation_outside_directory: number
    completeness: 'unverified'
  }
}

export const getPetFriendLibrary = (qq: string) => get<FriendLibrarySnapshot>(`/api/pets/${encodeURIComponent(qq)}/friend-library`)

export interface FriendPetProfile {
  friend_uin: string
  pet_id: string
  source?: string
  partial?: boolean
  vitals?: {
    cleanliness?: number
    hunger?: number
    mood?: number
    total?: number
    pet_id?: string
  }
  [key: string]: unknown
}

export interface PetFriendRefreshState {
  status: 'idle' | 'running' | 'completed' | 'failed'
  message: string
  error?: string
  total_count?: number
  started_at?: string | null
  finished_at?: string | null
  updated_at?: string
}

export const getPetFriends = (qq: string) => get<PetFriend[]>(`/api/pets/${encodeURIComponent(qq)}/friends`)
export const refreshPetFriends = (qq: string) => post<PetFriendRefreshState>(`/api/pets/${encodeURIComponent(qq)}/friends/refresh`)
export const filterPetFriends = (qq: string) => post<PetFriendRefreshState>(`/api/pets/${encodeURIComponent(qq)}/friends/filter`)
export const getPetFriendRefreshState = (qq: string) => get<PetFriendRefreshState>(`/api/pets/${encodeURIComponent(qq)}/friends/refresh-state`)
export const bindPetFriendID = (qq: string, friendID: string, petID: string) => put<FriendPetProfile>(`/api/pets/${encodeURIComponent(qq)}/friends/${encodeURIComponent(friendID)}/pet-id`, { pet_id: petID })
export const getPetFriendProfile = (qq: string, friendID: string) => get<FriendPetProfile>(`/api/pets/${encodeURIComponent(qq)}/friends/${encodeURIComponent(friendID)}/pet-profile`)
export const pokePetFriend = (qq: string, friendID: string) => post<unknown>(`/api/pets/${encodeURIComponent(qq)}/friends/${encodeURIComponent(friendID)}/poke`)
export const pokeFriendPet = (qq: string, friendID: string) => post<unknown>(`/api/pets/${encodeURIComponent(qq)}/friends/${encodeURIComponent(friendID)}/pet-poke`)
export const feedPetFriend = (qq: string, friendID: string, body: { pet_id?: string; food_id?: string; feed_type?: number }) => post<unknown>(`/api/pets/${encodeURIComponent(qq)}/friends/${encodeURIComponent(friendID)}/feed`, body)
export const bathePetFriend = (qq: string, friendID: string, itemID: string) => post<unknown>(`/api/pets/${encodeURIComponent(qq)}/friends/${encodeURIComponent(friendID)}/bathe`, { item_id: itemID })
export const visitPetFriend = (qq: string, friendID: string) => post<unknown>(`/api/pets/${encodeURIComponent(qq)}/friends/${encodeURIComponent(friendID)}/visit`, {})
export const getPetAccounts = (options?: { cached?: boolean }) =>
  get<PetAccount[]>(options?.cached ? '/api/pets/accounts?cached=1' : '/api/pets/accounts')
export const getPetVitals = (qq: string) => get<PetVitals>(`/api/pets/${encodeURIComponent(qq)}/vitals`, { timeoutMs: 12000, cache: 'no-store' })
export const getPetProfile = (qq: string) => get<PetProfileItem>(`/api/pets/${encodeURIComponent(qq)}`, { timeoutMs: 22000 })
export const getPetPKFriends = (qq: string, cursor = '') => get<{ friends: (PetPKFriend & { displayed_pk_power?: number })[]; next_cursor?: string; has_more?: boolean }>(`/api/pets/${encodeURIComponent(qq)}/pk-friends?cursor=${encodeURIComponent(cursor)}`)
export const getPetFatigue = (qq: string) => get<{ known?: boolean; tier?: string; reason?: string; todayHours?: number | null; fatigued?: boolean | null }>(`/api/pets/${encodeURIComponent(qq)}/fatigue`)
export const startPetPK = (qq: string, friendID: string, friendPetID: string) => post<PetPKStartResult>(`/api/pets/${encodeURIComponent(qq)}/pk-start`, { friend_id: friendID, friend_pet_id: friendPetID })
export const getPetPKStatus = (qq: string, storyID: string) => get<PetPKStatusResult>(`/api/pets/${encodeURIComponent(qq)}/pk-status?story_id=${encodeURIComponent(storyID)}`)
export const settlePetPK = (qq: string, storyID: string) => post<PetPKStatusResult>(`/api/pets/${encodeURIComponent(qq)}/pk-settle`, { story_id: storyID })
export const getAutoPKConfig = (qq: string) => get<AutoPKConfig>(`/api/pets/${encodeURIComponent(qq)}/auto-pk/config`, { cache: 'no-store' })
export const saveAutoPKRecallConfig = (qq: string, recallOnHire: boolean, recallOnHire75: boolean, hireRecallInterval: number) => put<AutoPKConfig>(`/api/pets/${encodeURIComponent(qq)}/auto-pk/config`, { recall_on_hire: recallOnHire, recall_on_hire_75: recallOnHire75, hire_recall_interval: hireRecallInterval })
export const startAutoPK = (qq: string) => post<AutoPKState>(`/api/pets/${encodeURIComponent(qq)}/auto-pk/start`)
export const saveAutoPKOpponent = (qq: string, mode: NonNullable<AutoPKConfig['opponent_mode']>, target: string) => put<AutoPKConfig>(`/api/pets/${encodeURIComponent(qq)}/auto-pk/config`, { opponent_mode: mode, opponent_qq: target })
export const stopAutoPK = (qq: string) => post<AutoPKState>(`/api/pets/${encodeURIComponent(qq)}/auto-pk/stop`)
export const getAutoPKState = (qq: string) => get<AutoPKState>(`/api/pets/${encodeURIComponent(qq)}/auto-pk/state`)
export const getAutoPKLogs = (qq: string, limit = 20, before = 0) => get<AutoPKLog[]>(`/api/pets/${encodeURIComponent(qq)}/auto-pk/logs?limit=${limit}&scope=all&before=${before}`)
export const getPetMedalGallery = (qq: string) => get<PetMedalGallery>(`/api/pets/${encodeURIComponent(qq)}/medals`)
export const getPetInteractionMessages = (qq: string) => get<PetInteractionMessages>(`/api/pets/${encodeURIComponent(qq)}/interaction-messages`)
export const getPetDailyStats = (qq: string, range: '7d' | '30d' = '7d') => get<PetDailyStat[]>(`/api/pets/${encodeURIComponent(qq)}/daily-stats?range=${range}`)
const petMutationTimeout = { timeoutMs: 65000 }

export const feedPetByID = (qq: string, foodID: string) => post<unknown>(`/api/pets/${encodeURIComponent(qq)}/feed?food_id=${encodeURIComponent(foodID)}`, undefined, petMutationTimeout)
export const buyPetFood = (qq: string) => post<unknown>(`/api/pets/${encodeURIComponent(qq)}/food-purchase`, undefined, petMutationTimeout)
export const getPetActivityOverview = (qq: string, activity: PetActivityType) => get<PetActivityOverview>(`/api/pets/${encodeURIComponent(qq)}/activity-overview?activity=${encodeURIComponent(activity)}`)
export const getPetActivityOptions = (qq: string, activity: PetActivityType, careerType?: number) => get<PetActivityOptionsResult>(`/api/pets/${encodeURIComponent(qq)}/activity-options?activity=${encodeURIComponent(activity)}${careerType !== undefined ? `&career_type=${encodeURIComponent(careerType)}` : ''}`)
export const startPetActivity = (qq: string, activity: PetActivityType, optionName: string, subEventType?: number, work?: WorkActivitySettings) =>
  post<PetActivityStartResult>(`/api/pets/${encodeURIComponent(qq)}/activity-start`, {
    activity,
    option_name: optionName,
    ...(subEventType !== undefined ? { sub_event_type: subEventType } : {}),
    ...(activity === 'work' ? work : undefined),
  }, petMutationTimeout)
export const settlePetActivity = (qq: string, storyID: string) =>
  post<{ effect_verified?: boolean; reward_gold?: number }>(`/api/pets/${encodeURIComponent(qq)}/activity-settle`, { story_id: storyID }, petMutationTimeout)
export const getPetActivityStatus = (qq: string) => get<PetActivityStatus>(`/api/pets/${encodeURIComponent(qq)}/activity-status`)
export const recallPetActivity = (qq: string, storyID: string) => post<unknown>(`/api/pets/${encodeURIComponent(qq)}/activity-recall`, { story_id: storyID }, petMutationTimeout)
export const encouragePetActivity = (qq: string) => post<unknown>(`/api/pets/${encodeURIComponent(qq)}/activity-encourage`)
export const getPetAutoControlInventory = (qq: string) => get<PetAutoControlInventory>(`/api/pets/${encodeURIComponent(qq)}/auto-control/inventory`)
export const getPetBoostInventory = (qq: string) => get<{ stock: Record<string, number>; errors: Record<string, string> }>(`/api/pets/${encodeURIComponent(qq)}/auto-control/inventory?boost=1`)
export const getPetAutoControlConfig = (qq: string) => get<PetAutoControlConfig>(`/api/pets/${encodeURIComponent(qq)}/auto-control/config`, { cache: 'no-store' })
export const getDailyWelfare = (qq: string) => get<DailyWelfare>(`/api/pets/${encodeURIComponent(qq)}/auto-control/welfare`, { cache: 'no-store' })
export const saveWelfareTime = (qq: string, run_time: string) => patch<DailyWelfare>(`/api/pets/${encodeURIComponent(qq)}/auto-control/welfare`, { run_time })
export const saveDailyWelfare = (qq: string, key: WelfareKey, enabled: boolean) => patch<DailyWelfare>(`/api/pets/${encodeURIComponent(qq)}/auto-control/welfare`, { key, enabled })
export const claimDailyWelfare = (qq: string, key: WelfareKey) => post<DailyWelfare>(`/api/pets/${encodeURIComponent(qq)}/auto-control/welfare/claim`, { key }, { timeoutMs: 130000 })
interface FriendActionReceipt {
  status: 'waiting' | 'confirmed' | 'submitted'
  message: string
  coins?: string
}
export const claimPetCoinBag = (qq: string, friendID = '') => post<FriendActionReceipt>(`/api/pets/${encodeURIComponent(qq)}/coin-bag/claim`, { friend_id: friendID }, petMutationTimeout)
export const touchPetSparkFriend = (qq: string, friendID: string) => post<FriendActionReceipt>(`/api/pets/${encodeURIComponent(qq)}/friends/touch-spark`, { friend_id: friendID }, petMutationTimeout)
export interface PetAutoControlRhythm {
  quiet_enabled: boolean
  quiet_start: string
  quiet_end: string
  task_interval_seconds: number
  adventure_interval_seconds?: number
  settlement_wait_seconds: number
  detection_interval_seconds: number
}
export const getPetAutoControlRhythm = (qq: string) => get<PetAutoControlRhythm>(`/api/pets/${encodeURIComponent(qq)}/auto-control/rhythm`, { cache: 'no-store' })
export const savePetAutoControlRhythm = (qq: string, rhythm: PetAutoControlRhythm) => put<PetAutoControlRhythm>(`/api/pets/${encodeURIComponent(qq)}/auto-control/rhythm`, rhythm)
export const savePetAutoControlConfig = (qq: string, config: PetAutoControlConfig) => put<PetAutoControlConfig>(`/api/pets/${encodeURIComponent(qq)}/auto-control/config?preserve_switches=1`, config)
export const savePetAutoControlSwitch = (qq: string, field: string, enabled: boolean) => patch<{ enabled: boolean }>(`/api/pets/${encodeURIComponent(qq)}/auto-control/config`, { field, enabled })
export const getPetAutoControlState = (qq: string) => get<PetAutoControlState>(`/api/pets/${encodeURIComponent(qq)}/auto-control/state`)
export const getPetAutoControlLogs = (qq: string, limit = 20, before?: number) => get<PetAutoControlLog[]>(`/api/pets/${encodeURIComponent(qq)}/auto-control/logs?limit=${limit}${before === undefined ? '' : `&scope=summary&before=${before}`}`)
export const bathePet = (qq: string, itemName = '香皂片') => post<unknown>(`/api/pets/${encodeURIComponent(qq)}/bathe?item_name=${encodeURIComponent(itemName)}`, undefined, petMutationTimeout)
export const getPetCarePreview = (qq: string) => get<{ title: string; description: string; items: string }>(`/api/pets/${encodeURIComponent(qq)}/care-preview`, { cache: 'no-store' })
export const buyPetBathItem = (qq: string, itemName: string) => post<unknown>(`/api/pets/${encodeURIComponent(qq)}/bath-purchase?item_name=${encodeURIComponent(itemName)}`, undefined, petMutationTimeout)

export const saveHirePKConfig = (qq: string, enabled: boolean, friend: string) => put<AutoPKConfig>(`/api/pets/${encodeURIComponent(qq)}/auto-pk/config`, {hire_pk_enabled: enabled, hire_pk_friend_qq: friend})
export const runHirePK = (qq: string) => post(`/api/pets/${encodeURIComponent(qq)}/auto-pk/hire/run`, undefined, {timeoutMs: 120000})
