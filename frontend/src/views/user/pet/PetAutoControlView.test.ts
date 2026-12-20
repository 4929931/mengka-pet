// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { createApp, defineComponent, h, nextTick, type App } from 'vue'
import { createPinia } from 'pinia'
import { ElButton, ElSwitch, ElRadioGroup, ElRadioButton, ElInputNumber } from 'element-plus'
import PetAutoControlView from './PetAutoControlView.vue'

const api = vi.hoisted(() => ({
  getPetBoostInventory: vi.fn().mockResolvedValue({ data: { stock: {}, errors: {} } }),
  getDailyWelfare: vi.fn(), saveWelfareTime: vi.fn(), saveDailyWelfare: vi.fn(), claimDailyWelfare: vi.fn(),
  getAutoPKConfig: vi.fn(), getAutoPKLogs: vi.fn(), getAutoPKState: vi.fn(),
  saveAutoPKOpponent: vi.fn(),
  getPetAccounts: vi.fn(), getPetActivityOptions: vi.fn(), getPetActivityOverview: vi.fn(), getPetActivityStatus: vi.fn(), getPetFriends: vi.fn(),
  getPetAutoControlConfig: vi.fn(), getPetAutoControlInventory: vi.fn(), getPetAutoControlLogs: vi.fn(), getPetAutoControlState: vi.fn(),
  savePetAutoControlConfig: vi.fn(), savePetAutoControlSwitch: vi.fn(), saveAutoPKRecallConfig: vi.fn(), startAutoPK: vi.fn(), stopAutoPK: vi.fn(),
}))
const messages = vi.hoisted(() => ({ error: vi.fn(), success: vi.fn(), warning: vi.fn() }))
vi.mock('../../../api/pet', () => api)
vi.mock('vue-router', () => ({
  useRoute: () => ({ query: { qq: '10001' } }),
  useRouter: () => ({ replace: async () => {}, push: async () => {} }),
  onBeforeRouteLeave: vi.fn(),
}))
vi.mock('element-plus', async (importOriginal) => ({
  ...await importOriginal<typeof import('element-plus')>(),
  ElMessage: messages,
}))

let app: App | undefined
let host: HTMLDivElement
const wrap = (data: unknown) => ({ code: 0, message: 'ok', data })
const plan = [{ id: 'draft-work', activity: 'work', control_mode: 'count', count: 1 }]
const main = () => host.querySelector<HTMLInputElement>('[aria-label="主活动"]')!
const clickMain = () => main().closest<HTMLElement>('.el-switch')!.click()
const touch = () => host.querySelector<HTMLInputElement>('[aria-label="摸火花好友"]')!
async function flush() {
  for (let i = 0; i < 10; i++) { await Promise.resolve(); await nextTick() }
}
function mount(useRealButtons = false, useRealNumbers = false) {
  app = createApp(PetAutoControlView)
  app.use(createPinia())
  const box = defineComponent({ setup(_, { slots }) { return () => h('div', slots.default?.()) } })
  for (const name of ['ElCard', 'ElForm', 'ElFormItem', 'ElProgress', 'ElPagination', 'ElIcon', 'ElTag', 'ElAlert', 'ElEmpty', 'ElTooltip',
    'ElDialog', 'ElInput', 'ElSelect', 'ElOption', 'ElInputNumber', 'ElSlider',
    'ElCheckbox', 'ElCheckboxGroup', 'ElPopover', 'ElTable', 'ElTableColumn', 'ElCollapseTransition']) {
    if (name !== 'ElInputNumber' || !useRealNumbers) app.component(name, box)
  }
  app.component('ElSwitch', ElSwitch)
  app.component('ElButton', useRealButtons ? ElButton : box)
  app.component('ElRadioGroup', ElRadioGroup)
  app.component('ElRadioButton', ElRadioButton)
  if (useRealNumbers) app.component('ElInputNumber', ElInputNumber)
  app.directive('loading', {})
  app.mount(host)
}

