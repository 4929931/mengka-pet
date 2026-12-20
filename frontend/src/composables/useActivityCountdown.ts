import { computed, onMounted, onUnmounted, ref, watch, type Ref } from 'vue'
import type { PetActivityStatus } from '../api/pet'

// Derive the display from elapsed time, not the number of timer callbacks.
export function activityDeadline(status: PetActivityStatus | null, observedAt: number): number | null {
  const seconds = Number(status?.remaining_seconds)
  return status?.story_id && Number.isFinite(seconds) && seconds > 0 ? observedAt + seconds * 1000 : null
}

export function secondsUntil(deadline: number | null, now: number): number {
  return deadline === null ? 0 : Math.max(0, Math.ceil((deadline - now) / 1000))
}

export function useActivityCountdown(account: Ref<string>, read: (qq: string) => Promise<PetActivityStatus | null>) {
  const status = ref<PetActivityStatus | null>(null)
  const now = ref(performance.now())
  const deadline = ref<number | null>(null)
  const loading = ref(false)
  const remaining = computed(() => secondsUntil(deadline.value, now.value))
  const awaitingConfirmation = computed(() => deadline.value !== null && remaining.value === 0)
  let mounted = false
  let generation = 0
  let lastSyncAt = -Infinity
  let expiryChecked = false
  let timer: ReturnType<typeof setInterval> | undefined

  async function sync() {
    const qq = account.value
    if (!mounted || !qq || document.hidden || loading.value) return
    const request = generation
    lastSyncAt = performance.now()
    loading.value = true
    try {
      const sample = await read(qq)
      if (request !== generation) return
      now.value = performance.now()
      status.value = sample
      deadline.value = activityDeadline(sample, now.value)
      expiryChecked = false
    } catch {
      // A read failure is not proof that the activity has ended. Keep the
      // last sample until a later successful read reconciles it.
    } finally {
      if (request === generation) loading.value = false
    }
  }

  function tick() {
    now.value = performance.now()
    if (awaitingConfirmation.value && !expiryChecked && !loading.value && !document.hidden) {
      expiryChecked = true
      void sync()
    }
  }

  function onVisibilityChange() {
    if (document.hidden) return
    tick()
    if (performance.now() - lastSyncAt >= 5000) void sync()
  }

  watch(account, () => {
    generation++
    lastSyncAt = -Infinity
    expiryChecked = false
    loading.value = false
    status.value = null
    deadline.value = null
    void sync()
  }, { flush: 'sync' })

  onMounted(() => {
    mounted = true
    void sync()
    timer = setInterval(tick, 250)
    document.addEventListener('visibilitychange', onVisibilityChange)
  })
  onUnmounted(() => {
    mounted = false
    generation++
    clearInterval(timer)
    document.removeEventListener('visibilitychange', onVisibilityChange)
  })

  return { status, remaining, awaitingConfirmation, sync }
}
