<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'
import { getPetAccounts, getPetPKFriends, getPetPKStatus, settlePetPK, startPetPK, type PetAccount, type PetPKStartResult, type PetPKStatusResult, type PetPKFriend } from '../../../api/pet'

const route = useRoute()
const router = useRouter()
const accounts = ref<PetAccount[]>([])
const activeQQ = ref(String(route.query.qq || ''))
const items = ref<PetPKFriend[]>([])
const cursor = ref('')
const loading = ref(false)
const pkLoading = ref(false)
const settling = ref(false)
const visible = ref(false)
const start = ref<PetPKStartResult | null>(null)
const status = ref<PetPKStatusResult | null>(null)
const settlementMessage = ref('')
const page = ref(1)
const pageSize = 10
let disposed = false
let statusTimer: ReturnType<typeof setTimeout> | undefined
function stopStatusPolling() {
  if (statusTimer) clearTimeout(statusTimer)
  statusTimer = undefined
}
function scheduleStatusPolling() {
  stopStatusPolling()
  if (disposed || !visible.value || settlementMessage.value || status.value?.response_empty) return
  statusTimer = setTimeout(async () => {
    await refreshStatus(true)
    scheduleStatusPolling()
  }, 3000)
}
watch(visible, value => { if (value) scheduleStatusPolling(); else stopStatusPolling() })
onBeforeUnmount(() => { disposed = true; stopStatusPolling() })
const pageItems = computed(() => items.value.slice((page.value - 1) * pageSize, page.value * pageSize))

async function loadOpponents(next = '') {
  if (!activeQQ.value) return
  loading.value = true
  if (!next) {
    items.value = []
    page.value = 1
    cursor.value = ''
  }
  try {
    const { data } = await getPetPKFriends(activeQQ.value, next)
    if (!data) return
    for (const friend of data.friends ?? []) {
      if (friend.pet_id && !items.value.some(item => item.pet_id === friend.pet_id)) {
        items.value.push({ ...friend, power: friend.displayed_pk_power ?? friend.power })
      }
    }
    cursor.value = data.has_more && data.next_cursor !== next ? data.next_cursor ?? '' : ''
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '对手列表加载失败')
  } finally {
    loading.value = false
  }
}

async function load() {
  if (loading.value) return
  loading.value = true
  try {
    accounts.value = (await getPetAccounts()).data || []
    if (!accounts.value.some(account => account.qq_number === activeQQ.value && !account.expired)) {
      activeQQ.value = accounts.value.find(account => !account.expired)?.qq_number || ''
    }
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '账号列表加载失败')
  } finally {
    loading.value = false
  }
  await loadOpponents()
}

function selectQQ(qq: string) {
  if (loading.value || visible.value || pkLoading.value || settling.value) return
  activeQQ.value = qq
  void loadOpponents()
}

async function startPK(item: PetPKFriend) {
  if (pkLoading.value || settling.value || visible.value) return
  pkLoading.value = true
  start.value = null
  status.value = null
  settlementMessage.value = ''
  try {
    start.value = (await startPetPK(activeQQ.value, String(item.user_id), item.pet_id)).data
    if (!start.value?.story_id) throw new Error('发起 PK 未返回任务 ID')
    visible.value = true
    status.value = (await getPetPKStatus(activeQQ.value, start.value.story_id)).data
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : 'PK 请求失败')
  } finally {
    pkLoading.value = false
  }
}

async function refreshStatus(automatic = false) {
  if (!start.value?.story_id || pkLoading.value || settling.value) return
  pkLoading.value = true
  try {
    status.value = (await getPetPKStatus(activeQQ.value, start.value.story_id)).data
  } catch (error) {
    status.value = null
    if (!automatic) ElMessage.error(error instanceof Error ? error.message : 'PK 状态读取失败')
  } finally {
    pkLoading.value = false
  }
}

async function settle() {
  if (!start.value?.story_id || !status.value?.response_empty || settling.value || settlementMessage.value) return
  settling.value = true
  try {
    const result = await settlePetPK(activeQQ.value, start.value.story_id)
    settlementMessage.value = result.message
    stopStatusPolling()
    ElMessage.info(result.message)
  } catch (error) {
    status.value = null
    ElMessage.error(error instanceof Error ? error.message : 'PK 结算结果未知')
  } finally {
    settling.value = false
  }
}

function typeLabel(value: number) {
  if (!value) return '未获取'
  return ({ 1: '智力型', 2: '力量型', 3: '魅力型', 10: '综合型' } as Record<number, string>)[value] || String(value)
}

onMounted(() => void load())
</script>

<template>
  <div class="page-heading">
    <div><h1>手动 PK</h1><p>选择好友的宠物发起 PK。</p></div>
    <div><el-button :disabled="pkLoading || settling" @click="load">刷新</el-button><el-button @click="router.push('/pet')">返回宠物</el-button></div>
  </div>
  <el-card v-loading="loading">
    <div class="pet-account-switcher">
      <button v-for="account in accounts" :key="account.qq_number" type="button" class="pet-account-button" :class="{ 'is-active': activeQQ === account.qq_number }" :disabled="Boolean(account.expired) || pkLoading || settling" @click="selectQQ(account.qq_number)">
        <span class="pet-account-button-name">{{ account.nickname || account.qq_number }}</span>
        <span class="pet-account-button-qq">{{ account.qq_number }}</span>
      </button>
    </div>
    <el-table :data="pageItems" stripe border>
      <el-table-column prop="pet_name" label="宠物名称" width="120" />
      <el-table-column prop="nickname" label="昵称" width="150" />
      <el-table-column prop="user_id" label="用户 ID" width="120" />
      <el-table-column label="宠物类型" width="110"><template #default="{ row }">{{ typeLabel(row.dominant_type) }}</template></el-table-column>
      <el-table-column label="战力" min-width="120"><template #default="{ row }">
        <span :title="row.power_error || ''">{{ row.power_known === false ? '未获取' : row.power }}<small v-if="row.power_error" class="power-error">{{ row.power_error }}</small></span>
      </template></el-table-column>
      <el-table-column label="操作" min-width="140">
        <template #default="{ row }"><el-button type="danger" link :disabled="!row.user_id || !row.pet_id" :loading="pkLoading" @click="startPK(row)">手动 PK</el-button></template>
      </el-table-column>
    </el-table>
    <div class="pet-pk-pagination">
      <span>共 {{ items.length }} 条</span>
      <el-pagination v-model:current-page="page" :page-size="pageSize" :total="items.length" layout="prev, pager, next, jumper" />
      <el-button v-if="cursor" :disabled="loading" @click="loadOpponents(cursor)">加载更多好友</el-button>
    </div>
  </el-card>
  <el-dialog v-model="visible" title="手动 PK" width="520px">
    <el-descriptions v-if="start" :column="1" border>
      <el-descriptions-item label="对手">{{ start.friend_pet_name || start.friend_id }}</el-descriptions-item>
      <el-descriptions-item label="任务 ID">{{ start.story_id }}</el-descriptions-item>
      <el-descriptions-item label="状态">{{ settlementMessage || (status?.response_empty ? '可结算' : status?.status_received ? '进行中' : '待查询') }}</el-descriptions-item>
    </el-descriptions>
    <template #footer>
      <el-button :loading="pkLoading" :disabled="settling" @click="refreshStatus(false)">刷新状态</el-button>
      <el-button type="primary" :loading="settling" :disabled="pkLoading || !status?.response_empty || Boolean(settlementMessage)" @click="settle">结算 PK</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.power-error { display: block; color: var(--el-color-warning); font-size: 12px; overflow-wrap: anywhere; }
</style>
