import type { PetAutoControlConfig, PetAutoControlPlanItem, PetFriend, WorkHireMode } from '../../../api/pet'

export interface HirePolicy {
  mode: WorkHireMode | 'pool'
  allow: string[]
  deny: string[]
  friend: string
}

export interface HireSelection {
  mode: WorkHireMode
  friendQQ: string
}

function normalizeQQ(value: unknown) {
  if (typeof value === 'number' && !Number.isSafeInteger(value)) return ''
  if (typeof value !== 'string' && typeof value !== 'number') return ''
  const qq = String(value).trim()
  return /^[0-9]+$/.test(qq) ? qq : ''
}

export function normalizeQQs(values: unknown) {
  return Array.isArray(values) ? [...new Set(values.map(normalizeQQ).filter(Boolean))] : []
}

function checkedQQs(values: unknown, name: string) {
  if (values === undefined) return []
  if (!Array.isArray(values) || values.some(value => !normalizeQQ(value))) {
    throw new Error(`${name}格式无效，请重新设置`)
  }
  return normalizeQQs(values)
}

export function decodeSelection(mode: WorkHireMode, friendQQ: string): { policy: HirePolicy; error: string } {
  const raw = String(friendQQ ?? '').trim()
  const empty = { allow: [], deny: [], friend: '' }
  try {
    if (mode === 'none' || mode === 'random' || !mode) {
      return { policy: { mode: mode || 'none', ...empty }, error: '' }
    }
    if (mode !== 'specified') throw new Error('未知雇佣方式，请重新选择')
    if (!raw || normalizeQQ(raw)) {
      return { policy: { mode: 'specified', ...empty, friend: raw }, error: '' }
    }
    const data = JSON.parse(raw)
    if (!data || data.v !== 1 || !['random', 'specified', 'pool'].includes(data.mode)) {
      throw new Error('雇佣规则版本或方式无效，请重新设置')
    }
    if (data.friend !== undefined && data.friend !== '' && !normalizeQQ(data.friend)) {
      throw new Error('指定好友 QQ 格式无效，请重新设置')
    }
    return {
      policy: {
        mode: data.mode,
        allow: checkedQQs(data.allow, '好友池'),
        deny: checkedQQs(data.deny, '黑名单'),
        friend: normalizeQQ(data.friend),
      },
      error: '',
    }
  } catch (error) {
    return {
      policy: { mode: 'pool', ...empty },
      error: error instanceof Error && !(error instanceof SyntaxError) ? error.message : '雇佣规则无法读取，请重新设置',
    }
  }
}

// 简单模式沿用单个 QQ。好友池、带黑名单的规则按 Drae v1 格式保存。
export function encodeSelection(policy: HirePolicy): HireSelection {
  const friend = normalizeQQ(policy.friend)
  const deny = normalizeQQs(policy.deny)
  if (policy.mode === 'none') return { mode: 'none', friendQQ: '' }
  if (policy.mode === 'random' && !deny.length) return { mode: 'random', friendQQ: '' }
  if (policy.mode === 'specified' && (!friend || !deny.length)) return { mode: 'specified', friendQQ: friend }
  return {
    mode: 'specified',
    friendQQ: JSON.stringify({
      v: 1,
      mode: policy.mode,
      allow: policy.mode === 'pool' ? normalizeQQs(policy.allow) : [],
      deny,
      friend: policy.mode === 'specified' ? friend : '',
    }),
  }
}

export function loadHireSelection(item: PetAutoControlPlanItem, config: PetAutoControlConfig): HireSelection {
  if (item.activity !== 'work') return { mode: 'none', friendQQ: '' }
  if (item.work_hire_mode) return { mode: item.work_hire_mode, friendQQ: item.work_hire_friend_qq || '' }
  // 兼容原有按账号设置的自动雇佣。保留白名单的限制，空白名单才启用随机。
  if (!config.auto_hire_enabled) return { mode: 'none', friendQQ: '' }
  if (!config.auto_hire_whitelist?.length) return { mode: 'random', friendQQ: '' }
  return encodeSelection({ mode: 'pool', allow: config.auto_hire_whitelist, deny: [], friend: '' })
}

export function eligibleFriends(friends: PetFriend[], ownerQQ: string) {
  const seen = new Set<string>()
  return friends.flatMap(friend => {
    const qq = normalizeQQ(friend?.friend_qq)
    if (!qq || seen.has(qq) || qq === ownerQQ || qq.startsWith('2854') || !String(friend?.pet_id ?? '').trim()) return []
    seen.add(qq)
    return [{ ...friend, friend_qq: qq }]
  })
}