beforeEach(() => {
  vi.clearAllMocks()
  host = document.createElement('div')
  document.body.appendChild(host)
  api.getPetAccounts.mockResolvedValue(wrap([{ qq_number: '10001' }, { qq_number: '10002' }]))
  api.getPetAutoControlConfig.mockResolvedValue(wrap({ enabled: true, plan }))
  api.getDailyWelfare.mockResolvedValue(wrap({ date: '2026-12-17', items: [] }))
  for (const call of [api.getAutoPKConfig, api.getAutoPKState, api.getPetActivityOptions, api.getPetActivityOverview,
    api.getPetActivityStatus, api.getPetAutoControlInventory, api.getPetAutoControlState]) call.mockResolvedValue(wrap({}))
  for (const call of [api.getPetAutoControlLogs, api.getAutoPKLogs, api.getPetFriends]) call.mockResolvedValue(wrap([]))
})
afterEach(() => { app?.unmount(); app = undefined; host.remove(); vi.useRealTimers() })

it('automatically saves an edited care cooldown for the selected account', async () => {
  vi.useFakeTimers()
  api.getPetAutoControlConfig.mockResolvedValue(wrap({ enabled: true, plan, care_cooldown_seconds: 60 }))
  api.savePetAutoControlConfig.mockImplementation(async (_qq, config) => wrap(config))
  mount(false, true)
  await flush()
  host.querySelectorAll<HTMLButtonElement>('.auto-module-tab')[1]!.click()
  await flush()
  const input = host.querySelector<HTMLInputElement>('input[aria-label="自动养护冷却秒数"]')!
  expect(input.value).toBe('60')
  input.value = '15'
  input.dispatchEvent(new Event('input', { bubbles: true }))
  input.dispatchEvent(new Event('change', { bubbles: true }))
  await flush()
  await vi.advanceTimersByTimeAsync(600)
  await flush()
  expect(api.savePetAutoControlConfig).toHaveBeenCalledWith('10001', expect.objectContaining({ care_cooldown_seconds: 15 }))
  expect(input.value).toBe('15')
})

it('shows upstream failure details in friend interaction records', async () => {
  api.getPetAutoControlLogs.mockResolvedValue(wrap([
    { id: 1, action: 'coin_bag_self', success: false, message: '福袋查询失败',
      details: '当前 QQ 等级为 42 级，此 API 至少需要 64 级', created_at: '2026-12-19T15:00:00+08:00' },
  ]))
  mount()
  await flush()
  host.querySelectorAll<HTMLButtonElement>('.auto-module-tab')[2]!.click()
  await flush()
  expect(host.textContent).toContain('福袋查询失败：当前 QQ 等级为 42 级，此 API 至少需要 64 级')
})

it('shows removed API and already visited failure reasons', async () => {
  api.getPetAutoControlLogs.mockResolvedValue(wrap([
    { id: 2, action: 'poke', success: false, message: '自动踩一踩失败',
      details: '该 API 已移除，暂不支持调用', created_at: '2026-12-19T17:03:06+08:00' },
    { id: 3, action: 'poke', success: false, message: '自动踩一踩失败',
      details: '今日已踩过该好友', created_at: '2026-12-19T17:03:07+08:00' },
  ]))
  mount()
  await flush()
  host.querySelectorAll<HTMLButtonElement>('.auto-module-tab')[2]!.click()
  await flush()
  expect(host.textContent).toContain('自动踩一踩失败：该 API 已移除，暂不支持调用')
  expect(host.textContent).toContain('自动踩一踩失败：今日已踩过该好友')
})

it('shows five dashboard tabs and opens the selected functional group', async () => {
  mount()
  await flush()
  const tabs = [...host.querySelectorAll<HTMLButtonElement>('.auto-module-tab')]
  expect(tabs.map(tab => tab.textContent)).toEqual([
    expect.stringContaining('每日计划'), expect.stringContaining('宠物照顾'),
    expect.stringContaining('好友互动'), expect.stringContaining('自动 PK/召回'), expect.stringContaining('每日福利'),
  ])
  tabs[2]!.click()
  await flush()
  expect(host.querySelector('.auto-module-panel')?.getAttribute('aria-label')).toBe('好友互动')
  expect(tabs[2]!.classList.contains('is-active')).toBe(true)
})

