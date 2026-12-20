import { del, get, patch, post, put } from './client'


export interface QQBindingUser { id: number; username: string }

export interface MokantStatus { retry_at?: string; state: string; connected: boolean; last_checked: string; last_error?: string }
export interface MokantNode { id: number; name: string; host: string; port: number; token_set: boolean; is_default: boolean; created_at: string; updated_at: string; status: MokantStatus }
export interface MokantNodeInput { name: string; host: string; port: number; token: string; is_default: boolean }
export interface MokantBot { device_profile_id: number; extra_info: string; friend_count: number; group_count: number; last_active: number; level: number; login_time: number; nickname: string; online_time: number; protocol_id: number; received: number; self_id: number; sent: number; status: 0 | 1 | 2; bound_user_id: number | null; bound_username: string | null; service_expires_at: string; node_id: number; node_name: string; framework_present: boolean; framework_checked: boolean; database_present: boolean }


export const getMokantNodes = () => get<MokantNode[]>('/api/admin/mokant/nodes', { cache: 'no-store' })
export const createMokantNode = (data: MokantNodeInput) => post<{ id: number }>('/api/admin/mokant/nodes', data)
export const updateMokantNode = (id: number, data: MokantNodeInput) => put<null>(`/api/admin/mokant/nodes/${id}`, data)
export const deleteMokantNode = (id: number) => del<null>(`/api/admin/mokant/nodes/${id}`)
export const connectMokantNode = (id: number) => post<MokantStatus>(`/api/admin/mokant/nodes/${id}/connect`)
export const disconnectMokantNode = (id: number) => post<MokantStatus>(`/api/admin/mokant/nodes/${id}/disconnect`)
export const getMokantBots = () => get<MokantBot[]>('/api/admin/mokant/bots')
export const getQQBindingUsers = () => get<QQBindingUser[]>('/api/admin/qq-accounts/binding-users')
export const updateQQBinding = (qq: number, userId: number) => patch<{ qq_number: string; user_id: number; username: string }>(`/api/admin/qq-accounts/${qq}/binding`, { user_id: userId })
export const deleteLocalQQ = (qq: number) => del<null>(`/api/admin/qq-accounts/${qq}/binding`)
