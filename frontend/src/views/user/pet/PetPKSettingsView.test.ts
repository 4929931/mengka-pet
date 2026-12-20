// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest'
import { createApp, defineComponent, h, nextTick, provide, inject, type App } from 'vue'
import PetPKSettingsView from './PetPKSettingsView.vue'

const api = vi.hoisted(() => ({ getPetAccounts: vi.fn(), getPetPKFriends: vi.fn(), getPetPKStatus: vi.fn(), settlePetPK: vi.fn(), startPetPK: vi.fn() }))
vi.mock('../../../api/pet', () => api)
vi.mock('vue-router', () => ({ useRoute: () => ({ query: {} }), useRouter: () => ({ push: vi.fn() }) }))
vi.mock('element-plus', () => ({ ElMessage: { error: vi.fn(), info: vi.fn() } }))
let app: App | undefined
let host: HTMLDivElement
const wrap = (data: unknown) => ({ data, message: 'ok' })
async function flush() { for (let i = 0; i < 12; i++) { await Promise.resolve(); await nextTick() } }
afterEach(() => { app?.unmount(); app = undefined; host?.remove(); vi.useRealTimers(); vi.resetAllMocks() })

it('polls an open PK until ready and stops after completion', async () => {
  vi.useFakeTimers()
  api.getPetAccounts.mockResolvedValue(wrap([{ qq_number: '10001' }]))
  api.getPetPKFriends.mockResolvedValue(wrap({ friends: [{ pet_id: 'friend-pet', user_id: '10002', power: 18, dominant_type: 3 }] }))
  api.startPetPK.mockResolvedValue(wrap({ story_id: 'pk-story', friend_id: '10002' }))
  api.getPetPKStatus.mockResolvedValueOnce(wrap({ status_received: true, response_empty: false }))
    .mockResolvedValue(wrap({ status_received: true, response_empty: true }))
  host = document.createElement('div'); document.body.appendChild(host)
  app = createApp(PetPKSettingsView)
  const box = defineComponent({ setup(_, { slots }) { return () => h('div', [slots.default?.(), slots.footer?.()]) } })
  for (const name of ['ElCard', 'ElDialog', 'ElDescriptions', 'ElDescriptionsItem', 'ElPagination']) app.component(name, box)
  app.component('ElButton', defineComponent({ setup(_, { attrs, slots }) { return () => h('button', attrs, slots.default?.()) } }))
  app.component('ElTable', defineComponent({ props: ['data'], setup(props, { slots }) {
    provide('rows', () => props.data)
    return () => h('div', slots.default?.())
  } }))
  app.component('ElTableColumn', defineComponent({ setup(_, { slots }) {
    const rows = inject<() => unknown[]>('rows')!
    return () => h('div', rows().map(row => slots.default?.({ row })))
  } }))
  app.directive('loading', {})
  app.mount(host); await flush()
  const startButton = [...host.querySelectorAll('button')].find(button => button.textContent === '手动 PK')!
  startButton.click(); await flush()
  expect(api.getPetPKStatus).toHaveBeenCalledTimes(1)
  await vi.advanceTimersByTimeAsync(3000); await flush()
  expect(api.getPetPKStatus).toHaveBeenCalledTimes(2)
  expect(host.textContent).toContain('可结算')
  await vi.advanceTimersByTimeAsync(9000)
  expect(api.getPetPKStatus).toHaveBeenCalledTimes(2)
  app.unmount(); app = undefined
  expect(vi.getTimerCount()).toBe(0)
})