it('saves global hiring without submitting unfinished daily plans', async () => {
  api.savePetAutoControlSwitch.mockResolvedValue(wrap({ enabled: true, auto_hire_enabled: true, plan }))
  mount()
  await flush()
  host.querySelectorAll<HTMLButtonElement>('.auto-module-tab')[2]!.click()
  await flush()
  host.querySelector<HTMLInputElement>('[aria-label="自动雇佣"]')!.closest<HTMLElement>('.el-switch')!.click()
  await flush()
  expect(api.savePetAutoControlSwitch).toHaveBeenCalledExactlyOnceWith('10001', 'auto_hire_enabled', true)
  expect(api.savePetAutoControlConfig).not.toHaveBeenCalled()
})

it('persists PK opponent strategy independently of daily plans', async () => {
  api.getAutoPKConfig.mockResolvedValue(wrap({ opponent_mode: 'safe', opponent_qq: '' }))
  api.saveAutoPKOpponent.mockResolvedValue(wrap({ opponent_mode: 'weaker', opponent_qq: '' }))
  mount(true)
  await flush()
  host.querySelectorAll<HTMLButtonElement>('.auto-module-tab')[3]!.click()
  await flush()
  host.querySelector<HTMLInputElement>('input[type="radio"][value="weaker"]')!.click()
  await flush()
  const save = [...host.querySelectorAll<HTMLButtonElement>('button')].find(button => button.textContent?.includes('保存对手设置'))!
  save.click()
  await flush()
  expect(api.saveAutoPKOpponent).toHaveBeenCalledExactlyOnceWith('10001', 'weaker', '')
  expect(api.savePetAutoControlConfig).not.toHaveBeenCalled()
  expect(messages.success).toHaveBeenCalled()
})

it('loads saved switches without waiting for framework account status', async () => {
  api.getPetAccounts.mockImplementationOnce((options?: { cached?: boolean }) => options?.cached
    ? Promise.resolve(wrap([{ qq_number: '10001', nickname: '本地昵称' }]))
    : new Promise(() => {}))
  mount()
  await flush()
  expect(api.getPetAccounts).toHaveBeenCalledExactlyOnceWith({ cached: true })
  expect(api.getPetAutoControlConfig).toHaveBeenCalledExactlyOnceWith('10001')
  expect(main().checked).toBe(true)
  expect(host.textContent).toContain('本地昵称')
})

it('saves off immediately for the displayed account despite an incomplete work plan', async () => {
  let verify!: (value: unknown) => void
  api.savePetAutoControlSwitch.mockReturnValue(new Promise(resolve => { verify = resolve }))
  mount()
  await flush()
  expect(main().checked).toBe(true)
  clickMain()
  await flush()
  expect(api.savePetAutoControlSwitch).toHaveBeenCalledExactlyOnceWith('10001', 'enabled', false)
  expect(api.savePetAutoControlConfig).not.toHaveBeenCalled()
  expect(main().checked).toBe(true)
  expect(host.querySelectorAll<HTMLButtonElement>('.pet-account-button')[1]!.disabled).toBe(true)
  verify(wrap({ enabled: false }))
  await flush()
  expect(main().checked).toBe(false)
})

it('reads back server state instead of retrying an unconfirmed switch update', async () => {
  api.savePetAutoControlSwitch.mockRejectedValue(new Error('connection lost'))
  mount()
  await flush()
  api.getPetAutoControlConfig.mockResolvedValueOnce(wrap({ enabled: false }))
  clickMain()
  await flush()
  expect(api.savePetAutoControlSwitch).toHaveBeenCalledTimes(1)
  expect(api.getPetAutoControlConfig).toHaveBeenCalledTimes(2)
  expect(main().checked).toBe(false)
  expect(messages.error).not.toHaveBeenCalled()
})

