// @vitest-environment jsdom
import { createApp, ref } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { PetActivityStatus } from '../api/pet'
import { activityDeadline, secondsUntil, useActivityCountdown } from './useActivityCountdown'

const sample = (story_id: string, remaining_seconds: number): PetActivityStatus => ({ story_id, remaining_seconds })

describe('auto-control countdown', () => {
  let app: ReturnType<typeof createApp> | undefined

  afterEach(() => {
    app?.unmount()
    app = undefined
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  function mount(read: (qq: string) => Promise<PetActivityStatus | null>) {
    vi.useFakeTimers()
    const clock = vi.spyOn(performance, 'now').mockReturnValue(1000)
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    const qq = ref('10001')
    let countdown!: ReturnType<typeof useActivityCountdown>
    app = createApp({
      setup() {
        countdown = useActivityCountdown(qq, read)
        return () => null
      },
    })
    app.mount(document.createElement('div'))
    return { countdown, clock, hidden, qq }
  }

  it('uses elapsed monotonic time, clamps at zero and rejects missing story IDs', () => {
    const deadline = activityDeadline(sample('story', 60), 1000)
    expect(secondsUntil(deadline, 1000)).toBe(60)
    expect(secondsUntil(deadline, 1800)).toBe(60)
    expect(secondsUntil(deadline, 30750)).toBe(31)
    expect(secondsUntil(deadline, 80000)).toBe(0)
    expect(activityDeadline(sample('', 60), 1000)).toBeNull()
    expect(activityDeadline(sample('story', Infinity), 1000)).toBeNull()
  })

  it('rechecks the game once on expiry and handles the next activity without a page reload', async () => {
    const read = vi.fn().mockResolvedValueOnce(sample('old', 60)).mockResolvedValueOnce(sample('new', 90))
    const { countdown, clock } = mount(read)
    await Promise.resolve()
    expect(countdown.remaining.value).toBe(60)
    clock.mockReturnValue(41125)
    await vi.advanceTimersByTimeAsync(250)
    expect(countdown.remaining.value).toBe(20)
    clock.mockReturnValue(65000)
    await vi.advanceTimersByTimeAsync(250)
    expect(countdown.status.value?.story_id).toBe('new')
    expect(countdown.remaining.value).toBe(90)
    expect(read).toHaveBeenCalledTimes(2)
  })

  it('does not accept a stale reply after switching away and back', async () => {
    let resolveOld!: (value: PetActivityStatus) => void
    const read = vi.fn().mockReturnValueOnce(new Promise(resolve => { resolveOld = resolve }))
      .mockResolvedValueOnce(sample('other', 20)).mockResolvedValueOnce(sample('current', 30))
    const { countdown, qq } = mount(read)
    qq.value = '10002'
    qq.value = '10001'
    expect(countdown.remaining.value).toBe(0)
    await Promise.resolve()
    resolveOld(sample('obsolete', 200))
    await Promise.resolve()
    expect(countdown.status.value?.story_id).toBe('current')
    expect(countdown.remaining.value).toBe(30)
  })

  it('does not poll the game in the background or spin after a failed expiry check', async () => {
    const read = vi.fn().mockResolvedValueOnce(sample('old', 10))
      .mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce(null)
    const { countdown, clock, hidden } = mount(read)
    await Promise.resolve()
    hidden.mockReturnValue(true)
    clock.mockReturnValue(20000)
    await vi.advanceTimersByTimeAsync(1000)
    expect(read).toHaveBeenCalledTimes(1)
    expect(countdown.awaitingConfirmation.value).toBe(true)

    hidden.mockReturnValue(false)
    document.dispatchEvent(new Event('visibilitychange'))
    await vi.advanceTimersByTimeAsync(1000)
    expect(read).toHaveBeenCalledTimes(2)
    expect(countdown.awaitingConfirmation.value).toBe(true)
    clock.mockReturnValue(26000)
    document.dispatchEvent(new Event('visibilitychange'))
    await Promise.resolve()
    expect(countdown.status.value).toBeNull()
    expect(countdown.awaitingConfirmation.value).toBe(false)
  })
})
