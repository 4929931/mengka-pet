<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { useRoute } from 'vue-router'
import { bathePetFriend, bindPetFriendID, feedPetFriend, filterPetFriends, getPetAccounts, getPetAutoControlInventory, getPetFriendProfile, getPetFriendRefreshState, getPetFriends, pokeFriendPet, pokePetFriend, refreshPetFriends, visitPetFriend, type FriendPetProfile, type PetAccount, type PetFriend, type PetFriendRefreshState } from '../../../api/pet'
import { extractCatalogItems, type CatalogOption } from '../../../utils/petCatalog'

const props = defineProps<{ fixedQQ?: string }>()
const route = useRoute()
const loading = ref(true)
const accountsError = ref('')
const friendsLoaded = ref(false)
const friendsLoading = ref(false)
const friendsError = ref('')
const stateError = ref('')
const refreshing = ref(false)
const filtering = ref(false)
const accounts = ref<PetAccount[]>([])
const activeQQ = ref('')
const friends = ref<PetFriend[]>([])
const refreshState = ref<PetFriendRefreshState | null>(null)
const page = ref(1)
const pageSize = 40
let selectionGeneration = 0
let stateReadSerial = 0
let friendsReadSerial = 0
const pokingQQ = ref('')
const bindingVisible = ref(false)
const bindingFriend = ref<PetFriend | null>(null)
const petID = ref('')
const binding = ref(false)
const profileVisible = ref(false)
const profileLoading = ref(false)
const profileFriend = ref<PetFriend | null>(null)
const profile = ref<FriendPetProfile | null>(null)
const feedingQQ = ref('')
const careQQ = ref('')
const bathFriend = ref<PetFriend | null>(null)
const bathVisible = ref(false)
const bathLoading = ref(false)
const bathItems = ref<CatalogOption[]>([])
const bathItemID = ref('')
let pollTimer: ReturnType<typeof setTimeout> | null = null

const petFriends = computed(() => friends.value.filter(item => item.has_pet && !item.friend_qq.startsWith('2854')))
const visibleFriends = computed(() => {
  const first = (page.value - 1) * pageSize
  return petFriends.value.slice(first, first + pageSize)
})
const petFriendCount = computed(() => petFriends.value.length)
const boundFriendCount = computed(() => petFriends.value.filter(item => item.pet_id).length)
const isRunning = computed(() => refreshing.value || filtering.value || refreshState.value?.status === 'running')

watch(petFriends, rows => {
  page.value = Math.min(page.value, Math.max(1, Math.ceil(rows.length / pageSize)))
})

function qqAvatarUrl(qq: string) {
  return `https://q1.qlogo.cn/g?b=qq&nk=${encodeURIComponent(qq)}&s=100`
}

function stopPolling() {
  if (pollTimer !== null) clearTimeout(pollTimer)
  pollTimer = null
}

async function loadFriends() {
  if (!activeQQ.value || friendsLoading.value) return
  const generation = selectionGeneration
  const serial = ++friendsReadSerial
  const current = () => generation === selectionGeneration && serial === friendsReadSerial
  friendsLoading.value = true
  friendsError.value = ''
  try {
    const result = await getPetFriends(activeQQ.value)
    if (!current()) return
    friends.value = result.data ?? []
    friendsLoaded.value = true
  } catch (error) {
    if (current()) {
      friendsError.value = error instanceof Error ? error.message : '好友列表读取失败'
    }
  } finally {
    if (current()) friendsLoading.value = false
  }
}

// 完成手动操作时废弃已在途的旧读取，避免它盖过新快照。
function invalidateFriendReads() {
  friendsReadSerial++
  friendsLoading.value = false
}

async function checkRefreshState(tracking = false) {
  if (!activeQQ.value) return
  stopPolling()
  const generation = selectionGeneration
  const serial = ++stateReadSerial
  stateError.value = ''
  try {
    const result = await getPetFriendRefreshState(activeQQ.value)
    if (generation !== selectionGeneration || serial !== stateReadSerial) return
    refreshState.value = result.data
    if (result.data?.status === 'running') {
      startPolling()
      return
    }
    if (!tracking) return
    if (result.data?.status === 'completed') {
      invalidateFriendReads()
      void loadFriends()
    ElMessage.success(result.data.message || '好友列表已更新。')
    } else if (result.data?.status === 'failed') {
      ElMessage.error(result.data.error || result.data.message || '好友列表刷新失败')
    }
  } catch (error) {
    if (generation !== selectionGeneration || serial !== stateReadSerial) return
    stateError.value = error instanceof Error ? error.message : '刷新状态读取失败'
  }
}