it('warns before a browser refresh only while a switch write is unconfirmed', async () => {
  let finish!: (value: unknown) => void
  api.getPetAutoControlConfig.mockResolvedValueOnce(wrap({ enabled: false }))
  api.savePetAutoControlSwitch.mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
  const canLeave = () => window.dispatchEvent(new Event('beforeunload', { cancelable: true }))
  mount()
  await flush()
  expect(canLeave()).toBe(true)
  clickMain()
  expect(canLeave()).toBe(false)
  expect(main().checked).toBe(false)
  finish(wrap({ enabled: true }))
  await flush()
  expect(main().checked).toBe(true)
  expect(canLeave()).toBe(true)
})

it('shows saved 摸火花好友 when returning after PK logs fail and other logs are still pending', async () => {
  let stored = false
  api.getPetAutoControlConfig.mockImplementation(async () => wrap({ enabled: true, auto_touch_friend_enabled: stored }))
  api.savePetAutoControlSwitch.mockImplementation(async (_qq, _field, enabled: boolean) => {
    stored = enabled
    return wrap({ enabled: stored })
  })
  mount(); await flush()
  touch().closest<HTMLElement>('.el-switch')!.click()
  await flush()
  expect(touch().checked).toBe(true)
  expect(api.savePetAutoControlSwitch).toHaveBeenCalledExactlyOnceWith('10001', 'auto_touch_friend_enabled', true)
  app?.unmount()
  api.getAutoPKLogs.mockRejectedValue(new Error('logs unavailable'))
  api.getPetAutoControlLogs.mockReturnValueOnce(new Promise(() => {}))
  mount(); await flush()
  host.querySelectorAll<HTMLButtonElement>('.auto-module-tab')[3]!.click()
  await flush()
  expect(host.querySelector('.auto-module-logs')?.textContent).toContain('读取失败')
  host.querySelectorAll<HTMLButtonElement>('.auto-module-tab')[2]!.click()
  await flush()
  expect(touch().checked).toBe(true)
  expect(touch().disabled).toBe(false)
  expect(api.savePetAutoControlSwitch).toHaveBeenCalledTimes(1)
})

it('does not show disabled defaults when config cannot be read', async () => {
  api.getPetAutoControlConfig.mockRejectedValueOnce(new Error('configuration unavailable'))
  api.getAutoPKConfig.mockResolvedValueOnce(wrap({ enabled: true }))
  mount(); await flush()
  expect(main()).toBeNull()
  expect(touch()).toBeNull()
  expect(host.textContent).toContain('未能读取开关状态')
  expect(host.querySelector<HTMLInputElement>('[aria-label="自动 PK"]')?.checked).toBe(true)
  expect(api.savePetAutoControlSwitch).not.toHaveBeenCalled()
})

it('ignores an old account configuration that arrives after switching accounts', async () => {
  let resolveEarlier!: (value: unknown) => void
  api.getPetAutoControlConfig.mockReturnValueOnce(new Promise(resolve => { resolveEarlier = resolve }))
  api.getPetAutoControlConfig.mockResolvedValueOnce(wrap({ enabled: false, auto_touch_friend_enabled: false }))
  mount(); await flush()
  host.querySelectorAll<HTMLButtonElement>('.pet-account-button')[1]!.click()
  await flush()
  expect(main().checked).toBe(false)
  resolveEarlier(wrap({ enabled: true, auto_touch_friend_enabled: true }))
  await flush()
  expect(main().checked).toBe(false)
  expect(touch().checked).toBe(false)
})

