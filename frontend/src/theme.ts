import { ref } from 'vue'

export const palette = ['#009f97', '#3574df', '#8354d9', '#cd467f', '#d45926', '#268450']
export const color = ref(palette[0])
const key = 'mengka.pet.theme'
export function setColor(value: string) {
  if (!/^#?[0-9a-f]{6}$/i.test(value)) return
  const hex = '#' + value.replace('#', '').toLowerCase()
  color.value = hex
  const [r, g, b] = [1, 3, 5].map(i => {
    const c = parseInt(hex.slice(i, i + 2), 16) / 255
    return c <= .04045 ? c / 12.92 : ((c + .055) / 1.055) ** 2.4
  })
  const luminance = .2126 * r + .7152 * g + .0722 * b
  const root = document.documentElement.style
  root.setProperty('--accent', hex)
  root.setProperty('--on-accent', luminance > .179 ? '#050f13' : '#fff')
  root.setProperty('--ink-accent', 'color-mix(in srgb, ' + hex + ' ' + Math.min(100, Math.round(100 * Math.sqrt(.17 / luminance))) + '%, black)')
  try { localStorage.setItem(key, hex) } catch { /* Storage may be blocked. */ }
}
export function initTheme() {
  let saved = ''
  try { saved = localStorage.getItem(key) || '' } catch { /* Use the default. */ }
  setColor(/^#[0-9a-f]{6}$/i.test(saved) ? saved : palette[0])
}
