<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { getPetFriends, type PetFriend, type WorkHireMode } from '../../../api/pet'
import { decodeSelection, encodeSelection, eligibleFriends, normalizeQQs, type HirePolicy, type HireSelection } from './hirePolicy'

const props = defineProps<{ qq: string; disabled?: boolean }>()
const mode = defineModel<WorkHireMode>('mode', { required: true })
const friendQQ = defineModel<string>('friendQQ', { required: true })
const emit = defineEmits<{ change: [] }>()
const initial = decodeSelection(mode.value, friendQQ.value)
const draft = ref(initial.policy)
const policyError = ref(initial.error)
const friends = ref<PetFriend[]>([])
const loading = ref(false)
const loadError = ref('')
const loadedFor = ref('')
let sequence = 0
let pending: HireSelection | undefined

const eligible = computed(() => eligibleFriends(friends.value, props.qq))
const overlap = computed(() => {
  const denied = new Set(draft.value.deny)
  const allowed = draft.value.mode === 'specified' ? [draft.value.friend] : draft.value.allow
  return allowed.filter(qq => qq && denied.has(qq))
})
const poolCount = computed(() => {
  const denied = new Set(draft.value.deny)
  const allowed = new Set(draft.value.allow)
  return eligible.value.filter(({ friend_qq }) => allowed.has(friend_qq) && !denied.has(friend_qq)).length
})
const fields = computed(() => {
  const fields: { key: 'friend' | 'allow' | 'deny'; label: string; multiple: boolean }[] = []
  if (draft.value.mode === 'specified') fields.push({ key: 'friend', label: '雇佣好友', multiple: false })
  if (draft.value.mode === 'pool') fields.push({ key: 'allow', label: '雇佣好友池', multiple: true })
  if (draft.value.mode !== 'none') fields.push({ key: 'deny', label: '雇佣黑名单', multiple: true })
  return fields
})

// 已选但暂不可用的好友仍可从名单移除，读取好友失败时也保留原配置。
function optionsFor(selected: string | string[]) {
  const options = eligible.value.map(friend => ({
    value: friend.friend_qq,
    label: `${friend.nickname || '好友'} · ${friend.friend_qq}`,
    unavailable: false,
  }))
  const known = new Set(options.map(option => option.value))
  const status = loadedFor.value === props.qq ? '已失效，可移除' : '尚未核验'
  for (const qq of normalizeQQs(Array.isArray(selected) ? selected : [selected])) {
    if (!known.has(qq)) options.push({ value: qq, label: `QQ ${qq}（${status}）`, unavailable: true })
  }
  return options
}

async function loadFriends(force = false) {
  const qq = props.qq
  if (!qq || (!force && (loadedFor.value === qq || loading.value))) return
  const request = ++sequence
  loading.value = true
  loadError.value = ''
  try {
    const { data } = await getPetFriends(qq)
    if (request !== sequence || qq !== props.qq) return
    friends.value = Array.isArray(data) ? data : []
    loadedFor.value = qq
  } catch (error) {
    if (request === sequence) loadError.value = error instanceof Error ? error.message : '好友名单加载失败'
  } finally {
    if (request === sequence) loading.value = false
  }
}

function update(changes: Partial<HirePolicy>) {
  if (props.disabled || (policyError.value && !changes.mode)) return
  policyError.value = ''
  draft.value = { ...draft.value, ...changes }
  pending = encodeSelection(draft.value)
  mode.value = pending.mode
  friendQQ.value = pending.friendQQ
  emit('change')
  if (draft.value.mode !== 'none') void loadFriends()
}

watch([() => props.qq, mode, friendQQ], ([qq, nextMode, nextFriend], [previous]) => {
  if (previous !== qq) {
    sequence++
    friends.value = []
    loading.value = false
    loadError.value = ''
    loadedFor.value = ''
    pending = undefined
  }
  // 两个 model 同一轮更新，保留同一编辑过程里未提交的名单。
  const echo = pending?.mode === nextMode && pending.friendQQ === nextFriend
  pending = undefined
  if (echo) return
  const decoded = decodeSelection(nextMode, nextFriend)
  draft.value = decoded.policy
  policyError.value = decoded.error
  if (draft.value.mode !== 'none' && !decoded.error) void loadFriends()
}, { flush: 'post', immediate: true })
onUnmounted(() => { sequence++ })
</script>