it('saves an edited start minute with the existing work policy and career intact', async () => {
  const policy = JSON.stringify({ v: 1, mode: 'pool', allow: ['10002'], deny: [], friend: '' })
  const work = {
    ...plan[0], id: 'work~s0450', work_hire_mode: 'specified', work_hire_friend_qq: policy,
    work_career_type: 3, work_option: '工作', work_sub_event_type: 42,
  }
  api.getPetAutoControlConfig.mockResolvedValueOnce(wrap({ enabled: true, plan: [work] }))
  api.savePetAutoControlConfig.mockImplementationOnce(async (_, config) => wrap(config))
  mount()
  await flush()
  const time = host.querySelector<HTMLInputElement>('.plan-start-time')!
  expect(time.value).toBe('07:30')
  time.value = '13:29'
  time.dispatchEvent(new Event('change'))
  await flush()
  expect(api.savePetAutoControlConfig).not.toHaveBeenCalled()
  host.querySelector<HTMLElement>('.auto-save-row > :last-child')!.click()
  await flush()
  expect(api.savePetAutoControlConfig).toHaveBeenCalledExactlyOnceWith('10001',
    expect.objectContaining({ plan: [expect.objectContaining({ ...work, id: 'work~s0809' })] }))
  expect(messages.success).toHaveBeenCalledWith('每日计划已保存')
})

const welfare = {
  date: '2026-12-17',
  items: [
    ['daily_share', '每日分享金币'], ['work_ad_gold', '打工广告金币'], ['free_milk', '免费高钙奶'],
    ['ad_milk', '广告高钙奶'], ['daily_cookie', '每日入口饼干'], ['member_reward', '会员奖励'],
  ].map(([key, name]) => ({
    key, name, enabled: false, available: key !== 'member_reward',
    status: key === 'member_reward' ? 'unavailable' : 'idle',
    message: key === 'member_reward' ? '需配置福利服务' : '', last_run_at: '',
  })),
}
const welfareSwitch = (label: string) => host.querySelector<HTMLInputElement>(`[aria-label="${label}"]`)!

it('refreshes running daily reward cards from saved results without claiming again', async () => {
  vi.useFakeTimers()
  const state = (status: string) => ({ ...welfare, items: welfare.items.map(item => item.key === 'daily_cookie'
    ? { ...item, enabled: true, status, message: status === 'running' ? '正在检查福利' : '每日入口饼干今日已领取' } : item) })
  api.getDailyWelfare.mockResolvedValue(wrap(state('running')))
  mount(true)
  await flush()
  host.querySelectorAll<HTMLButtonElement>('.auto-module-tab')[4]!.click()
  await flush()
  const card = () => [...host.querySelectorAll('.welfare-card')].find(item => item.querySelector('strong')?.textContent === '每日入口饼干')!
  expect(card().textContent).toContain('领取中')
  api.getDailyWelfare.mockResolvedValue(wrap(state('claimed')))
  await vi.advanceTimersByTimeAsync(5_000)
  await flush()
  expect(card().textContent).toContain('每日入口饼干今日已领取')
  expect(card().textContent).not.toContain('领取中')
  expect(api.claimDailyWelfare).not.toHaveBeenCalled()
})

it('saves the account clock and batches only enabled unfinished daily rewards', async () => {
  const items = welfare.items.map(item => ({ ...item, enabled: item.key !== 'daily_share',
    status: item.key === 'free_milk' ? 'claimed' : item.key === 'ad_milk' ? 'unknown' : 'pending' }))
  const state = { ...welfare, items, run_time: '08:00' }
  api.getDailyWelfare.mockResolvedValue(wrap(state))
  api.saveWelfareTime.mockResolvedValueOnce(wrap({ ...state, run_time: '09:30' }))
  api.claimDailyWelfare.mockResolvedValueOnce(wrap({ ...state, receipt: { status: 'claimed' } }))
  mount(true)
  await flush()
  host.querySelectorAll<HTMLButtonElement>('.auto-module-tab')[4]!.click()
  await flush()
  const clock = host.querySelector<HTMLInputElement>('.daily-clock input')!
  expect(clock.value).toBe('08:00')
  clock.value = '09:30'
  clock.dispatchEvent(new Event('input'))
  await flush()
  const buttons = host.querySelectorAll<HTMLButtonElement>('.daily-clock button')
  buttons[0]!.click()
  await flush()
  expect(api.saveWelfareTime).toHaveBeenCalledExactlyOnceWith('10001', '09:30')
  buttons[1]!.click()
  await flush()
  expect(api.claimDailyWelfare).toHaveBeenCalledExactlyOnceWith('10001', 'daily_cookie')
})

