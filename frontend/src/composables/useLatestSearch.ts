import { onBeforeUnmount, ref } from 'vue'

export function useLatestSearch() {
  const loading = ref(false)
  let revision = 0
  let timer: ReturnType<typeof setTimeout> | undefined

  function invalidate() {
    revision++
    clearTimeout(timer)
    timer = undefined
  }

  function schedule(load: () => void) {
    // A previous response is already obsolete during the debounce window.
    invalidate()
    loading.value = true
    timer = setTimeout(load, 350)
  }

  async function run<T>(fetch: () => Promise<T>, apply: (value: T) => void, onError: (error: unknown) => void) {
    invalidate()
    const request = revision
    loading.value = true
    try {
      const value = await fetch()
      if (request === revision) apply(value)
    } catch (error) {
      if (request === revision) onError(error)
    } finally {
      if (request === revision) loading.value = false
    }
  }

  onBeforeUnmount(invalidate)
  return { loading, schedule, run }
}
