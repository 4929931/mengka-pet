import { get, patch, post, del } from './client'

export interface QQNode {
  id: number
  name: string
}
export interface UserQQAccount {
  qq_number: string
  created_at: string
  updated_at: string
  nickname: string
  status: 0 | 1 | 2
  protocol_id?: number
  protocol_name?: string
  device_profile_id?: number
  nt?: number
  service_months: number
  service_expires_at: string
  expired: boolean
  node_id?: number
  node_name: string
}

export interface QQAccountOption { id: number; name: string }
const androidPhoneProtocolID = 0

export function protocolLabel(id: unknown, name?: string): string {
  if (id === androidPhoneProtocolID) return '安卓手机'
  if (name) return name
  return '协议 ' + id
}

export function loginProtocolOptionLabel(option: QQAccountOption): string {
  const label = protocolLabel(option.id, option.name)
  return option.id === androidPhoneProtocolID ? `${label}（会挤手机QQ）` : label
}

export function initialLoginProtocol(options: QQAccountOption[], currentID?: number): number | null {
  return options.find(option => option.id === currentID)?.id
    ?? options.find(option => option.id !== androidPhoneProtocolID)?.id
    ?? null
}

export interface QQAccountOptions { protocols: QQAccountOption[] }
export const getUserQQAccounts = () => get<UserQQAccount[]>('/api/qq/account')
export const getQQNodes = () => get<QQNode[]>('/api/qq/account/nodes')
export const getQQAccountOptions = (nodeID?: number | null) => get<QQAccountOptions>(nodeID ? '/api/qq/account/options?node_id=' + nodeID : '/api/qq/account/options')
export const getUserQQAccountInfo = (qq: string) => get<Record<string, unknown>>(`/api/qq/account/${encodeURIComponent(qq)}/info`)
export const addQQ = (data: { qq_number: string; password: string; protocol_id: number; nt?: number; node_id?: number }) => post<{ qq_number: string; result: unknown }>('/api/qq/account/add', data, { timeoutMs: 150000 })
export const updateQQ = (qq: string, data: { password: string; protocol_id: number; nt?: number; node_id?: number }) => patch<unknown>(`/api/qq/account/${encodeURIComponent(qq)}`, data)
export interface QQLoginResult { code: number; message: string; next?: string; slider_url?: string; identity_url?: string; security_url?: string; security_verify?: Record<string, unknown> }
export const loginQQ = (qq: string) => post<QQLoginResult>(`/api/qq/account/${encodeURIComponent(qq)}/login`)
export const getQQSecurityMethods = (qq: string) => get<Record<string, unknown>>(`/api/qq/account/${encodeURIComponent(qq)}/security-methods`)
export const createQQSecurityQR = (qq: string) => post<Record<string, unknown>>(`/api/qq/account/${encodeURIComponent(qq)}/security-qr`)
export const queryQQSecurityQRStatus = (qq: string, guarantee_token: string) => post<Record<string, unknown>>(`/api/qq/account/${encodeURIComponent(qq)}/security-qr/status`, { guarantee_token })
export const confirmQQSecurity = (qq: string) => post<QQLoginResult>(`/api/qq/account/${encodeURIComponent(qq)}/security-confirm`)
// NT 模式必须带 verify_type/sign；WT 模式无需这些参数，可只传 qq。
export const getQQSecuritySMS = (qq: string, verify_type?: number, sign?: string) => post<Record<string, unknown>>(`/api/qq/account/${encodeURIComponent(qq)}/security-sms`, { verify_type, sign })
export const checkQQSecuritySMS = (qq: string, verify_type: number | undefined, sign: string | undefined, code?: string) => post<Record<string, unknown>>(`/api/qq/account/${encodeURIComponent(qq)}/security-sms/check`, { verify_type, sign, code })
export const submitQQSecuritySlider = (qq: string, ticket: string, randstr: string) => post<QQLoginResult>(`/api/qq/account/${encodeURIComponent(qq)}/security-slider`, { ticket, randstr })
export interface QQCaptchaRegister { uuid: string; captcha_url: string }
export const registerQQCaptcha = (qq: string, slider_url: string) => post<QQCaptchaRegister>(`/api/qq/account/${encodeURIComponent(qq)}/register-captcha`, { slider_url })
export interface QQCaptchaHeartbeat { status: 'pending' | 'ready' | 'expired'; ticket?: string; randstr?: string }
export const captchaHeartbeat = (qq: string, uuid: string) => post<QQCaptchaHeartbeat>(`/api/qq/account/${encodeURIComponent(qq)}/captcha-heartbeat`, { uuid })
export const submitQQIdentityCaptcha = (qq: string, ticket: string, randstr: string) => post<Record<string, unknown>>(`/api/qq/account/${encodeURIComponent(qq)}/identity-captcha`, { ticket, randstr })
export const submitQQIdentityPhone = (qq: string, mobile: string, area_code: string) => post<Record<string, unknown>>(`/api/qq/account/${encodeURIComponent(qq)}/identity-phone`, { mobile, area_code })
export const confirmQQIdentitySMS = (qq: string, mobile: string, area_code: string) => post<QQLoginResult>(`/api/qq/account/${encodeURIComponent(qq)}/identity-sms/confirm`, { mobile, area_code })
export const offlineQQ = (qq: string) => post<unknown>(`/api/qq/account/${encodeURIComponent(qq)}/offline`)
// 删除当前用户名下的 QQ：后端会先从框架下线并删除该账号，再级联清理本地关联数据。
export const deleteQQ = (qq: string) => del<unknown>(`/api/qq/account/${encodeURIComponent(qq)}`)