it('checks the ad milk reward and retains the result when welfare settings refresh', async () => {
  const adMilk = { ...welfare.items.find(item => item.key === 'ad_milk')!, available: false, can_check: true }
  const items = welfare.items.map(item => item.key === adMilk.key ? adMilk : item)
  const claimed = { ...adMilk, status: 'claimed', message: '广告高钙奶（3 杯）今日已领取' }
  api.getDailyWelfare.mockResolvedValue(wrap({ ...welfare, items }))
  api.claimDailyWelfare.mockResolvedValueOnce(wrap({
    ...welfare, items: items.map(item => item.key === adMilk.key ? claimed : item), receipt: claimed,
  }))
  mount(true)
  await flush()
  host.querySelectorAll<HTMLButtonElement>('.auto-module-tab')[4]!.click()
  await flush()

  const card = [...host.querySelectorAll('.welfare-card')].find(item => item.querySelector('strong')?.textContent === adMilk.name)!
  const check = card.querySelector<HTMLButtonElement>('button')!
  expect(check.textContent).toContain('查询领取状态')
  check.click()
  await flush()
  expect(api.claimDailyWelfare).toHaveBeenCalledExactlyOnceWith('10001', 'ad_milk')
  card.closest('.welfare-panel')!.querySelector<HTMLButtonElement>('.welfare-bar button')!.click()
  await flush()
  expect(card.textContent).toContain(claimed.message)
  expect(check.disabled).toBe(false)
})

it('shows all welfare switches and allows changes independently of a draft plan', async () => {
  api.getDailyWelfare.mockResolvedValue(wrap(welfare))
  api.saveDailyWelfare.mockImplementationOnce(async (_, key, enabled) =>
    wrap({ ...welfare, items: welfare.items.map(item => item.key === key ? { ...item, enabled } : item) }))
  mount()
  await flush()
  host.querySelectorAll<HTMLButtonElement>('.auto-module-tab')[4]!.click()
  await flush()
  expect(host.querySelectorAll('.welfare-card')).toHaveLength(6)
  expect(welfareSwitch('会员奖励').disabled).toBe(true)
  expect(host.textContent).toContain('需配置福利服务')
  welfareSwitch('广告高钙奶').closest<HTMLElement>('.el-switch')!.click()
  await flush()
  expect(api.saveDailyWelfare).toHaveBeenCalledExactlyOnceWith('10001', 'ad_milk', true)
  expect(api.savePetAutoControlConfig).not.toHaveBeenCalled()
  expect(welfareSwitch('广告高钙奶').checked).toBe(true)
})

it('refreshes rejected and unconfirmed care entries while PK logs are still loading', async () => {
  api.getAutoPKLogs.mockImplementation(() => new Promise(() => {}))
  api.getPetAutoControlLogs.mockResolvedValueOnce(wrap([])).mockResolvedValueOnce(wrap([
    { id: 1, action: 'feed', option_name: '饼干', success: false, message: '喂食已提交，效果待确认', created_at: '2026-12-17T01:03:00Z' },
    { id: 2, action: 'bathe', option_name: '香皂片', success: false, message: '账号当前部分功能使用受限', created_at: '2026-12-17T01:04:00Z' },
  ]))
  mount()
  await flush()
  host.querySelectorAll<HTMLButtonElement>('.auto-module-tab')[3]!.click()
  await flush()
  expect(api.getAutoPKLogs).toHaveBeenCalledTimes(1)
  host.querySelectorAll<HTMLButtonElement>('.auto-module-tab')[1]!.click()
  await flush()
  const records = host.querySelector('.auto-module-logs')!
  expect(records.querySelectorAll('.auto-log-item')).toHaveLength(0)
  const refresh = [...records.querySelectorAll<HTMLElement>('.auto-section-title div')].find(element => element.textContent === '刷新记录')!
  refresh.click()
  await flush()
  expect(records.querySelectorAll('.auto-log-item')).toHaveLength(2)
  expect(records.textContent).toContain('喂食已提交，效果待确认')
  expect(records.textContent).toContain('账号当前部分功能使用受限')
})

