// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp, defineComponent, h, nextTick, type App } from 'vue'
import PetFriendsView from './PetFriendsView.vue'

const api = vi.hoisted(() => ({
  getPetAccounts: vi.fn(), getPetFriends: vi.fn(), getPetFriendRefreshState: vi.fn(),
  getPetFriendLibrary: vi.fn(), refreshPetFriends: vi.fn(), filterPetFriends: vi.fn(),
  bindPetFriendID: vi.fn(), feedPetFriend: vi.fn(), getPetFriendProfile: vi.fn(), pokePetFriend: vi.fn(),
}))
vi.mock('../../../api/pet', () => api)
vi.mock('vue-router', () => ({ useRoute: () => ({ query: {} }) }))
vi.mock('element-plus', () => ({ ElMessage: { error: vi.fn(), success: vi.fn(), info: vi.fn() } }))

let app: App | undefined
let host: HTMLDivElement
const wrap = (data: unknown) => ({ code: 0, message: 'ok', data })
const friend = (qq: string, nickname = `好友-${qq}`, petID = 'pet') =>
  ({ friend_qq: qq, nickname, has_pet: true, pet_id: petID, updated_at: '2026-11-19T11:00:00+08:00' })
const refreshState = (status: string, message = '', error = '') => wrap({ status, message, error })

async function flush() {
  for (let i = 0; i < 8; i++) { await Promise.resolve(); await nextTick() }
}

function mount() {
  app = createApp(PetFriendsView)
  const box = defineComponent({ inheritAttrs: false, setup(_, { slots, attrs }) {
    return () => h('div', attrs, [String(attrs.title || attrs.description || ''), ...(slots.default?.() || [])])
  } })
  for (const name of ['ElCard', 'ElAlert', 'ElEmpty', 'ElDialog', 'ElInput', 'ElSelect',
    'ElOption', 'ElDescriptions', 'ElDescriptionsItem']) app.component(name, box)
  app.component('ElButton', defineComponent({ setup(_, { attrs, slots }) {
    return () => h('button', attrs, slots.default?.())
  } }))
  app.component('ElPagination', defineComponent({ props: { currentPage: Number }, emits: ['update:currentPage'], setup(props, { emit }) {
    return () => h('button', { 'data-testid': 'next-page', onClick: () => emit('update:currentPage', (props.currentPage ?? 1) + 1) }, '下一页')
  } }))
  app.directive('loading', {})
  app.mount(host)
}

const account = (index: number) => host.querySelectorAll<HTMLButtonElement>('.pet-account-button')[index]!
const cards = () => [...host.querySelectorAll('.pet-friend-item')]
const names = () => cards().map(item => item.querySelector('.pet-friend-nickname')?.textContent)
const button = (text: string) => [...host.querySelectorAll<HTMLButtonElement>('button')].find(item => item.textContent === text)!

beforeEach(() => {
  vi.resetAllMocks()
  host = document.createElement('div')
  document.body.appendChild(host)
  api.getPetAccounts.mockResolvedValue(wrap([
    { qq_number: '10001', nickname: 'A', expired: false },
    { qq_number: '10002', nickname: 'B', expired: false },
  ]))
  api.getPetFriends.mockImplementation(async (qq: string) => wrap([friend(qq)]))
  api.getPetFriendRefreshState.mockResolvedValue(refreshState('idle'))
})
afterEach(() => { app?.unmount(); app = undefined; host.remove(); vi.useRealTimers() })

