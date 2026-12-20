// @vitest-environment jsdom
import { createApp, defineComponent, h, nextTick } from 'vue'
import { expect, it, vi } from 'vitest'
import PetView from './PetView.vue'

const api = vi.hoisted(() => ({
  getPetProfile: vi.fn(),
  getPetAutoControlInventory: vi.fn(),
  feedPetByID: vi.fn(),
  bathePet: vi.fn(),
  getPetVitals: vi.fn(),
}))
vi.mock('../../../api/pet', async (original) => ({
  ...await original<typeof import('../../../api/pet')>(),
  ...api,
}))
vi.mock('vue-router', () => ({ useRoute: () => ({ query: {} }), useRouter: () => ({}) }))
vi.mock('element-plus', () => ({ ElMessage: { info: vi.fn(), warning: vi.fn(), error: vi.fn() } }))

it('runs each care action once and shows the wash result even when feeding is rejected', async () => {
  api.getPetProfile.mockResolvedValue({ data: { qq_number: '10001', profile: { pet_id: 'pet' } } })
  api.getPetAutoControlInventory.mockResolvedValue({ data: { bath_catalog: [{ item_id: 'soap', name: '香皂片' }] } })
  api.getPetVitals.mockResolvedValue({ data: { cleanliness: 80 } })
  api.feedPetByID.mockRejectedValue(new Error('账号当前部分功能使用受限'))
  api.bathePet.mockResolvedValue({ message: '洗护成功' })

  const host = document.createElement('div')
  const app = createApp(PetView, { fixedQQ: '10001' })
  const box = defineComponent({ setup(_, { slots, attrs }) {
    return () => h('div', [String(attrs.title ?? ''), slots.default?.()])
  } })
  for (const name of ['ElCard', 'ElAvatar', 'ElAlert', 'ElEmpty', 'ElDialog', 'ElProgress', 'ElTooltip', 'ElTag']) {
    app.component(name, box)
  }
  app.component('ElButton', defineComponent({ setup(_, { slots }) {
    return () => h('button', slots.default?.())
  } }))
  app.component('ElSelect', defineComponent({
    props: ['modelValue'], emits: ['update:modelValue'],
    setup(_, { attrs, emit, slots }) {
      return () => h('select', {
        ...attrs,
        onChange: (event: Event) => emit('update:modelValue', (event.target as HTMLSelectElement).value),
      }, slots.default?.())
    },
  }))
  app.component('ElOption', defineComponent({ props: ['value', 'label'], setup(props) {
    return () => h('option', { value: props.value }, props.label)
  } }))
  app.directive('loading', {})
  const click = (label: string) => [...host.querySelectorAll('button')].find(button => button.textContent === label)!.click()
  const flush = async () => { for (let i = 0; i < 5; i++) { await Promise.resolve(); await nextTick() } }
  app.mount(host)
  try {
    await flush()
    click('手动照料')
    await flush()
    const select = host.querySelector<HTMLSelectElement>('select[aria-label="洗护用品"]')!
    select.value = '香皂片'
    select.dispatchEvent(new Event('change'))
    await flush()
    click('各喂洗一次')
    await flush()
    expect(api.feedPetByID).toHaveBeenCalledExactlyOnceWith('10001', '')
    expect(api.bathePet).toHaveBeenCalledExactlyOnceWith('10001', '香皂片')
    expect(host.textContent).toContain('喂食：账号当前部分功能使用受限 / 洗护成功')
    expect(api.getPetVitals).toHaveBeenCalledExactlyOnceWith('10001')
  } finally {
    app.unmount()
  }
})