function startPolling() {
  stopPolling()
  pollTimer = setTimeout(() => void checkRefreshState(true), 1500)
}

const feedVisible = ref(false)
const feedingFriend = ref<PetFriend | null>(null)
const feeding = ref(false)
const feedFoodID = ref('')
const feedType = ref<number | undefined>(undefined)

function openFeed(friend: PetFriend) {
  feedingFriend.value = friend
  feedFoodID.value = ''
  feedType.value = undefined
  feedVisible.value = true
}

async function feedFriend() {
  const friend = feedingFriend.value
  if (!activeQQ.value || !friend || feeding.value) return
  const generation = selectionGeneration
  feeding.value = true
  feedingQQ.value = friend.friend_qq
  try {
    const body: { pet_id?: string; food_id?: string; feed_type?: number } = {}
    if (friend.pet_id) body.pet_id = friend.pet_id
    if (feedFoodID.value.trim()) body.food_id = feedFoodID.value.trim()
    if (feedType.value !== undefined && feedType.value > 0) body.feed_type = feedType.value
    const result = await feedPetFriend(activeQQ.value, friend.friend_qq, body)
    if (generation !== selectionGeneration) return
    ElMessage.info(result.message)
    feedVisible.value = false
  } catch (error) {
    if (generation === selectionGeneration) ElMessage.error(error instanceof Error ? error.message : '喂食失败')
  } finally {
    if (generation === selectionGeneration) {
      feeding.value = false
      feedingQQ.value = ''
    }
  }
}

async function pokeFriend(friend: PetFriend) {
  if (!activeQQ.value || pokingQQ.value) return
  const generation = selectionGeneration
  pokingQQ.value = friend.friend_qq
  try {
    await pokePetFriend(activeQQ.value, friend.friend_qq)
    if (generation !== selectionGeneration) return
    ElMessage.success(`已踩 ${friend.nickname || friend.friend_qq} 的宠物`)
  } catch (error) {
    if (generation !== selectionGeneration) return
    const message = error instanceof Error ? error.message : '踩一踩失败'
    if (message.includes('errorCode=136201') || message.includes('没有宠物')) {
      friends.value = friends.value.map(item => item.friend_qq === friend.friend_qq ? { ...item, has_pet: false } : item)
    }
    ElMessage.error(message)
  } finally {
    if (generation === selectionGeneration) pokingQQ.value = ''
  }
}

async function openBath(friend: PetFriend) {
  const generation = selectionGeneration
  bathFriend.value = friend
  bathItems.value = []
  bathItemID.value = ''
  bathVisible.value = true
  bathLoading.value = true
  try {
    const result = await getPetAutoControlInventory(activeQQ.value)
    if (generation === selectionGeneration) bathItems.value = extractCatalogItems(result.data?.bath_catalog, 'item_id')
  } catch (error) {
    if (generation === selectionGeneration) ElMessage.error(error instanceof Error ? error.message : '洗护用品读取失败')
  } finally {
    if (generation === selectionGeneration) bathLoading.value = false
  }
}

async function runFriendCare(friend: PetFriend, action: 'bathe' | 'visit' | 'poke') {
  const qq = activeQQ.value
  const generation = selectionGeneration
  if (!qq || careQQ.value || (action === 'bathe' && !bathItemID.value)) return
  careQQ.value = friend.friend_qq
  try {
    const result = await (action === 'bathe'
      ? bathePetFriend(qq, friend.friend_qq, bathItemID.value)
      : action === 'visit' ? visitPetFriend(qq, friend.friend_qq) : pokeFriendPet(qq, friend.friend_qq))
    if (generation !== selectionGeneration) return
    ElMessage.info(result.message)
    if (action === 'bathe') bathVisible.value = false
  } catch (error) {
    if (generation === selectionGeneration) ElMessage.error(error instanceof Error ? error.message : '好友宠物操作失败')
  } finally {
    if (generation === selectionGeneration) careQQ.value = ''
  }
}