<template>
  <div class="work-hire-selector hire-pool-selector">
    <div class="hire-pool-fields">
      <label class="hire-pool-field">
        <span>打工方式</span>
        <el-select :model-value="draft.mode" :disabled="disabled" aria-label="打工雇佣方式" @update:model-value="update({ mode: $event })">
          <el-option value="none" label="普通打工" />
          <el-option value="random" label="自动雇佣（加成优先）" />
          <el-option value="specified" label="指定雇佣" />
          <el-option value="pool" label="好友池雇佣" />
        </el-select>
      </label>
      <label v-for="field in fields" :key="field.key" class="hire-pool-field" :class="{ 'hire-pool-field-wide': field.multiple }">
        <span>{{ field.label }}<template v-if="field.multiple"> · 已选 {{ draft[field.key].length }} 人</template></span>
        <el-select :model-value="draft[field.key] || undefined" :multiple="field.multiple"
          filterable clearable collapse-tags collapse-tags-tooltip :max-collapse-tags="2"
          :aria-label="field.label" placeholder="搜索 QQ / 昵称" :disabled="disabled || !!policyError" :loading="loading"
          @update:model-value="update({ [field.key]: $event || (field.multiple ? [] : '') })"
          @visible-change="$event && loadFriends()">
          <el-option v-for="option in optionsFor(draft[field.key])" :key="option.value"
            :label="option.label" :value="option.value" :class="{ 'hire-pool-option-unavailable': option.unavailable }" />
        </el-select>
      </label>
      <el-button v-if="fields.length" text :loading="loading" :disabled="disabled || !qq" @click="loadFriends(true)">重新加载名单</el-button>
    </div>
    <div v-if="draft.mode !== 'none'" class="hire-pool-messages">
      <div v-if="policyError" class="hire-pool-message hire-pool-error" role="alert">
        {{ policyError }}
        <el-button text size="small" :disabled="disabled" @click="update({ mode: 'pool', allow: [], deny: [], friend: '' })">重设为好友池</el-button>
      </div>
      <p v-else-if="draft.mode === 'pool' && !draft.allow.length" class="hire-pool-message hire-pool-warning" role="status">好友池为空，将按普通打工执行。</p>
      <p v-else-if="draft.mode === 'specified' && !draft.friend" class="hire-pool-message hire-pool-warning" role="status">请选择要雇佣的好友。</p>
      <p v-else class="hire-pool-message">
        {{ draft.mode === 'pool' ? '从好友池优先选择可雇佣且金币加成最高的好友。' : draft.mode === 'specified' ? '只雇佣指定好友。' : '从雇佣榜优先选择可雇佣且金币加成最高的好友；加成相同时按榜单顺序。' }}
        黑名单中的好友不会被雇佣，即使同时在指定好友或好友池中也会排除。游戏明确拒绝时尝试下一位，全部不可用时普通打工。
      </p>
      <p v-if="overlap.length && draft.mode !== 'random'" class="hire-pool-message hire-pool-warning">{{ overlap.length }} 位好友同时在黑名单中，执行时会排除。</p>
      <p v-if="draft.mode === 'pool' && loadedFor === qq && !loadError" class="hire-pool-message hire-pool-count" role="status">当前有 {{ poolCount }} 位候选好友，打工开始时重新筛选。</p>
      <div v-if="loadError" class="hire-pool-message hire-pool-error" role="alert">
        好友名单加载失败，{{ loadError }}
        <el-button text size="small" :disabled="disabled" @click="loadFriends(true)">重试</el-button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.work-hire-selector.hire-pool-selector {
  display: grid;
  gap: 8px;
  margin: 0 0 16px;
  min-width: 0;
  width: 100%;
}

.hire-pool-fields {
  display: flex;
  align-items: flex-end;
  flex-wrap: wrap;
  gap: 12px 16px;
  min-width: 0;
}

.hire-pool-selector .hire-pool-field {
  display: grid;
  gap: 8px;
  min-width: 0;
  color: var(--el-text-color-secondary, #7d8da2);
  font-size: 12px;
}

.hire-pool-selector .hire-pool-field .el-select {
  width: 185px;
  max-width: 100%;
}

.hire-pool-selector .hire-pool-field-wide .el-select {
  width: 280px;
}

.hire-pool-selector .hire-pool-messages {
  display: grid;
  gap: 5px;
  width: 100%;
  min-width: 0;
}

.hire-pool-message {
  margin: 0;
  font-size: 12px;
  line-height: 1.6;
  color: var(--el-text-color-secondary, #7d8da2);
  overflow-wrap: anywhere;
}

.hire-pool-scope,
.hire-pool-count {
  font-size: 11px;
}

.hire-pool-warning {
  color: var(--el-color-warning-dark-2, #9c6d20);
}

.hire-pool-error {
  color: var(--el-color-danger, #bf4d43);
}

.hire-pool-error .el-button {
  margin-left: 6px;
}

.hire-pool-option-unavailable {
  color: var(--el-text-color-secondary, #7d8da2);
}

@media (max-width: 600px) {
  .hire-pool-fields {
    gap: 10px;
  }

  .hire-pool-selector .hire-pool-field {
    width: 100%;
  }

  .hire-pool-selector .hire-pool-field .el-select {
    width: 100%;
  }
}
</style>