describe('classic friends management with background fixed roster', () => {
  it('opens the original pet cards and actions without reading or changing the fixed roster', async () => {
    api.getPetFriends.mockResolvedValue(wrap([
      friend('20001', '已绑定'),
      friend('20002', '待绑定', ''),
      { ...friend('20003', '无宠物'), has_pet: false },
      friend('2854000001', '排除'),
    ]))
    mount(); await flush()
    expect(host.querySelector('h1')?.textContent).toBe('好友乐园')
    expect(names()).toEqual(['已绑定', '待绑定'])
    expect(host.querySelector('.pet-friend-avatar')?.getAttribute('loading')).toBe('lazy')
    for (const text of ['过滤好友', '刷新好友列表', '查看宠物详情', '设置 Pet ID', '踩一踩', '喂食']) expect(button(text)).toBeTruthy()
    expect(host.textContent).toContain('保存到本账号的固定好友库')
    expect(host.textContent).not.toContain('好友库与运行缓存')
    expect(api.getPetAccounts).toHaveBeenCalledExactlyOnceWith({ cached: true })
    expect(api.getPetFriends).toHaveBeenCalledExactlyOnceWith('10001')
    expect(api.getPetFriendLibrary).not.toHaveBeenCalled()
    expect(api.refreshPetFriends).not.toHaveBeenCalled()
    expect(api.filterPetFriends).not.toHaveBeenCalled()
  })

  it('renders the list even if the refresh-state request is still pending', async () => {
    api.getPetFriendRefreshState.mockReturnValue(new Promise(() => {}))
    mount(); await flush()
    expect(names()).toEqual(['好友-10001'])
    expect(api.getPetFriendLibrary).not.toHaveBeenCalled()
  })

  it('retains cached rows while refreshing and reloads only after the explicit refresh completes', async () => {
    vi.useFakeTimers()
    api.refreshPetFriends.mockResolvedValue(refreshState('running'))
    mount(); await flush()
    button('刷新好友列表').click(); await flush()
    expect(api.refreshPetFriends).toHaveBeenCalledExactlyOnceWith('10001')
    expect(api.getPetFriends).toHaveBeenCalledTimes(1)
    expect(names()).toEqual(['好友-10001'])
    api.getPetFriends.mockResolvedValue(wrap([friend('20001', '本轮刷新好友'), friend('10001')]))
    api.getPetFriendRefreshState.mockResolvedValue(refreshState('completed', '刷新 1 位，保存 1 位到固定好友库'))
    await vi.advanceTimersByTimeAsync(1500); await flush()
    expect(names()).toEqual(['本轮刷新好友', '好友-10001'])
    expect(host.textContent).toContain('刷新 1 位，保存 1 位到固定好友库')
    expect(host.querySelector('.pet-friends-summary strong')?.textContent).toBe('2')
    expect(api.getPetFriendLibrary).not.toHaveBeenCalled()
  })

  it('shows a rejected publication without replacing the displayed list or retrying it', async () => {
    vi.useFakeTimers()
    api.refreshPetFriends.mockResolvedValue(refreshState('running'))
    mount(); await flush()
    button('刷新好友列表').click(); await flush()
    api.getPetFriendRefreshState.mockResolvedValue(refreshState('failed', '原固定好友库保留', '火花好友目录读取失败'))
    await vi.advanceTimersByTimeAsync(1500); await flush()
    expect(host.textContent).toContain('原固定好友库保留')
    expect(host.textContent).toContain('火花好友目录读取失败')
    expect(names()).toEqual(['好友-10001'])
    expect(api.getPetFriends).toHaveBeenCalledTimes(1)
    expect(api.refreshPetFriends).toHaveBeenCalledTimes(1)
  })

  it('filters the original displayed list without calling manual refresh', async () => {
    vi.useFakeTimers()
    api.filterPetFriends.mockResolvedValue(refreshState('running'))
    mount(); await flush()
    button('过滤好友').click(); await flush()
    expect(api.filterPetFriends).toHaveBeenCalledExactlyOnceWith('10001')
    expect(api.refreshPetFriends).not.toHaveBeenCalled()
    api.getPetFriends.mockResolvedValue(wrap([]))
    api.getPetFriendRefreshState.mockResolvedValue(refreshState('completed', '过滤完成，未删好友'))
    await vi.advanceTimersByTimeAsync(1500); await flush()
    expect(cards()).toHaveLength(0)
    expect(host.textContent).toContain('过滤完成')
    expect(api.getPetFriendLibrary).not.toHaveBeenCalled()
  })

  it('rejects obsolete list responses even after switching from A to B and back to A', async () => {
    let resolveOld!: (value: unknown) => void
    let aCalls = 0
    api.getPetFriends.mockImplementation((qq: string) => {
      if (qq === '10001' && aCalls++ === 0) return new Promise(resolve => { resolveOld = resolve })
      return Promise.resolve(wrap([friend(qq)]))
    })
    mount(); await flush()
    account(1).click(); await flush()
    expect(names()).toEqual(['好友-10002'])
    account(0).click(); await flush()
    resolveOld(wrap([friend('10001', '旧列表')])); await flush()
    expect(names()).toEqual(['好友-10001'])
  })

  it('renders exactly one pagination control and at most 40 cards with 1,537 pet friends', async () => {
    api.getPetFriends.mockResolvedValue(wrap(Array.from({ length: 1537 }, (_, i) => friend(`${200000 + i}`))))
    mount(); await flush()
    expect(cards()).toHaveLength(40)
    expect(names()[0]).toBe('好友-200000')
    expect(host.querySelectorAll('[data-testid="next-page"]')).toHaveLength(1)
    expect(host.textContent).toContain('共 1537 位宠物好友')
    button('下一页').click(); await flush()
    expect(cards()).toHaveLength(40)
    expect(names()[0]).toBe('好友-200040')
    expect(api.getPetFriends).toHaveBeenCalledTimes(1)
  })

  it('retries a failed read without triggering refresh or loading the fixed roster', async () => {
    api.getPetFriends.mockRejectedValueOnce(new Error('列表读取超时'))
    mount(); await flush()
    expect(host.textContent).toContain('好友列表读取失败：列表读取超时')
    button('重试读取好友').click(); await flush()
    expect(names()).toEqual(['好友-10001'])
    expect(api.refreshPetFriends).not.toHaveBeenCalled()
    expect(api.getPetFriendLibrary).not.toHaveBeenCalled()
  })

  it('shows a failed account read without showing a fake empty accounts state', async () => {
    api.getPetAccounts.mockRejectedValueOnce(new Error('账号读取超时'))
    mount(); await flush()
    expect(host.textContent).toContain('账号列表读取失败')
    expect(host.textContent).not.toContain('暂无已绑定的 QQ 账号')
    expect(api.getPetFriends).not.toHaveBeenCalled()
    button('重试读取账号').click(); await flush()
    expect(names()).toEqual(['好友-10001'])
  })

  it('prevents a stale initial read from overwriting a completed refresh', async () => {
    vi.useFakeTimers()
    let resolveOld!: (value: unknown) => void
    api.getPetFriends.mockReturnValueOnce(new Promise(resolve => { resolveOld = resolve }))
      .mockResolvedValueOnce(wrap([friend('20001', '刷新结果')]))
    api.refreshPetFriends.mockResolvedValue(refreshState('running'))
    mount(); await flush()
    button('刷新好友列表').click(); await flush()
    api.getPetFriendRefreshState.mockResolvedValue(refreshState('completed'))
    await vi.advanceTimersByTimeAsync(1500); await flush()
    resolveOld(wrap([friend('20001', '旧结果')])); await flush()
    expect(names()).toEqual(['刷新结果'])
  })

  it('never applies a previous account’s late pet interaction result to the new account', async () => {
    let rejectA!: (error: Error) => void
    api.getPetFriends.mockImplementation(async (qq: string) => wrap([friend('20001', `相同好友-${qq}`)]))
    api.pokePetFriend.mockReturnValue(new Promise((_, reject) => { rejectA = reject }))
    mount(); await flush()
    button('踩一踩').click(); await flush()
    account(1).click(); await flush()
    rejectA(new Error('errorCode=136201 没有宠物')); await flush()
    expect(names()).toEqual(['相同好友-10002'])
    expect(api.pokePetFriend).toHaveBeenCalledExactlyOnceWith('10001', '20001')
  })
})