function openBinding(friend: PetFriend) {
  bindingFriend.value = friend
  petID.value = ''
  bindingVisible.value = true
}

async function bindFriend() {
  const friend = bindingFriend.value
  const value = petID.value.trim()
  if (!activeQQ.value || !friend || !value || binding.value) return
  const generation = selectionGeneration
  binding.value = true
  try {
    await bindPetFriendID(activeQQ.value, friend.friend_qq, value)
    if (generation !== selectionGeneration) return
    ElMessage.success('已把 Pet ID 保存到这位好友名下。')
    bindingVisible.value = false
    bindingFriend.value = null
    invalidateFriendReads()
    await loadFriends()
  } catch (error) {
    if (generation === selectionGeneration) ElMessage.error(error instanceof Error ? error.message : '好友 Pet ID 绑定失败')
  } finally {
    if (generation === selectionGeneration) binding.value = false
  }
}

async function openProfile(friend: PetFriend) {
  if (!activeQQ.value || profileLoading.value) return
  const generation = selectionGeneration
  profileVisible.value = true
  profileLoading.value = true
  profileFriend.value = friend
  profile.value = null
  try {
    const result = await getPetFriendProfile(activeQQ.value, friend.friend_qq)
    if (generation === selectionGeneration) profile.value = result.data
  } catch (error) {
    if (generation === selectionGeneration) {
      profileVisible.value = false
      ElMessage.error(error instanceof Error ? error.message : '好友宠物资料加载失败')
    }
  } finally {
    if (generation === selectionGeneration) profileLoading.value = false
  }
}

async function refresh() {
  if (!activeQQ.value || isRunning.value) return
  stateReadSerial++
  stopPolling()
  const qq = activeQQ.value
  const generation = selectionGeneration
  refreshing.value = true
  try {
    const result = await refreshPetFriends(qq)
    if (qq !== activeQQ.value || generation !== selectionGeneration) return
    stateError.value = ''
    refreshState.value = result.data || { status: 'running', message: '正在刷新好友' }
    ElMessage.info('数据刷新中，请勿频繁点击')
    startPolling()
  } catch (error) {
    if (generation !== selectionGeneration) return
    ElMessage.error(error instanceof Error ? error.message : '好友列表刷新失败')
    void checkRefreshState()
  } finally {
    if (generation === selectionGeneration) refreshing.value = false
  }
}

async function filterFriends() {
  if (!activeQQ.value || isRunning.value) return
  stateReadSerial++
  stopPolling()
  const qq = activeQQ.value
  const generation = selectionGeneration
  filtering.value = true
  try {
    const result = await filterPetFriends(qq)
    if (generation !== selectionGeneration) return
    stateError.value = ''
    refreshState.value = result.data || { status: 'running', message: '正在过滤好友' }
    ElMessage.info('正在复查未绑定 Pet ID 的宠物好友')
    startPolling()
  } catch (error) {
    if (generation !== selectionGeneration) return
    ElMessage.error(error instanceof Error ? error.message : '好友过滤失败')
    void checkRefreshState()
  } finally {
    if (generation === selectionGeneration) filtering.value = false
  }
}

function selectAccount(account: PetAccount) {
  if (activeQQ.value === account.qq_number) return
  selectionGeneration++
  stopPolling()
  invalidateFriendReads()
  activeQQ.value = account.qq_number
  friends.value = []
  page.value = 1
  refreshing.value = false
  filtering.value = false
  refreshState.value = null
  friendsLoaded.value = false
  friendsError.value = ''
  stateError.value = ''
  feedVisible.value = bindingVisible.value = profileVisible.value = false
  feedingFriend.value = bindingFriend.value = profileFriend.value = null
  feeding.value = binding.value = profileLoading.value = false
  feedingQQ.value = pokingQQ.value = ''
  careQQ.value = ''
  bathVisible.value = bathLoading.value = false
  bathFriend.value = null
  profile.value = null
  void loadFriends()
  void checkRefreshState()
}