it('separates reward logs from the activity plan and shows unconfirmed results', async () => {
  api.getPetAutoControlLogs.mockResolvedValueOnce(wrap([
    { id: 1, action: 'daily_share', success: true, message: '已领取分享奖励', created_at: '2026-12-17T01:03:00Z' },
    { id: 2, action: 'ad_milk', success: false, message: '领取结果未知', created_at: '2026-12-17T01:04:00Z' },
    { id: 3, action: 'start', success: true, activity: 'work', message: '打工已开始', created_at: '2026-12-17T01:05:00Z' },
  ]))
  mount()
  await flush()
  const records = () => host.querySelector('.auto-module-logs')?.textContent
  expect(records()).toContain('打工已开始')
  expect(records()).not.toContain('已领取分享奖励')
  host.querySelectorAll<HTMLButtonElement>('.auto-module-tab')[4]!.click()
  await flush()
  expect(records()).toContain('已领取分享奖励')
  expect(records()).toContain('待确认')
  expect(records()).toContain('领取结果未知')
  expect(records()).not.toContain('打工已开始')
})

it('can disable an unavailable reward and reads back after a failed response', async () => {
  const previouslyEnabled = { ...welfare, items: welfare.items.map(item => ({ ...item, enabled: !item.available })) }
  api.getDailyWelfare.mockResolvedValue(wrap(previouslyEnabled))
  api.saveDailyWelfare.mockRejectedValueOnce(new Error('lost connection'))
  mount()
  await flush()
  host.querySelectorAll<HTMLButtonElement>('.auto-module-tab')[4]!.click()
  await flush()
  api.getDailyWelfare.mockResolvedValue(wrap(welfare))
  expect(welfareSwitch('会员奖励').disabled).toBe(false)
  welfareSwitch('会员奖励').closest<HTMLElement>('.el-switch')!.click()
  await flush()
  expect(api.saveDailyWelfare).toHaveBeenCalledExactlyOnceWith('10001', 'member_reward', false)
  expect(welfareSwitch('会员奖励').checked).toBe(false)
  expect(welfareSwitch('会员奖励').disabled).toBe(true)
  expect(messages.error).not.toHaveBeenCalled()
})

it('keeps successes and failures in the correct execution history', async () => {
  const groups = [
    ['settle', 'start', 'study_milk', 'study_yogurt', 'work_coffee', 'work_tea', 'encourage', 'new_action'],
    ['native_friend_care', 'native_care', 'feed', 'bathe', 'feed_friend', 'bathe_friend', 'bath_catalog', 'buy_food'],
    ['hire', 'hire_feed', 'coin_bag_self_share', 'coin_bag_friend_share', 'coin_bag_self', 'coin_bag_friend', 'touch_friend', 'poke'],
    ['start', 'settle', 'hire_recall', 'guard', 'skip', 'care_feed', 'start_scheduler', 'hire_detected'],
    ['daily_share', 'free_milk', 'ad_milk', 'member_reward', 'daily_cookie', 'work_ad_gold', 'christmas_checkin', 'christmas_share', 'config'],
  ]
  const rows = groups.map((actions, group) => actions.map((action, id) => ({
    id: group * 10 + id, action, message: 'event-' + group + '-' + id, success: id % 2 === 1,
    details: action === 'config' ? 'auto_daily_share_enabled' : 'private-details', created_at: '2026-12-17T01:05:00Z',
  })))
  api.getPetAutoControlLogs.mockResolvedValueOnce(wrap(rows.filter((_, i) => i !== 3).flat()))
  api.getAutoPKLogs.mockResolvedValueOnce(wrap(rows[3]))
  mount()
  await flush()
  const tabs = host.querySelectorAll<HTMLButtonElement>('.auto-module-tab')
  for (const [index, expected] of rows.entries()) {
    tabs[index]!.click()
    await flush()
    const records = host.querySelector('.auto-module-logs')!
    expect(records.textContent).not.toContain('private-details')
    expect(records.textContent).toContain('未完成')
    const visible = index === 0 ? [...expected, ...rows[4]!.filter(row => row.action === 'work_ad_gold')] : expected
    expect([...records.querySelectorAll('.auto-log-item p')].map(p => p.textContent)).toEqual(visible.map(row => row.message))
  }
})

