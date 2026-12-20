import { expect, it } from 'vitest'
import { decodeSelection, encodeSelection, eligibleFriends, loadHireSelection, type HirePolicy } from './hirePolicy'
import type { PetAutoControlConfig, PetAutoControlPlanItem } from '../../../api/pet'

it('preserves Drae hire policy v1, including exclusions and empty pools', () => {
  const base: HirePolicy = { mode: 'pool', allow: [], deny: [], friend: '' }
  for (const policy of [
    base, { ...base, allow: ['10002', '10003'], deny: ['10003'] },
    { ...base, mode: 'random' as const, deny: ['10003'] },
    { ...base, mode: 'specified' as const, friend: '10003', deny: ['10003'] },
  ]) {
    const selection = encodeSelection(policy)
    expect(selection.mode).toBe('specified')
    expect(decodeSelection(selection.mode, selection.friendQQ)).toEqual({ policy, error: '' })
  }
  expect(encodeSelection({ ...base, mode: 'specified', friend: '10003' })).toEqual({ mode: 'specified', friendQQ: '10003' })
  expect(encodeSelection({ ...base, mode: 'random' })).toEqual({ mode: 'random', friendQQ: '' })
})

it('rejects unreadable restrictions without enabling unrestricted random hiring', () => {
  for (const raw of ['{', '{"v":2,"mode":"random"}', '{"v":1,"mode":"random","deny":["broken"]}']) {
    expect(decodeSelection('specified', raw).error).toBeTruthy()
    expect(decodeSelection('specified', raw).policy.mode).toBe('pool')
  }
})

it('uses legacy account hiring only for work items without a per-item setting', () => {
  const config = { auto_hire_enabled: true, auto_hire_whitelist: ['10002'] } as PetAutoControlConfig
  const item = { activity: 'work' } as PetAutoControlPlanItem
  const migrated = loadHireSelection(item, config)
  expect(decodeSelection(migrated.mode, migrated.friendQQ).policy).toMatchObject({ mode: 'pool', allow: ['10002'] })
  expect(loadHireSelection({ ...item, work_hire_mode: 'none' }, config).mode).toBe('none')
  expect(loadHireSelection({ ...item, activity: 'school' }, config).mode).toBe('none')
})

it('filters duplicates, self, official accounts and unbound pets', () => {
  const friends = ['10001', '10002', '10002', '285412', '10003'].map(friend_qq => ({
    friend_qq, nickname: '好友', pet_id: friend_qq === '10003' ? '' : 'pet', has_pet: true,
  }))
  expect(eligibleFriends(friends, '10001').map(friend => friend.friend_qq)).toEqual(['10002'])
})
