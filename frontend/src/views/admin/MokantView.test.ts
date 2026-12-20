// @vitest-environment jsdom
import { expect, it, vi } from 'vitest'
import { createApp, defineComponent, h, provide, inject, computed, type ComputedRef } from 'vue'
import MokantView from './MokantView.vue'

const api = vi.hoisted(() => ({ getMokantNodes: vi.fn(), disconnectMokantNode: vi.fn(), connectMokantNode: vi.fn() }))
vi.mock('../../api/admin', () => api)

it('shows retries, permits stopping and follows recovery without reconnecting from the browser', async () => {
  vi.useFakeTimers()
  const host = document.createElement('div')
  const app = createApp(MokantView)
  const node = (state: string, retry_at?: string) => ({ data: [{ id: 7, token_set: true, status: { state, connected: state === '已连接', retry_at } }] })
  api.getMokantNodes.mockResolvedValueOnce(node('自动重连中', '2026-12-19T04:00:00Z'))
    .mockResolvedValueOnce(node('连接断开')).mockResolvedValue(node('已连接'))
  api.disconnectMokantNode.mockResolvedValue({ data: null })
  api.connectMokantNode.mockResolvedValue({ data: null })
  const box = defineComponent({ setup(_, { slots }) { return () => h('div', slots.default?.()) } })
  for (const name of ['ElCard','ElTag','ElAlert','ElEmpty','ElInput','ElInputNumber','ElSwitch','ElCheckbox','ElDialog','ElForm','ElFormItem']) app.component(name, box)
  app.component('ElButton', defineComponent({ setup(_, { slots }) { return () => h('button', slots.default?.()) } }))
  app.component('ElTable', defineComponent({ props: ['data'], setup(props, { slots }) {
    provide('row', computed(() => props.data[0]))
    return () => h('div', slots.default?.())
  } }))
  app.component('ElTableColumn', defineComponent({ setup(_, { slots }) {
    const row = inject<ComputedRef>('row')!
    return () => h('div', row.value ? slots.default?.({ row: row.value }) : [])
  } }))
  app.directive('loading', {})
  const click = (text: string) => [...host.querySelectorAll('button')].find(button => button.textContent === text)!.click()
  try {
    app.mount(host)
    await vi.advanceTimersByTimeAsync(1)
    expect(host.textContent).toContain('下次重试')
    click('停止重连')
    await vi.advanceTimersByTimeAsync(400)
    expect(api.disconnectMokantNode).toHaveBeenCalledWith(7)
    expect(api.connectMokantNode).not.toHaveBeenCalled()
    click('连接')
    await vi.advanceTimersByTimeAsync(3000)
    expect(api.connectMokantNode).toHaveBeenCalledTimes(1)
    expect(host.textContent).toContain('已连接')
    expect(host.textContent).not.toContain('下次重试')
    expect(api.getMokantNodes).toHaveBeenCalledTimes(4)
  } finally {
    app.unmount()
    vi.useRealTimers()
  }
})