it('retains history on read errors and clears the warning after retry', async () => {
  const row = { id: 1, action: 'start', success: true, message: '原记录', created_at: '2026-12-17T01:05:00Z' }
  api.getPetAutoControlLogs.mockResolvedValueOnce(wrap([row])).mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValueOnce(wrap([{ ...row, message: '更新后' }]))
  mount()
  await flush()
  const records = host.querySelector('.auto-module-logs')!
  const refresh = [...records.querySelectorAll<HTMLElement>('.auto-section-title div')].find(el => el.textContent === '刷新记录')!
  refresh.click()
  await flush()
  expect(records.textContent).toContain('读取失败')
  expect(records.textContent).toContain('原记录')
  refresh.click()
  await flush()
  expect(records.textContent).not.toContain('读取失败')
  expect(records.textContent).toContain('更新后')
})

it('pages through older records, filters failures and resets on tab change', async () => {
  const row = { action: 'feed', success: true, message: '照顾', created_at: '2026-12-17T01:05:00Z' }
  api.getPetAutoControlLogs.mockResolvedValueOnce(wrap(Array.from({ length: 100 }, (_, i) => ({ ...row, id: 200 - i }))))
    .mockResolvedValueOnce(wrap([{ ...row, id: 100, action: 'daily_share', message: '旧分享' },
      { ...row, id: 99, action: 'daily_cookie', success: false, message: '旧异常' }]))
  mount(true)
  await flush()
  const tabs = host.querySelectorAll<HTMLButtonElement>('.auto-module-tab')
  tabs[4]!.click()
  await flush()
  const panel = host.querySelector('.auto-module-logs')!
  const click = (text: string) => [...panel.querySelectorAll('button')].find(button => button.textContent?.trim() === text)!.click()
  click('更早记录')
  await flush()
  expect(api.getPetAutoControlLogs).toHaveBeenLastCalledWith('10001', 100, 101)
  expect(panel.textContent).toContain('旧分享')
  panel.querySelector<HTMLInputElement>('input[type=checkbox]')!.click()
  await flush()
  expect(panel.textContent).not.toContain('旧分享')
  expect(panel.textContent).toContain('旧异常')
  tabs[1]!.click()
  await flush()
  expect(panel.textContent).not.toContain('旧异常')
  expect(panel.querySelectorAll('.auto-log-item')).toHaveLength(100)
})

it('loads PK on demand and refreshes visible statistics only', async () => {
  api.getAutoPKState.mockResolvedValueOnce(wrap({ today_starts: 2 })).mockResolvedValueOnce(wrap({ today_starts: 3 }))
  mount()
  await flush()
  expect(api.getAutoPKLogs).not.toHaveBeenCalled()
  host.querySelectorAll<HTMLButtonElement>('.auto-module-tab')[3]!.click()
  await flush()
  expect(host.querySelector('.pk-today strong')?.textContent).toBe('2')
  const visibility = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
  try {
    document.dispatchEvent(new Event('visibilitychange'))
    await flush()
    expect(api.getAutoPKLogs).toHaveBeenCalledTimes(1)
    visibility.mockReturnValue(false)
    document.dispatchEvent(new Event('visibilitychange'))
    await flush()
    expect(host.querySelector('.pk-today strong')?.textContent).toBe('3')
  } finally { visibility.mockRestore() }
})
