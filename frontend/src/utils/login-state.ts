import type { QQLoginResult } from '../api/qq'

export function loginStep(result?: QQLoginResult | null): string {
  if (!result) return 'unknown'
  // Explicit next always wins, including a challenge paired with code=0.
  if (result.next) return result.next
  switch (result.code) {
    case 0: return 'done'
    case 140022008: return 'slider'
    case 140022010: return 'security'
    case 140022007: return 'identity'
    default: return 'failed'
  }
}

export function smsLoginResult(data: Record<string, unknown>): QQLoginResult | undefined {
  const result = data.login_result
  if (!result || typeof result !== 'object') return undefined
  const login = result as QQLoginResult
  return typeof login.code === 'number' || typeof login.next === 'string' ? login : undefined
}