const friendTimeFormatter = new Intl.DateTimeFormat('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false })

function formatTime(value?: string) {
  if (!value) return '暂无'
  const time = Date.parse(value)
  return Number.isNaN(time) ? '暂无' : friendTimeFormatter.format(time)
}

function profileValue(value: unknown) {
  return value === undefined || value === null || value === '' ? '暂无' : String(value)
}

async function load() {
  const generation = selectionGeneration
  loading.value = true
  accountsError.value = ''
  try {
    const result = await getPetAccounts({ cached: true })
    if (generation !== selectionGeneration) return
    accounts.value = result.data || []
  } catch (error) {
    if (generation === selectionGeneration) accountsError.value = error instanceof Error ? error.message : '账号列表读取失败'
    return
  } finally {
    if (generation === selectionGeneration) loading.value = false
  }
  const requested = props.fixedQQ ?? String(route.query.qq || '')
  const account = accounts.value.find(item => item.qq_number === requested)
    ?? (!props.fixedQQ ? accounts.value.find(item => !item.expired) : undefined)
  if (account) selectAccount(account)
}

onMounted(() => void load())
onUnmounted(() => { selectionGeneration++; stopPolling() })
</script>

<template>
  <div v-if="!fixedQQ" class="page-heading"><div><h1>好友乐园</h1><p>管理好友的宠物 ID，查看宠物资料并与好友互动。</p></div></div>
  <el-card v-loading="loading" class="pet-friends-card">
    <el-alert v-if="accountsError" type="error" :closable="false" :title="`账号列表读取失败：${accountsError}`">
      <el-button size="small" @click="load()">重试读取账号</el-button>
    </el-alert>
    <el-empty v-else-if="!loading && (!accounts.length || (fixedQQ && !activeQQ))" description="请先到「QQ 账号」绑定一个账号。" />
    <template v-else-if="accounts.length">
      <div v-if="!fixedQQ" class="pet-account-switcher" role="group" aria-label="切换账号"><button v-for="account in accounts" :key="account.qq_number" type="button" class="pet-account-button" :class="{ 'is-active': activeQQ === account.qq_number }" @click="selectAccount(account)"><span class="pet-account-button-name">{{ account.nickname || account.qq_number }}</span><span class="pet-account-button-qq">QQ {{ account.qq_number }}</span></button></div>
      <el-alert v-if="stateError" class="pet-friends-alert" type="warning" :closable="false" :title="`无法确认刷新状态：${stateError}`">
        <el-button size="small" @click="checkRefreshState(refreshState?.status === 'running')">重试读取状态</el-button>
      </el-alert>
      <div class="pet-friends-toolbar">
        <div class="pet-friends-summary">
          <span>当前好友 <strong>{{ friendsLoaded ? friends.length : '—' }}</strong></span>
          <span>拥有宠物 <strong>{{ friendsLoaded ? petFriendCount : '—' }}</strong></span>
          <span>已绑定 Pet ID <strong>{{ friendsLoaded ? boundFriendCount : '—' }}</strong></span>
        </div>
        <div class="pet-friends-toolbar-actions">
          <el-button :loading="filtering" :disabled="!activeQQ || isRunning || !petFriends.length" @click="filterFriends">{{ filtering ? '过滤中...' : '过滤好友' }}</el-button>
          <el-button type="primary" :loading="refreshing" :disabled="!activeQQ || isRunning" @click="refresh">{{ refreshing ? '刷新中...' : '刷新好友列表' }}</el-button>
        </div>
      </div>
      <p v-if="activeQQ" class="pet-friend-dialog-tip">刷新时从宠物等级榜获取宠物 ID 并保存到本账号的固定好友库，保留未上榜的旧好友。同时同步榜单中的火花关系。</p>
      <el-alert v-if="refreshState?.status === 'running'" class="pet-friends-alert" type="info" :closable="false" :title="refreshState.message || '正在处理好友列表，完成后自动更新。'" />
      <el-alert v-else-if="refreshState?.status === 'failed'" class="pet-friends-alert" type="error" :closable="false" :title="refreshState.message || '好友处理失败'">
        <span v-if="refreshState.error && refreshState.error !== refreshState.message">{{ refreshState.error }}</span>
      </el-alert>
      <el-alert v-else-if="refreshState?.status === 'completed' && refreshState.message" class="pet-friends-alert" type="success" :closable="false" :title="refreshState.message" />
      <el-alert v-if="friendsError" class="pet-friends-alert" type="warning" :closable="false" :title="`好友列表读取失败：${friendsError}`">
        <el-button size="small" @click="loadFriends()">重试读取好友</el-button>
      </el-alert>
      <p v-if="friendsLoading && !friendsLoaded" role="status">正在读取好友列表…</p>
    <el-empty v-if="!activeQQ" description="选择 QQ 账号后可查看好友列表。" :image-size="64" />
    <el-empty v-else-if="friendsLoaded && !friends.length" description="还没收到好友数据，点「刷新好友列表」再看看。" :image-size="64" />
    <el-empty v-else-if="friendsLoaded && !petFriends.length" description="这份名单里还没有养宠物的好友。" :image-size="64" />
      <div v-if="visibleFriends.length" class="pet-friends-grid">
        <div v-for="friend in visibleFriends" :key="friend.friend_qq" class="pet-friend-item">
          <div class="pet-friend-header">
            <img class="pet-friend-avatar" :src="qqAvatarUrl(friend.friend_qq)" :alt="`${friend.nickname || friend.friend_qq} 的 QQ 头像`" loading="lazy">
            <div class="pet-friend-info">
              <strong class="pet-friend-nickname">{{ friend.nickname || '未设置昵称' }}</strong>
              <span class="pet-friend-qq">QQ {{ friend.friend_qq }}</span>
            </div>
            <span class="pet-friend-status" :class="{ 'is-bound': friend.pet_id }">{{ friend.pet_id ? '已绑定' : '待绑定' }}</span>
          </div>
          <div class="pet-friend-meta">
            <div class="pet-friend-meta-row">
              <span>Pet ID</span>
              <strong :class="{ 'is-empty': !friend.pet_id }">{{ friend.pet_id || '尚未设置' }}</strong>
            </div>
            <div class="pet-friend-meta-row">
              <span>数据更新</span>
              <strong>{{ formatTime(friend.updated_at) }}</strong>
            </div>
          </div>
          <div class="pet-friend-actions">
            <el-button v-if="friend.pet_id" type="primary" size="small" @click="openProfile(friend)">查看宠物详情</el-button>
            <el-button v-else type="primary" plain size="small" @click="openBinding(friend)">设置 Pet ID</el-button>
            <el-button size="small" :loading="pokingQQ === friend.friend_qq" :disabled="Boolean(pokingQQ)" @click="pokeFriend(friend)">踩一踩</el-button>
            <el-button size="small" :loading="feedingQQ === friend.friend_qq" :disabled="Boolean(feedingQQ)" @click="openFeed(friend)">喂食</el-button>
            <el-button size="small" :disabled="Boolean(careQQ)" @click="runFriendCare(friend, 'poke')">戳一戳</el-button>
            <el-button v-if="friend.pet_id" size="small" :disabled="Boolean(careQQ)" @click="openBath(friend)">洗护</el-button>
            <el-button v-if="friend.pet_id" size="small" :disabled="Boolean(careQQ)" @click="runFriendCare(friend, 'visit')">访问</el-button>
          </div>
        </div>
      </div>
      <div v-if="petFriends.length > pageSize" class="pet-pk-pagination">
        <span>共 {{ petFriends.length }} 位宠物好友</span>
        <el-pagination v-model:current-page="page" :page-size="pageSize" :total="petFriends.length" :pager-count="5" layout="prev, pager, next" />
      </div>
    </template>
  </el-card>

  <el-dialog v-model="feedVisible" title="给好友宠物喂食" width="min(460px, calc(100vw - 24px))">
    <p class="pet-friend-dialog-tip">为 {{ feedingFriend?.nickname || feedingFriend?.friend_qq }} 的宠物喂食{{ feedingFriend?.pet_id ? '（Pet ID: ' + feedingFriend.pet_id + '）' : '' }}。</p>
    <div style="margin-bottom:14px">
      <label style="display:block;margin-bottom:6px;font-size:13px;color:#606266">食物类型</label>
      <el-select v-model="feedType" placeholder="默认（框架自动选择）" clearable style="width:100%">
        <el-option label="默认" :value="undefined" />
        <el-option label="类型 1001" :value="1001" />
        <el-option label="类型 9990032" :value="9990032" />
        <el-option label="类型 9990033" :value="9990033" />
        <el-option label="类型 9990034" :value="9990034" />
      </el-select>
    </div>
    <div style="margin-bottom:6px">
      <label style="display:block;margin-bottom:6px;font-size:13px;color:#606266">食物 ID（可选）</label>
      <el-input v-model="feedFoodID" placeholder="留空则使用框架默认食物" clearable />
    </div>
    <template #footer><el-button @click="feedVisible = false">取消</el-button><el-button type="primary" :loading="feeding" @click="feedFriend">确认喂食</el-button></template>
  </el-dialog>

  <el-dialog v-model="bathVisible" title="给好友宠物洗护" width="min(460px, calc(100vw - 24px))">
    <p class="pet-friend-dialog-tip">{{ bathFriend?.nickname || bathFriend?.friend_qq }}</p>
    <el-select v-model="bathItemID" :loading="bathLoading" placeholder="选择洗护用品" style="width:100%">
      <el-option v-for="item in bathItems" :key="item.id" :label="item.name" :value="item.id" />
    </el-select>
    <template #footer>
      <el-button @click="bathVisible = false">取消</el-button>
      <el-button type="primary" :loading="Boolean(careQQ)" :disabled="!bathFriend || !bathItemID" @click="bathFriend && runFriendCare(bathFriend, 'bathe')">确认洗护</el-button>
    </template>
  </el-dialog>

  <el-dialog v-model="bindingVisible" title="设置好友 Pet ID" width="min(460px, calc(100vw - 24px))">
    <p class="pet-friend-dialog-tip">为 {{ bindingFriend?.nickname || bindingFriend?.friend_qq }} 设置 Pet ID。系统会实时校验 Pet ID 是否属于该好友。</p>
    <el-input v-model="petID" placeholder="请输入 Pet ID" clearable @keyup.enter="bindFriend" />
    <template #footer><el-button @click="bindingVisible = false">取消</el-button><el-button type="primary" :loading="binding" :disabled="!petID.trim()" @click="bindFriend">校验并绑定</el-button></template>
  </el-dialog>

  <el-dialog v-model="profileVisible" title="好友宠物详情" width="min(620px, calc(100vw - 24px))">
    <div v-loading="profileLoading" class="pet-friend-profile">
      <div class="pet-friend-profile-owner"><img v-if="profileFriend" class="pet-friend-avatar" :src="qqAvatarUrl(profileFriend.friend_qq)" alt="好友头像"><div><strong>{{ profileFriend?.nickname || profileFriend?.friend_qq }}</strong><span>账号：{{ profileValue(profile?.friend_uin) }}</span><span>Pet ID：{{ profileValue(profile?.pet_id) }}</span></div></div>
      <el-descriptions v-if="profile" :column="2" border>
        <el-descriptions-item label="数据来源">{{ profileValue(profile.source) }}</el-descriptions-item>
        <el-descriptions-item label="部分数据">{{ profile.partial ? '是' : '否' }}</el-descriptions-item>
        <el-descriptions-item label="清洁值">{{ profileValue(profile.vitals?.cleanliness) }}</el-descriptions-item>
        <el-descriptions-item label="饥饿值">{{ profileValue(profile.vitals?.hunger) }}</el-descriptions-item>
        <el-descriptions-item label="心情值">{{ profileValue(profile.vitals?.mood) }}</el-descriptions-item>
        <el-descriptions-item label="综合状态">{{ profileValue(profile.vitals?.total) }}</el-descriptions-item>
      </el-descriptions>
    </div>
  </el-dialog>
</template>

<style scoped>
.pet-friend-actions { flex-wrap: wrap; }
.pet-friend-actions .el-button { min-width: max-content; }
@media (max-width: 360px) {
  .pet-friend-actions .el-button:first-child { flex-basis: 100%; }
}
</style>
