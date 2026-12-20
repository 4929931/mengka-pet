<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { loginStep, smsLoginResult } from '../../utils/login-state'
import { ElMessage } from 'element-plus'
import QRCode from 'qrcode'
import { addQQ, protocolLabel, captchaHeartbeat, checkQQSecuritySMS, confirmQQIdentitySMS, confirmQQSecurity, createQQSecurityQR, deleteQQ, getQQAccountOptions, getQQNodes, getQQSecurityMethods, getQQSecuritySMS, getUserQQAccountInfo, getUserQQAccounts, initialLoginProtocol, loginProtocolOptionLabel, loginQQ, offlineQQ, queryQQSecurityQRStatus, registerQQCaptcha, submitQQIdentityCaptcha, submitQQIdentityPhone, submitQQSecuritySlider, updateQQ, type QQAccountOption, type QQLoginResult, type QQNode, type UserQQAccount } from '../../api/qq'
import { formatDateTime } from '../../utils/format'
import { copyToClipboard } from '../../utils/clipboard'
import QQDeleteConfirmDialog from '../../components/QQDeleteConfirmDialog.vue'

const loading = ref(true)
const accounts = ref<UserQQAccount[]>([])
const addLoading = ref(false)
const addDialogVisible = ref(false)
const optionsLoading = ref(false)
const protocols = ref<QQAccountOption[]>([])
const editProtocols = ref<QQAccountOption[]>([])
const nodes = ref<QQNode[]>([])
const infoLoading = ref(false)
const loginQQLoading = ref<string | null>(null)
const offlineQQLoading = ref<string | null>(null)
const deleteQQLoading = ref<string | null>(null)
const deleteTarget = ref<string | null>(null)
const deleteWarning = ref('')
const selectedInfo = ref<Record<string, unknown> | null>(null)
const infoDialogVisible = ref(false)
const editDialogVisible = ref(false)
const editLoading = ref(false)
const editForm = ref({ qq_number: '', password: '', protocol_id: null as number | null, nt: 1 as number, node_id: null as number | null })
const securityDialogVisible = ref(false)
const securityLoading = ref(false)
const securityAccount = ref<UserQQAccount | null>(null)
const securityResult = ref<QQLoginResult | null>(null)
const securityMethods = ref<Record<string, unknown> | null>(null)
const securityURL = ref('')
const securityQRCode = ref('')
const otherVerifyActive = ref(false)
let otherVerifyTimer: ReturnType<typeof setTimeout> | null = null
const qrResult = ref<Record<string, unknown> | null>(null)
const qrCodeImage = ref('')
const qrToken = ref('')
const smsType = ref<number | null>(null)
const smsSign = ref('')
const smsCode = ref('')
const smsMessage = ref('')
const smsTarget = ref('')
// WT 模式安全验证：只需下发并提交密保手机验证码，无 NT 的发送短信/verify_type/sign 流程。
const isWTAccount = computed(() => securityAccount.value?.nt === 0)
const wtSMSRequested = ref(false)
const sliderLoading = ref(false)
const sliderURL = ref('')
const sliderFrameURL = ref('')
const sliderCaptchaUUID = ref('')
let sliderHeartbeatTimer: ReturnType<typeof setInterval> | null = null
// 滑块提交后若 QQ 服务端直接判定失败（next=failed，如密码错误/风控拒绝），
// 用该状态在弹窗内固定展示原因，避免只靠一闪而过的 toast、弹窗停在“验证完成”的死状态。
const sliderFailedMessage = ref('')
// 托管页已显示“验证完成”但心跳长时间未回到 ready 时，标记为卡住以强调手动继续入口。
const sliderStuck = ref(false)
let sliderHeartbeatStartedAt = 0
// 正常案例 pending→ready 最长约 38s，取 40s 作为卡住阈值，避免误判正常的短暂等待。
const sliderStuckAfterMs = 40000
const identityURL = ref('')
const identityFrameURL = ref('')
const identityStage = ref<'captcha' | 'phone' | 'sms'>('captcha')
const identityAreaCode = ref('+86')
const identityMobile = ref('')
const identityMaskedMobile = ref('')
const identitySMSTarget = ref('')
const identitySMSContent = ref('')
const identityConfirming = ref(false)
const identityConfirmSeconds = ref(0)
let qrTimer: ReturnType<typeof setInterval> | null = null
let qrExpiryTimer: ReturnType<typeof setTimeout> | null = null
const qrPolling = ref(false)
const addForm = ref({ qq_number: '', password: '', protocol_id: null as number | null, nt: 1 as number, node_id: null as number | null })
const statusMap: Record<number, { label: string; type: 'info' | 'success' | 'warning' }> = { 0: { label: '离线', type: 'info' }, 1: { label: '在线', type: 'success' }, 2: { label: '登录中', type: 'warning' } }
function statusInfo(status: number) { return statusMap[status] || { label: '未知', type: 'info' as const } }
function nodeLabel(node: QQNode) {
  return node.name
}
function qqAvatarUrl(qq: string) { return `https://q1.qlogo.cn/g?b=qq&nk=${encodeURIComponent(qq)}&s=100` }
function openAddDialog() {
  addDialogVisible.value = true
  void loadOptions()
}
async function showInfo(account: UserQQAccount) {
  infoLoading.value = true
  try {
    const result = await getUserQQAccountInfo(account.qq_number)
    selectedInfo.value = result.data
    infoDialogVisible.value = true
  } catch (error) { ElMessage.error(error instanceof Error ? error.message : '账号信息加载失败') } finally { infoLoading.value = false }
}
async function loginAccount(account: UserQQAccount) {
  loginQQLoading.value = account.qq_number
  try {
    const result = await loginQQ(account.qq_number)
    if (result.data) await handleLoginResult(account, result.data)
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '登录失败')
  } finally { loginQQLoading.value = null }
}
async function handleLoginResult(account: UserQQAccount, result: QQLoginResult, successMessage = '登录成功') {
  if (loginStep(result) === 'done') {
    ElMessage.success(successMessage)
    securityDialogVisible.value = false
    await load()
  } else if (loginStep(result) === 'slider') {
    // 滑块：即使框架暂未返回 slider_url 也打开弹窗，由弹窗内部重新获取地址，避免验证入口空白。
    await openSliderDialog(account, result)
  } else if (loginStep(result) === 'security') {
    await openSecurityDialog(account, result)
  } else if (loginStep(result) === 'identity') {
    // 身份验证：三步流程不强依赖 identity_url，URL 为空也打开弹窗，避免无验证入口。
    await openIdentityDialog(account, result)
  } else {
    const url = result.slider_url || result.identity_url || result.security_url
    if (url) openSecurityURL(url)
    ElMessage.warning(result.message || '登录需要进一步验证')
  }
}
async function openIdentityDialog(account: UserQQAccount, result: QQLoginResult) {
  securityAccount.value = account
  securityResult.value = result
  securityMethods.value = null
  // 从滑块中途进入身份验证时，先停掉滑块心跳并清空滑块页面。
  stopSliderHeartbeat()
  sliderFrameURL.value = ''
  sliderCaptchaUUID.value = ''
  let idURL = cleanSecurityURL(result.identity_url)
  if (!idURL) {
    // 框架未返回身份验证地址：重新发起一次登录获取新的 identity_url；
    // 若已直接登录成功则关闭弹窗，避免只显示“地址不可用”的空白状态。
    try {
      const relogin = (await loginQQ(account.qq_number)).data
      if (!relogin) {
        idURL = ''
      } else if (loginStep(relogin) === 'done') {
        securityDialogVisible.value = false
        await load()
        return
      } else {
        idURL = cleanSecurityURL(relogin.identity_url)
        securityResult.value = relogin
      }
    } catch {
      idURL = ''
    }
  }
  identityURL.value = idURL
  identityFrameURL.value = idURL ? `/login-identity-captcha.html?url=${encodeURIComponent(idURL)}` : ''
  identityStage.value = 'captcha'
  identityAreaCode.value = '+86'
  identityMobile.value = ''
  identityMaskedMobile.value = ''
  identitySMSTarget.value = ''
  identitySMSContent.value = ''
  securityDialogVisible.value = true
  await nextTick()
}
async function openSliderDialog(account: UserQQAccount, result: QQLoginResult) {
  securityAccount.value = account
  securityResult.value = result
  securityMethods.value = null
  qrResult.value = null
  qrCodeImage.value = ''
  smsType.value = null
  smsSign.value = ''
  smsCode.value = ''
  smsMessage.value = ''
  smsTarget.value = ''
  sliderURL.value = result.slider_url || ''
  sliderFrameURL.value = ''
  sliderFailedMessage.value = ''
  identityURL.value = ''
  identityFrameURL.value = ''
  securityDialogVisible.value = true
  await prepareSliderCaptcha()
}
async function prepareSliderCaptcha() {
  if (!securityAccount.value) return
  if (!sliderURL.value) {
    // 框架未返回滑块地址：重新发起一次登录以获取新的 slider_url；
    // 若已直接登录成功则关闭弹窗，避免出现没有任何验证入口的空白状态。
    try {
      const relogin = (await loginQQ(securityAccount.value.qq_number)).data
      if (!relogin) {
        ElMessage.warning('框架未返回滑块验证地址，请稍后重试')
        return
      } else if (relogin.code === 0) {
        securityDialogVisible.value = false
        await load()
        return
      } else if (relogin.slider_url) {
        sliderURL.value = relogin.slider_url
        securityResult.value = relogin
      } else {
        ElMessage.warning('框架未返回滑块验证地址，请稍后重试')
        return
      }
    } catch {
      ElMessage.error('重新获取滑块地址失败，请稍后重试')
      return
    }
  }
  stopSliderHeartbeat()
  sliderFrameURL.value = ''
  sliderCaptchaUUID.value = ''
  sliderFailedMessage.value = ''
  sliderStuck.value = false
  // 按文档优先使用框架托管验证页面（register_captcha + captcha_heartbeat）：
  // 托管页由萌卡服务端提供，内部完成滑块/点选九宫格并自动提交，插件只需嵌入 iframe 并轮询结果，
  // 手机端的点选图片由框架同源输出，不会再出现“图片加载失败”。
  // 仅当注册失败（框架未配置 MENGKA_PUBLIC_URL 或不支持该接口）时，才回退到本地自建代理滑块页。
  let hosted = false
  try {
    sliderLoading.value = true
    const response = await registerQQCaptcha(securityAccount.value.qq_number, sliderURL.value)
    const info = response.data
    if (info?.uuid && info?.captcha_url) {
      sliderCaptchaUUID.value = info.uuid
      // 框架托管页节点仅 HTTP，宠物后台是 HTTPS，直接作为 iframe 会被 mixed content 拦截，
      // 统一改走后端同源 HTTPS 反代（/api/qq/captcha-host/{qq}/openapi/captcha/{uuid}）。
      sliderFrameURL.value = proxifyCaptchaHost(info.captcha_url, securityAccount.value.qq_number)
      startSliderHeartbeat()
      hosted = true
    }
  } catch {
    hosted = false
  } finally {
    sliderLoading.value = false
  }
  if (!hosted) buildLocalSliderFrame()
}
// proxifyCaptchaHost 将框架返回的托管页地址（节点通常仅为 http）转换为后端同源 https 反代路径，
// 仅保留其 pathname（/openapi/captcha/{uuid}），避免在 https 后台中被 mixed content 拦截。
function proxifyCaptchaHost(rawUrl: string, qq: string | number): string {
  try {
    const u = new URL(rawUrl)
    return `/api/qq/captcha-host/${qq}${u.pathname}${u.search}`
  } catch {
    return rawUrl
  }
}
// buildLocalSliderFrame 构造本地自建滑块页面（框架未提供托管页面时的回退方案）。
function buildLocalSliderFrame() {
  try {
    const url = new URL(sliderURL.value)
    const isLinuxSlider = url.hostname.toLowerCase() === 'ti.qq.com' && url.pathname === '/safe/tools/captcha/sms-verify-login'
    sliderFrameURL.value = `/${isLinuxSlider ? 'login-linux-slider-captcha' : 'login-slider-captcha'}.html?url=${encodeURIComponent(sliderURL.value)}&qq=${encodeURIComponent(securityAccount.value?.qq_number || '')}&_t=${Date.now()}`
  } catch {
    ElMessage.error('滑块验证地址无效')
  }
}
function startSliderHeartbeat() {
  stopSliderHeartbeat()
  sliderStuck.value = false
  sliderHeartbeatStartedAt = Date.now()
  // 文档要求等待验证期间每 1~2 秒查询一次。
  sliderHeartbeatTimer = setInterval(() => {
    void pollSliderHeartbeat()
    // 心跳不停止：若后续 ready 仍可自动提交；超过阈值仅标记卡住，让手动入口变醒目。
    if (!sliderStuck.value && Date.now() - sliderHeartbeatStartedAt >= sliderStuckAfterMs) {
      sliderStuck.value = true
    }
  }, 1500)
}
function stopSliderHeartbeat() {
  if (sliderHeartbeatTimer) { clearInterval(sliderHeartbeatTimer); sliderHeartbeatTimer = null }
}
async function pollSliderHeartbeat() {
  if (!securityAccount.value || !sliderCaptchaUUID.value || sliderLoading.value) return
  try {
    const response = await captchaHeartbeat(securityAccount.value.qq_number, sliderCaptchaUUID.value)
    const beat = response.data
    if (beat?.status === 'ready' && beat.ticket && beat.randstr) {
      stopSliderHeartbeat()
      await submitSliderResult({ ret: 0, ticket: beat.ticket, randstr: beat.randstr })
    } else if (beat?.status === 'expired') {
      stopSliderHeartbeat()
      sliderCaptchaUUID.value = ''
      sliderFrameURL.value = ''
      ElMessage.warning('滑块验证已过期，请重新打开验证')
    }
  } catch {
    // 单次心跳查询失败不中断，下个周期继续
  }
}
async function submitSliderResult(result: { ret: number; ticket?: string; randstr?: string }) {
  if (!securityAccount.value || result.ret !== 0 || !result.ticket || !result.randstr) return
  if (sliderLoading.value) return
  sliderLoading.value = true
  try {
    const response = await submitQQSecuritySlider(securityAccount.value.qq_number, result.ticket, result.randstr)
    const loginResult = response.data
    if (loginStep(loginResult) === 'done') {
      ElMessage.success('登录成功')
      securityDialogVisible.value = false
      await load()
    } else if (loginResult && loginStep(loginResult) === 'security') {
      // 滑块通过后还需安全验证（如 verify_list=[16] 新设备/风控）。
      // 复用统一入口，完整初始化二维码/短信等安全验证面板，避免用户误以为已登录成功。
      ElMessage.info('滑块验证已通过，请继续完成安全验证')
      await openSecurityDialog(securityAccount.value, loginResult)
    } else if (loginResult && loginStep(loginResult) === 'identity') {
      ElMessage.info('滑块验证已通过，请继续完成身份验证')
      await openIdentityDialog(securityAccount.value, loginResult)
      if (!identityURL.value) ElMessage.warning(loginResult.message || '需要身份验证，但未返回身份验证地址')
    } else if (loginResult && loginStep(loginResult) === 'slider') {
      securityResult.value = loginResult
      sliderURL.value = loginResult.slider_url || sliderURL.value
      await prepareSliderCaptcha()
    } else {
      // 真正的失败（next=failed，如密码错误/风控拒绝）：停掉心跳、清空验证页，
      // 在弹窗内固定展示原因并给出重新登录/修改密码入口，避免停在“验证完成”的死状态。
      stopSliderHeartbeat()
      sliderCaptchaUUID.value = ''
      sliderFrameURL.value = ''
      const reason = loginResult?.message || '滑块验证未通过，登录失败'
      sliderFailedMessage.value = reason
      ElMessage.warning(reason)
    }
  } catch (error) { ElMessage.error(error instanceof Error ? error.message : '滑块验证提交失败') } finally { sliderLoading.value = false }
}
// 托管页已显示“验证完成”但心跳长时间未回到 ready 时的手动兜底：
// 直接调用后端 security-confirm，由后端 probe/reconcile/retry 驱动登录，无需取消后重新登录。
async function confirmSliderManually() {
  if (!securityAccount.value || sliderLoading.value) return
  stopSliderHeartbeat()
  sliderStuck.value = false
  sliderLoading.value = true
  try {
    const account = securityAccount.value
    const result = await confirmQQSecurity(account.qq_number)
    if (result.data) await handleLoginResult(account, result.data)
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '继续登录失败')
  } finally {
    sliderLoading.value = false
  }
}
function handleSliderCaptchaMessage(event: MessageEvent<unknown>) {
  if (event.origin !== window.location.origin || !securityDialogVisible.value || !securityAccount.value) return
  const data = event.data
  if (!data || typeof data !== 'object') return
  const result = data as { type?: unknown; ticket?: unknown; randstr?: unknown }
  if (typeof result.ticket !== 'string' || typeof result.randstr !== 'string') return
  if (result.type === 'login-slider-captcha') void submitSliderResult({ ret: 0, ticket: result.ticket, randstr: result.randstr })
  if (result.type === 'login-identity-captcha') void submitIdentityCaptchaResult(result.ticket, result.randstr)
}
// 滑块失败后重新发起登录：先关闭安全弹窗，再走一次完整登录流程，由框架重新返回滑块/安全验证分支。
async function retrySliderLogin() {
  const account = securityAccount.value
  if (!account) return
  securityDialogVisible.value = false
  await loginAccount(account)
}
// 滑块失败后去修改密码：关闭安全弹窗并打开“修改账号”，更新密码后再重新登录。
function editSliderPassword() {
  const account = securityAccount.value
  if (!account) return
  securityDialogVisible.value = false
  void editAccount(account)
}
function findString(value: unknown, keys: string[]): string {
  if (!value || typeof value !== 'object') return ''
  const object = value as Record<string, unknown>
  for (const key of keys) {
    const current = object[key]
    if (current !== undefined && current !== null && String(current).trim()) return String(current).trim()
  }
  for (const current of Object.values(object)) {
    const nested = findString(current, keys)
    if (nested) return nested
  }
  return ''
}
function securityResultState(value: unknown) {
  if (!value || typeof value !== 'object') return 0
  const object = value as Record<string, unknown>
  const result = object.result as Record<string, unknown> | undefined
  return Number(result?.state ?? result?.code ?? 0)
}
async function submitIdentityCaptchaResult(ticket: string, randstr: string) {
  if (!securityAccount.value || securityLoading.value) return
  securityLoading.value = true
  try {
    const result = await submitQQIdentityCaptcha(securityAccount.value.qq_number, ticket, randstr)
    identityMaskedMobile.value = findString(result.data, ['mobile', 'phone', 'maskMobile', 'mobileMask', 'phoneMask', 'displayMobile'])
    const areaCode = findString(result.data, ['areaCode', 'area_code', 'countryCode', 'country_code', 'nationCode', 'nation_code'])
    identityAreaCode.value = areaCode ? `+${areaCode.replace(/^\+/, '')}` : '+86'
    identityStage.value = 'phone'
  } catch (error) { ElMessage.error(error instanceof Error ? error.message : '身份验证提交失败') } finally { securityLoading.value = false }
}
async function requestIdentitySMS() {
  if (!securityAccount.value || !identityMobile.value.trim()) { ElMessage.warning('请输入绑定手机号'); return }
  securityLoading.value = true
  try {
    const result = await submitQQIdentityPhone(securityAccount.value.qq_number, identityMobile.value.trim(), identityAreaCode.value)
    identitySMSTarget.value = findString(result.data, ['sendTo', 'send_to', 'to', 'phone', 'mobile', 'smsPhone'])
    identitySMSContent.value = findString(result.data, ['sms', 'content', 'text', 'msg', 'message'])
    identityStage.value = 'sms'
  } catch (error) { ElMessage.error(error instanceof Error ? error.message : '身份验证短信请求失败') } finally { securityLoading.value = false }
}
async function confirmIdentitySMS() {
  if (!securityAccount.value || !identityMobile.value.trim() || identityConfirming.value) return
  const account = securityAccount.value
  const mobile = identityMobile.value.trim()
  const areaCode = identityAreaCode.value
  identityConfirming.value = true
  securityLoading.value = true
  identityConfirmSeconds.value = 0
  // 文档：confirm_identity_sms 是轮询动作，短信被服务端收到有延迟，未收到时 next 仍为 identity；
  // 短信确认通过后框架自动继续登录。这里自动轮询最多 75 秒，期间停留在短信阶段，不重置到第一步。
  const deadline = Date.now() + 75000
  try {
    while (securityDialogVisible.value && Date.now() < deadline) {
      const result = await confirmQQIdentitySMS(account.qq_number, mobile, areaCode)
      const login = result.data
      if (login) {
        const next = login.next || ''
        if (loginStep(login) === 'done') {
          await handleLoginResult(account, login)
          return
        }
        if (next === 'slider' || login.code === 140022008) {
          await handleLoginResult(account, login)
          return
        }
        if (next === 'security' || login.code === 140022010) {
          await handleLoginResult(account, login)
          return
        }
        if (next === 'failed' || login.code === 140022013) {
          ElMessage.error(login.message || '身份验证失败，请重新发起登录')
          return
        }
        // next === 'identity'：短信尚未被收到或仍在确认，继续轮询。
      }
      await new Promise(resolve => setTimeout(resolve, 2500))
      identityConfirmSeconds.value += 3
    }
    if (securityDialogVisible.value) ElMessage.warning('短信确认超时，请确认短信已发出后再次点击下方按钮')
  } catch (error) { ElMessage.error(error instanceof Error ? error.message : '身份验证短信确认失败') }
  finally { identityConfirming.value = false; securityLoading.value = false }
}
async function copyIdentitySMSMessage() {
  if (!identitySMSContent.value) return
  try {
    await copyToClipboard(identitySMSContent.value)
    ElMessage.success('短信内容已复制')
  } catch {
    ElMessage.warning('复制失败，请手动选择短信内容')
  }
}
function cleanSecurityURL(value?: string) {
  const url = value?.trim()
  if (!url) return ''
  if (/^https?:\/\//i.test(url)) return url.replace(/^http:\/\//i, 'https://')
  return `https://${url.replace(/^\/\//, '')}`
}
function isEmbeddedQQSecurityURL(value: unknown) {
  if (typeof value !== 'string' || !value.trim()) return false
  try {
    const url = new URL(value)
    return url.protocol === 'https:' && url.hostname.toLowerCase() === 'accounts.qq.com' && url.pathname.toLowerCase() === '/login/attack'
  } catch {
    return false
  }
}
async function openSecurityDialog(account: UserQQAccount, result: QQLoginResult) {
  securityAccount.value = account
  securityResult.value = result
  securityMethods.value = result.security_verify || null
  // 从滑块/身份验证中途进入安全验证时，先停掉滑块心跳并清空滑块页面，避免上一阶段残留。
  stopSliderHeartbeat()
  sliderFrameURL.value = ''
  sliderCaptchaUUID.value = ''
  identityFrameURL.value = ''
  // 「其他方式验证」轮询继续登录时，后端可能只回 next=security 而不再带新的 security_url，
  // 此时保留上一次的验证链接/二维码，避免验证入口突然消失。
  const nextSecurityURL = cleanSecurityURL(result.security_url)
  securityURL.value = nextSecurityURL || securityURL.value
  qrResult.value = null
  qrCodeImage.value = ''
  qrToken.value = ''
  smsType.value = null
  smsSign.value = ''
  smsCode.value = ''
  smsMessage.value = ''
  smsTarget.value = ''
  securityDialogVisible.value = true
  // 从滑块面板切到安全验证后，把弹窗滚动回顶部，确保手机上二维码/验证入口立即可见。
  await nextTick()
  const dialogBody = document.querySelector('.security-dialog .el-dialog__body')
  if (dialogBody) dialogBody.scrollTop = 0
  if (isWTAccount.value) {
    // WT 安全验证：直接下发密保手机验证码，无需 NT 的验证方式列表。
    await requestWTSMS()
  } else if (!securityMethods.value) {
    await refreshSecurityMethods()
  }
}
async function refreshSecurityMethods() {
  if (!securityAccount.value) return
  securityLoading.value = true
  try {
    const result = await getQQSecurityMethods(securityAccount.value.qq_number)
    securityMethods.value = result.data
  } catch (error) { ElMessage.error(error instanceof Error ? error.message : '安全验证方式查询失败') } finally { securityLoading.value = false }
}
function securityMethodData() { return (securityMethods.value?.methods as Record<string, unknown> | undefined) || securityMethods.value || {} }
function securityReasonPrompt() {
  const m = securityMethods.value as Record<string, unknown> | null
  const reason = m?.reason as Record<string, unknown> | undefined
  return String(reason?.prompt || m?.prompt || '请选择一种验证方式')
}
function verifyList() {
  const value = securityMethodData().verify_list
  return Array.isArray(value) ? value.map(Number).filter(Number.isFinite) : []
}
function availableVerifyMethods() {
  const list = verifyList()
  // 文档：verify_list 不含 3/4/10（如 16）时，使用登录结果中的 security_url 完成验证。
  // 这类“其他方式”统一折叠为一个可点击入口，聚焦到上方 security_url 二维码，
  // 不再渲染“暂不支持验证方式 N”的禁用按钮（否则用户会误以为无法验证、登录卡死）。
  const hasOther = list.some(type => type !== 10 && type !== 4 && type !== 3)
  const methods: Array<{ type: number; label: string; description: string; action: () => void }> = []
  if (list.includes(10)) methods.push({ type: 10, label: '扫码验证', description: '使用手机扫码确认', action: startQR })
  if (list.includes(4)) methods.push({ type: 4, label: '接收短信', description: '向密保手机发送验证码', action: () => requestSMS(4) })
  if (list.includes(3)) methods.push({ type: 3, label: '发送短信', description: '使用密保手机发送指定内容', action: () => requestSMS(3) })
  if (hasOther) methods.push({ type: 7, label: '其他方式验证', description: '在手机端扫码完成验证', action: focusOtherVerify })
  return methods
}
function qrStatusLabel(value: unknown) {
  if (value === 'scanned') return '扫码成功，等待手机确认'
  if (value === 'confirmed') return '验证成功，正在继续登录'
  if (value === 'expired') return '二维码已失效，请重新获取'
  return '等待扫码'
}
function stopQRPolling() {
  if (qrTimer) clearInterval(qrTimer)
  if (qrExpiryTimer) clearTimeout(qrExpiryTimer)
  qrTimer = null
  qrExpiryTimer = null
}
watch(securityURL, async (url) => {
  if (!url || isEmbeddedQQSecurityURL(url)) { securityQRCode.value = ''; return }
  try {
    securityQRCode.value = await QRCode.toDataURL(url, { errorCorrectionLevel: 'M', width: 480, margin: 1 })
  } catch {
    try { securityQRCode.value = await QRCode.toDataURL(url, { errorCorrectionLevel: 'L', width: 480, margin: 1 }) }
    catch { securityQRCode.value = '' }
  }
}, { immediate: true })
async function startQR() {
  if (!securityAccount.value) return
  securityLoading.value = true
  try {
    stopQRPolling()
    smsType.value = null
    smsSign.value = ''
    smsCode.value = ''
    smsMessage.value = ''
    smsTarget.value = ''
    qrResult.value = null
    qrCodeImage.value = ''
    qrToken.value = ''
    const result = await createQQSecurityQR(securityAccount.value.qq_number)
    const data = result.data || {}
    const createResponse = data.create_rsp as Record<string, unknown> | undefined
    const sourceURL = String(createResponse?.str_url || data.qr_url || '')
    qrToken.value = String(data.guarantee_token || createResponse?.guarantee_token || createResponse?.str_guarantee_token || (sourceURL ? window.btoa(sourceURL) : ''))
    const qrURL = sourceURL ? `https://accounts.qq.com/safe/scanresult?${new URLSearchParams({ _wv: '3', _wwv: '1', str_url: sourceURL, envfrom: 'double-check', verify_id: 'undefined', verify_scene: 'undefined', uin: securityAccount.value.qq_number }).toString()}` : ''
    qrResult.value = { ...data, qr_url: qrURL, status: 'waiting' }
    qrCodeImage.value = qrURL ? await QRCode.toDataURL(qrURL) : ''
    if (!qrURL || !qrToken.value) throw new Error('二维码链接生成失败')
    const token = qrToken.value
    if (token) {
      qrTimer = setInterval(() => pollQR(token), 1000)
      qrExpiryTimer = setTimeout(() => {
        stopQRPolling()
        qrResult.value = { ...qrResult.value, status: 'expired' }
      }, 3 * 60 * 1000)
    }
  } catch (error) { ElMessage.error(error instanceof Error ? error.message : '登录二维码创建失败') } finally { securityLoading.value = false }
}
async function pollQR(token: string, manual = false) {
  if (!securityAccount.value || qrPolling.value || token !== qrToken.value) return
  qrPolling.value = true
  try {
    const account = securityAccount.value
    const result = await queryQQSecurityQRStatus(account.qq_number, token)
    if (token !== qrToken.value || !securityDialogVisible.value) return
    qrResult.value = { ...qrResult.value, ...result.data }
    const status = String(result.data?.status || '')
    if (status === 'confirmed') {
      const loginResult = result.data?.login_result as QQLoginResult | undefined
      if (loginResult && (loginStep(loginResult) !== 'security' || loginResult.security_url || loginResult.security_verify)) {
        stopQRPolling()
        await handleLoginResult(account, loginResult)
      } else if (manual) ElMessage.info('扫码已确认，等待框架完成登录')
    } else if (manual && status !== 'expired') {
      ElMessage.info(qrStatusLabel(status))
    }
  } catch (error) { console.warn('扫码状态查询失败', error); if (manual) ElMessage.error('二维码状态查询失败，请重试') }
  finally { qrPolling.value = false }
}
async function confirmSecurityScan() {
  if (!securityAccount.value || securityLoading.value) return
  securityLoading.value = true
  try {
    const account = securityAccount.value
    const result = await confirmQQSecurity(account.qq_number)
    if (result.data) await handleLoginResult(account, result.data)
  } catch (error) { ElMessage.error(error instanceof Error ? error.message : '继续登录失败') }
  finally { securityLoading.value = false }
}
function focusOtherVerify() {
  const el = document.getElementById('other-verify-stage')
  if (el) el.scrollIntoView({ behavior: 'smooth', block: 'center' })
  otherVerifyActive.value = true
  if (otherVerifyTimer) clearTimeout(otherVerifyTimer)
  otherVerifyTimer = setTimeout(() => { otherVerifyActive.value = false }, 4000)
  if (!securityURL.value) ElMessage.warning('暂未获取到验证链接，请刷新验证方式')
}
async function copySecurityURL() {
  if (!securityURL.value) { ElMessage.warning('暂未获取到验证链接'); return }
  try {
    await copyToClipboard(securityURL.value)
    ElMessage.success('验证链接已复制，请在手机端打开')
  } catch {
    ElMessage.warning('复制失败，请手动长按二维码识别')
  }
}
// WT 安全验证：下发密保手机验证码（wtlogin_get_sms，仍 next=security）。
async function requestWTSMS() {
  if (!securityAccount.value) return
  securityLoading.value = true
  try {
    stopQRPolling()
    qrResult.value = null
    qrCodeImage.value = ''
    qrToken.value = ''
    // WT 无需 verify_type/sign，后端按 nt 走 wtlogin_get_sms。
    await getQQSecuritySMS(securityAccount.value.qq_number)
    wtSMSRequested.value = true
    smsType.value = -1
    ElMessage.success('短信已下发至密保手机')
  } catch (error) { ElMessage.error(error instanceof Error ? error.message : '短信下发失败') } finally { securityLoading.value = false }
}
// WT 安全验证：提交密保手机验证码（wtlogin_check_sms）。
async function submitWTSMS() {
  if (!securityAccount.value) return
  if (!smsCode.value.trim()) { ElMessage.warning('请输入短信验证码'); return }
  securityLoading.value = true
  try {
    const result = await checkQQSecuritySMS(securityAccount.value.qq_number, undefined, undefined, smsCode.value)
    const data = result.data || {}
    const loginResult = smsLoginResult(data)
    if (loginResult) {
      await handleLoginResult(securityAccount.value, loginResult)
      return
    }
    if (!data.verified) {
      ElMessage.warning(findString(data.result, ['prompt']) || '短信验证尚未通过')
      return
    }
  } catch (error) { ElMessage.error(error instanceof Error ? error.message : '短信验证提交失败') } finally { securityLoading.value = false }
}
async function requestSMS(type: number) {
  if (!securityAccount.value) return
	const methods = securityMethodData().sms_phone as Record<string, unknown> | undefined
  const sign = String(methods?.sign || '')
  if (!sign) { ElMessage.warning('当前没有可用的短信验证签名'); return }
  securityLoading.value = true
  try {
    stopQRPolling()
    qrResult.value = null
    qrCodeImage.value = ''
    qrToken.value = ''
    const result = await getQQSecuritySMS(securityAccount.value.qq_number, type, sign)
    const data = result.data || {}
    if (securityResultState(data) !== 1) {
      throw new Error(findString(data, ['prompt']) || '短信验证请求未通过')
    }
    smsType.value = type
    smsSign.value = String(data.sign || sign)
    smsMessage.value = findString(data, ['sms', 'content', 'text', 'message'])
    smsTarget.value = type === 3 ? findString(data, ['send_to', 'sendTo', 'to']) : findString(data, ['masked_phone', 'phone'])
    if (type === 3) ElMessage.info('请按页面中的短信内容完成发送')
    else ElMessage.success(`短信已发送至 ${smsTarget.value || '密保手机'}`)
  } catch (error) { ElMessage.error(error instanceof Error ? error.message : '短信验证请求失败') } finally { securityLoading.value = false }
}
async function submitSMS() {
  if (!securityAccount.value || !smsType.value || !smsSign.value) return
  if (smsType.value === 4 && !smsCode.value.trim()) { ElMessage.warning('请输入短信验证码'); return }
  securityLoading.value = true
  try {
    const result = await checkQQSecuritySMS(securityAccount.value.qq_number, smsType.value, smsSign.value, smsCode.value)
    const data = result.data || {}
    const loginResult = smsLoginResult(data)
    if (loginResult) {
      await handleLoginResult(securityAccount.value, loginResult)
      return
    }
    if (!data.verified) {
      ElMessage.warning(findString(data.result, ['prompt']) || '短信验证尚未通过')
      return
    }
  } catch (error) { ElMessage.error(error instanceof Error ? error.message : '短信验证提交失败') } finally { securityLoading.value = false }
}
async function copySMSMessage() {
  if (!smsMessage.value) return
  try {
    await copyToClipboard(smsMessage.value)
    ElMessage.success('短信内容已复制')
  } catch {
    ElMessage.warning('复制失败，请手动选择短信内容')
  }
}
async function offlineAccount(account: UserQQAccount) {
  offlineQQLoading.value = account.qq_number
  try { await offlineQQ(account.qq_number); ElMessage.success(account.status === 2 ? '登录已取消' : '已下线'); await load() }
  catch (error) { ElMessage.error(error instanceof Error ? error.message : '停止登录会话失败') }
  finally { offlineQQLoading.value = null }
}
function deleteAccount(account: UserQQAccount) {
  if (deleteTarget.value !== null || deleteQQLoading.value !== null) return
  deleteWarning.value = `账号 ${account.qq_number} 将从框架下线并删除，同时清除宠物资料、好友、自动任务配置与日志等关联数据。此操作不可恢复。`
  deleteTarget.value = account.qq_number
}
async function confirmDeleteAccount() {
  const qq = deleteTarget.value
  if (qq === null || deleteQQLoading.value !== null) return
  deleteQQLoading.value = qq
  try {
    await deleteQQ(qq)
    deleteTarget.value = null
    ElMessage.success('账号及其关联数据已删除')
    await load()
  } catch (error) { ElMessage.error(error instanceof Error ? error.message : '删除账号失败') }
  finally { deleteTarget.value = null; deleteQQLoading.value = null }
}
async function editAccount(account: UserQQAccount) {
  editLoading.value = true
  try {
    const result = await getQQAccountOptions(account.node_id)
    editProtocols.value = result.data?.protocols || []
    editForm.value = { qq_number: account.qq_number, password: '', protocol_id: initialLoginProtocol(editProtocols.value, account.protocol_id), nt: account.nt === 0 ? 0 : 1, node_id: account.node_id || nodes.value[0]?.id || null }
    editDialogVisible.value = true
  } catch (error) { ElMessage.error(error instanceof Error ? error.message : '协议加载失败') } finally { editLoading.value = false }
}
async function loadEditProtocols() {
  editLoading.value = true
  try {
    const result = await getQQAccountOptions(editForm.value.node_id)
    editProtocols.value = result.data?.protocols || []
    editForm.value.protocol_id = initialLoginProtocol(editProtocols.value, editForm.value.protocol_id ?? undefined)
  } catch (error) {
    editProtocols.value = []
    editForm.value.protocol_id = null
    ElMessage.error(error instanceof Error ? error.message : '协议加载失败')
  } finally {
    editLoading.value = false
  }
}
async function submitEdit() {
  if (editLoading.value) return
  if (!editForm.value.qq_number || !editForm.value.password || editForm.value.protocol_id === null) { ElMessage.warning('请完整填写账号密码、协议'); return }
  editLoading.value = true
  try {
    await updateQQ(editForm.value.qq_number, { password: editForm.value.password, protocol_id: editForm.value.protocol_id!, nt: editForm.value.nt, node_id: editForm.value.node_id ?? undefined })
    ElMessage.success('账号修改成功')
    editDialogVisible.value = false
    await load()
  } catch (error) { ElMessage.error(error instanceof Error ? error.message : '账号修改失败') } finally { editLoading.value = false }
}
async function load() {
  loading.value = true
  try {
    const result = await getUserQQAccounts()
    accounts.value = result.data || []
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : '账号列表加载失败')
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  window.addEventListener('message', handleSliderCaptchaMessage)
  load(); loadNodes()
})
onBeforeUnmount(() => {
  window.removeEventListener('message', handleSliderCaptchaMessage)
  stopQRPolling()
  stopSliderHeartbeat()
})
function closeSecurityDialog() {
  stopQRPolling()
  stopSliderHeartbeat()
  qrToken.value = ''
  sliderCaptchaUUID.value = ''
  sliderFrameURL.value = ''
  identityFrameURL.value = ''
  wtSMSRequested.value = false
  sliderStuck.value = false
}
function openSecurityURL(value: unknown) { if (typeof value === 'string' && /^https?:\/\//i.test(value)) window.open(value, '_blank', 'noopener,noreferrer') }
async function loadNodes() {
  optionsLoading.value = true
  try {
    const result = await getQQNodes()
    nodes.value = result.data || []
    const selected = nodes.value.find(node => node.id === addForm.value.node_id) || nodes.value[0]
    addForm.value.node_id = selected?.id ?? null
	} catch (error) { ElMessage.error(error instanceof Error ? error.message : '节点列表加载失败') } finally { optionsLoading.value = false }
}
async function loadOptions() {
  protocols.value = []
  addForm.value.protocol_id = null
	optionsLoading.value = true
	try {
		const result = await getQQAccountOptions(addForm.value.node_id)
    protocols.value = result.data?.protocols || []
    addForm.value.protocol_id = initialLoginProtocol(protocols.value)
  } catch (error) { ElMessage.error(error instanceof Error ? error.message : '协议加载失败') } finally { optionsLoading.value = false }
}
async function submitAdd() {
  if (optionsLoading.value || addLoading.value) return
  if (!addForm.value.qq_number.trim() || !addForm.value.password || addForm.value.protocol_id === null) { ElMessage.warning('请完整填写账号、密码、协议'); return }
  addLoading.value = true
  try {
    const base = { qq_number: addForm.value.qq_number.trim(), password: addForm.value.password, protocol_id: addForm.value.protocol_id!, nt: addForm.value.nt, node_id: addForm.value.node_id ?? undefined }
    await addQQ(base)
    ElMessage.success('账号添加成功，当前尚未登录')
    addForm.value = { qq_number: '', password: '', protocol_id: addForm.value.protocol_id, nt: addForm.value.nt, node_id: addForm.value.node_id }
    addDialogVisible.value = false
    await load()
  } catch (error) { ElMessage.error(error instanceof Error ? error.message : '账号添加失败') } finally { addLoading.value = false }
}
</script>

<template>
  <div class="page-heading qq-page-heading">
    <div>
      <h1>我的 QQ</h1>
      <p>连接 QQ，让宠物伙伴住进乐园。</p>
    </div>
    <div class="qq-heading-actions">
      <el-button type="primary" @click="openAddDialog">绑定 QQ</el-button>
    </div>
  </div>
  <el-card v-loading="loading" class="qq-accounts-panel">
    <el-empty v-if="!accounts.length && !loading" description="还没有绑定 QQ，连接账号后就能照顾伙伴啦" />
    <div v-else class="qq-account-grid">
      <article v-for="account in accounts" :key="account.qq_number" class="qq-account-card" :class="{ 'is-online': account.status === 1 }">
        <div class="qq-account-card-head">
          <div class="qq-account-identity">
            <el-avatar class="qq-account-avatar" :size="52" :src="qqAvatarUrl(account.qq_number)">{{ account.qq_number.slice(-2) }}</el-avatar>
            <div class="qq-account-title">
              <strong :title="account.nickname">{{ account.nickname || 'QQ 宠物伙伴' }}</strong>
              <span>QQ {{ account.qq_number }}</span>
            </div>
          </div>
          <el-tag :type="statusInfo(account.status).type" effect="light">{{ statusInfo(account.status).label }}</el-tag>
        </div>
        <div class="qq-account-meta">
          <div><span>绑定时间</span><strong>{{ formatDateTime(account.created_at) }}</strong></div>
          <div><span>登录协议</span><strong>{{ account.protocol_name || (account.protocol_id != null ? protocolLabel(account.protocol_id) : '—') }}</strong></div>
          <div><span>所属节点</span><strong>{{ account.node_name || '默认节点' }}</strong></div>
        </div>
        <div class="qq-account-actions">
          <el-button v-if="account.status === 0" size="small" type="primary" plain :loading="editLoading" @click="editAccount(account)">修改账号</el-button>
          <el-button v-if="account.status === 0" size="small" type="primary" :loading="loginQQLoading === account.qq_number" @click="loginAccount(account)">登录</el-button>
          <el-button v-if="account.status === 1" size="small" type="warning" plain :loading="offlineQQLoading === account.qq_number" @click="offlineAccount(account)">下线</el-button>
          <el-button v-if="account.status === 2" size="small" type="danger" plain :loading="offlineQQLoading === account.qq_number" @click="offlineAccount(account)">取消登录</el-button>
          <el-button v-if="account.status === 0" size="small" type="danger" plain :loading="deleteQQLoading === account.qq_number" @click="deleteAccount(account)">删除 QQ</el-button>
          <el-button size="small" type="info" plain :loading="infoLoading" @click="showInfo(account)">查看详情</el-button>
        </div>
      </article>
    </div>
    <div v-if="accounts.length" class="form-help">QQ 号不可修改。账号下线后，可通过「修改账号」更新协议和密码。</div>
  </el-card>
  <el-dialog v-model="infoDialogVisible" class="qq-info-dialog" title="QQ 账号信息" width="min(760px, calc(100vw - 32px))">
    <div v-if="selectedInfo" class="qq-info-grid">
      <div v-for="(value, key) in selectedInfo" :key="key" class="qq-info-item">
        <span>{{ key }}</span><code>{{ typeof value === 'object' ? JSON.stringify(value) : String(value ?? '-') }}</code>
      </div>
    </div>
    <el-empty v-else description="暂时没有获取到账号信息，请稍后重试" />
  </el-dialog>
  <el-dialog v-model="editDialogVisible" title="修改 QQ 账号" width="min(480px, calc(100vw - 32px))">
    <p class="form-help">账号仅用于确认当前账号，不可修改。修改时需要重新输入当前密码。系统会加密保存密码以便恢复账号。</p>
    <el-form label-width="90px" @submit.prevent="submitEdit">
      <el-form-item label="QQ 号"><el-input v-model="editForm.qq_number" disabled /></el-form-item>
      <el-form-item label="QQ 密码"><el-input v-model="editForm.password" type="password" show-password autocomplete="new-password" placeholder="请输入当前账号密码" /></el-form-item>
       <el-form-item label="协议"><el-select v-model="editForm.protocol_id" placeholder="请选择协议" style="width: 100%"><el-option v-for="item in editProtocols" :key="item.id" :label="loginProtocolOptionLabel(item)" :value="item.id" /></el-select></el-form-item>
      <el-form-item label="登录模式"><el-select v-model="editForm.nt" style="width: 100%"><el-option :value="1" label="NT（默认）" /><el-option :value="0" label="WT（仅支持 Android）" /></el-select></el-form-item>
      <el-form-item label="所属节点"><el-select v-model="editForm.node_id" :disabled="editLoading" @change="loadEditProtocols" placeholder="请选择节点" style="width: 100%"><el-option v-for="node in nodes" :key="node.id" :label="nodeLabel(node)" :value="node.id" /></el-select></el-form-item>
    </el-form>
    <template #footer><el-button @click="editDialogVisible = false">取消</el-button><el-button type="primary" :loading="editLoading" @click="submitEdit">保存修改</el-button></template>
  </el-dialog>
  <el-dialog v-model="securityDialogVisible" title="安全验证" width="min(560px, calc(100vw - 32px))" class="security-dialog" :teleported="true" :z-index="3000" @closed="closeSecurityDialog">
    <div class="security-panel" v-loading="securityLoading">
      <div class="security-intro">
        <el-avatar class="security-intro-icon" :size="42" :src="securityAccount ? qqAvatarUrl(securityAccount.qq_number) : ''">宠</el-avatar>
        <div>
          <strong>完成验证后继续登录</strong>
          <span>当前账号：{{ securityAccount?.qq_number || '-' }}</span>
        </div>
      </div>
      <div v-if="securityResult" class="security-notice">
        <span class="security-notice-dot"></span>
        <div><strong>{{ securityResult.message }}</strong><span>请按页面提示完成当前验证</span></div>
      </div>
      <div v-if="isWTAccount" class="security-sms-form security-stage">
        <div class="security-stage-heading"><div><strong>密保手机验证</strong><span>请输入密保手机收到的短信验证码</span></div></div>
        <el-button v-if="!wtSMSRequested" type="primary" plain :loading="securityLoading" @click="requestWTSMS">下发短信验证码</el-button>
        <el-input v-model="smsCode" clearable maxlength="12" placeholder="请输入短信验证码" />
        <div v-if="wtSMSRequested" class="form-help" style="display:flex;justify-content:space-between;align-items:center;gap:8px;">
          <el-button size="small" text :loading="securityLoading" @click="requestWTSMS">重新下发</el-button>
        </div>
        <el-button type="primary" :loading="securityLoading" :disabled="!smsCode.trim()" @click="submitWTSMS">提交验证结果</el-button>
      </div>
      <div v-if="securityResult?.code === 140022008" class="slider-panel security-stage">
        <div class="security-stage-heading"><div><strong>滑块验证</strong><span>请在下方完成验证，完成后将自动提交</span></div></div>
        <div class="slider-stage-body" v-loading="sliderLoading">
          <div v-if="sliderFailedMessage" class="slider-failed">
            <div class="slider-failed-icon">!</div>
            <strong>登录失败</strong>
            <p class="slider-failed-reason">{{ sliderFailedMessage }}</p>
            <p class="form-help">滑块已通过，但服务器拒绝了本次登录。请核对密码是否正确；若账号有设备锁或风控，请先在手机端处理后再重试。</p>
            <div class="slider-failed-actions">
              <el-button type="primary" @click="retrySliderLogin">重新登录</el-button>
              <el-button plain @click="editSliderPassword">修改密码</el-button>
            </div>
          </div>
          <iframe v-else-if="sliderFrameURL" class="security-slider-frame" :src="sliderFrameURL" title="滑块验证" />
          <p v-else-if="!sliderLoading" class="form-help">验证页面加载失败，请关闭后重新登录。</p>
        </div>
        <div v-if="!sliderFailedMessage" class="slider-manual">
          <p class="form-help">完成验证后系统会自动提交并重新登录；若长时间未响应，可点下方按钮继续，无需取消重登。</p>
          <el-button :type="sliderStuck ? 'primary' : 'default'" plain :loading="sliderLoading" @click="confirmSliderManually">我已完成验证，继续登录</el-button>
        </div>
      </div>
      <div v-else-if="securityResult?.code === 140022007" class="security-stage identity-stage">
        <div class="security-stage-heading"><div><strong>身份验证</strong><span>请按页面要求完成身份验证</span></div></div>
        <div class="identity-content">
          <div v-if="identityStage === 'captcha'" class="embedded-security-page">
            <iframe v-if="identityFrameURL" :src="identityFrameURL" class="security-slider-frame" title="身份验证" />
            <p v-else class="form-help">身份验证地址不可用，请取消登录后重试。</p>
          </div>
          <div v-else-if="identityStage === 'phone'" class="security-sms-form">
            <p>请输入该账号绑定的手机号，系统会返回需要发送的验证短信。</p>
            <p v-if="identityMaskedMobile"><strong>{{ identityMaskedMobile }}</strong></p>
            <div class="identity-phone-row">
              <el-input v-model="identityAreaCode" disabled style="width: 90px" />
              <el-input v-model="identityMobile" inputmode="tel" autocomplete="tel" placeholder="绑定手机号" />
            </div>
            <el-button type="primary" :loading="securityLoading" :disabled="!identityMobile.trim()" @click="requestIdentitySMS">获取短信</el-button>
          </div>
          <div v-else class="security-sms-form">
            <p>请使用绑定手机按以下内容发送短信，发送完成后点击确认。</p>
            <div class="sms-instruction">
              <span>收件人</span><strong class="sms-target">{{ identitySMSTarget || '指定号码' }}</strong>
              <span>短信内容</span><code class="sms-content">{{ identitySMSContent || '请按手机提示完成发送' }}</code>
              <el-button v-if="identitySMSContent" size="small" @click="copyIdentitySMSMessage">复制短信内容</el-button>
            </div>
            <el-button type="primary" :loading="identityConfirming" @click="confirmIdentitySMS">{{ identityConfirming ? `正在确认短信（${identityConfirmSeconds}s）…` : '我已发送' }}</el-button>
            <p v-if="identityConfirming" class="form-help">短信被服务端接收可能需要几秒到一分钟，系统正在自动确认，完成后会自动登录，无需取消或重复点击。</p>
            <p v-else class="form-help">点击后系统会自动轮询确认结果，无需取消后重新登录。</p>
          </div>
          <p class="form-help">身份验证票据仅用于当前登录会话，关闭后需重新发起登录。</p>
        </div>
      </div>
      <template v-else-if="!isWTAccount">
        <div v-if="isEmbeddedQQSecurityURL(securityURL)" class="security-result security-stage embedded-security-page">
          <div class="security-stage-heading"><div><strong>安全验证</strong><span>请直接在下方页面完成验证</span></div></div>
          <iframe :src="securityURL" class="security-page-frame" title="安全验证页面" allow="clipboard-read; clipboard-write" />
          <p class="form-help">完成验证后请返回此窗口，登录状态会在验证结果同步后更新。</p>
        </div>
        <div v-else-if="securityURL" id="other-verify-stage" class="security-result security-stage other-verify-stage" :class="{ 'other-verify-active': otherVerifyActive }">
          <div class="security-stage-heading"><div><strong>其他方式验证</strong><span>请在手机端完成安全验证</span></div></div>
          <p class="form-help other-verify-tip">同一部手机操作时，点下方<strong>「复制验证链接」</strong>，再到<strong>手机端粘贴打开</strong>完成验证；也可用另一台设备扫描二维码。</p>
          <img v-if="securityQRCode" :src="securityQRCode" alt="安全验证二维码" class="other-verify-qr" />
          <p v-else class="form-help">二维码生成中，可直接点下方「复制验证链接」。</p>
          <div class="other-verify-btns">
            <el-button size="small" type="primary" @click="copySecurityURL">复制验证链接</el-button>
            <el-button size="small" plain @click="openSecurityURL(securityURL)">在浏览器打开</el-button>
          </div>
          <el-button type="primary" :loading="securityLoading" @click="confirmSecurityScan">我已完成验证，继续登录</el-button>
        </div>
        <div class="security-stage-heading"><div><strong>可用验证方式</strong><span>{{ securityReasonPrompt() }}</span></div></div>
        <div class="security-actions">
          <button v-for="method in availableVerifyMethods()" :key="method.type" class="security-method" :class="{ 'security-method-primary': method.type === 10 }" type="button" @click="method.action"><span class="security-method-icon">{{ method.type === 10 ? '码' : (method.type === 7 ? '他' : '信') }}</span><span><strong>{{ method.label }}</strong><small>{{ method.description }}</small></span><span class="security-method-arrow">›</span></button>
        </div>
        <el-button class="security-refresh" text @click="refreshSecurityMethods">刷新验证方式</el-button>
        <div v-if="qrResult" class="security-result security-stage">
          <div class="security-stage-heading"><div><strong>扫码验证</strong><span>{{ qrStatusLabel(qrResult.status) }}</span></div></div>
          <img v-if="qrCodeImage" :src="qrCodeImage" alt="登录二维码" class="security-qr-image" />
          <el-button v-if="qrResult.qr_url" type="primary" plain @click="openSecurityURL(qrResult.qr_url)">打开登录二维码</el-button>
          <el-button v-if="qrResult.status !== 'expired'" :loading="qrPolling" @click="pollQR(qrToken, true)">已完成扫码，检查结果</el-button>
        </div>
        <div v-if="smsType && smsSign" class="security-sms-form security-stage">
          <div class="security-stage-heading"><div><strong>{{ smsType === 4 ? '接收短信' : '发送短信' }}</strong><span>{{ smsType === 4 ? '输入密保手机收到的验证码' : '请按以下内容完成短信发送' }}</span></div></div>
          <template v-if="smsType === 4">
            <p>验证码已发送至 {{ smsTarget || '密保手机' }}。</p>
            <el-input v-model="smsCode" clearable maxlength="12" placeholder="请输入短信验证码" />
          </template>
          <div v-else class="sms-instruction">
            <p>请使用密保手机将以下内容原样发送到：</p>
            <strong class="sms-target">{{ smsTarget || '指定号码' }}</strong>
            <code class="sms-content">{{ smsMessage || '萌卡未返回短信内容，请刷新后重试' }}</code>
            <el-button v-if="smsMessage" size="small" @click="copySMSMessage">复制短信内容</el-button>
            <p>发送完成后，点击下方按钮检查验证结果。</p>
          </div>
          <el-button type="primary" :loading="securityLoading" :disabled="smsType === 4 && !smsCode.trim()" @click="submitSMS">提交验证结果</el-button>
        </div>
      </template>
    </div>
  </el-dialog>
  <el-dialog v-model="addDialogVisible" title="绑定 QQ" width="min(520px, calc(100vw - 32px))" :close-on-click-modal="!addLoading" :close-on-press-escape="!addLoading" :show-close="!addLoading">
    <div v-loading="optionsLoading">
    <p class="form-help qq-login-help">QQ 号提交后不可修改，协议和密码可通过账号列表中的“修改账号”更新。设备指纹由萌卡自动分配，系统会加密保存密码以便恢复账号。</p>
    <el-form label-width="90px" @submit.prevent="submitAdd">
      <el-form-item label="QQ 号"><el-input v-model="addForm.qq_number" inputmode="numeric" maxlength="10" placeholder="请输入 QQ 号" /></el-form-item>
      <el-form-item label="QQ 密码"><el-input v-model="addForm.password" type="password" show-password autocomplete="off" placeholder="请输入 QQ 密码" /></el-form-item>
       <el-form-item label="协议"><el-select v-model="addForm.protocol_id" placeholder="请选择协议" style="width: 100%"><el-option v-for="item in protocols" :key="item.id" :label="loginProtocolOptionLabel(item)" :value="item.id" /></el-select></el-form-item>
      <el-form-item label="登录模式"><el-select v-model="addForm.nt" style="width: 100%"><el-option :value="1" label="NT（默认）" /><el-option :value="0" label="WT（仅支持 Android）" /></el-select></el-form-item>
      <el-form-item label="所属节点"><el-select v-model="addForm.node_id" :disabled="optionsLoading || addLoading" @change="loadOptions" placeholder="请选择节点" style="width: 100%"><el-option v-for="node in nodes" :key="node.id" :label="nodeLabel(node)" :value="node.id" /></el-select></el-form-item>
    </el-form>
    </div>
    <template #footer><el-button :disabled="addLoading" @click="addDialogVisible = false">取消</el-button><el-button type="primary" :loading="addLoading" :disabled="optionsLoading" @click="submitAdd">绑定 QQ</el-button></template>
  </el-dialog>
  <QQDeleteConfirmDialog
    :account="deleteTarget"
    :warning="deleteWarning"
    :pending="deleteQQLoading !== null"
    @cancel="deleteTarget = null"
    @confirm="confirmDeleteAccount"
  />
</template>

<style scoped>
.qq-page-heading h1 { color: #234576; }
.qq-heading-actions,
.qq-account-actions { display: flex; flex-wrap: wrap; gap: 8px; }
.qq-heading-actions { gap: 10px; }
.qq-heading-actions .el-button,
.qq-account-actions .el-button { margin: 0; }
.qq-accounts-panel { min-height: 160px; }
.qq-account-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 330px), 1fr)); gap: 16px; }
.qq-account-card {
  min-width: 0;
  padding: 18px;
  border: 1px solid #d2deee;
  border-radius: 16px;
  background: linear-gradient(145deg, #ffffffe6, #f2f7fddb);
  box-shadow: 0 8px 20px #546c8f14;
  transition: transform .2s, box-shadow .2s, border-color .2s;
}
.qq-account-card:hover { transform: translateY(-2px); border-color: #5d89bea6; box-shadow: 0 12px 26px #546c8f24; }
.qq-account-card.is-online { border-color: #79b8a5a6; background: linear-gradient(145deg, #fffffff0, #edf9f5e0); }
.qq-account-card-head,
.qq-account-identity { display: flex; min-width: 0; align-items: center; gap: 12px; }
.qq-account-card-head { align-items: flex-start; justify-content: space-between; }
.qq-account-card-head > .el-tag,
.qq-account-avatar { flex-shrink: 0; }
.qq-account-avatar { color: #234576; background: #e8f0fc; }
.qq-account-title { display: grid; gap: 4px; min-width: 0; }
.qq-account-title strong { overflow: hidden; color: #234576; font-size: 17px; text-overflow: ellipsis; white-space: nowrap; }
.qq-account-title span { color: #64748b; font-size: 13px; }
.qq-account-meta {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 10px;
  margin: 18px 0 16px;
  padding: 13px 0;
  border-block: 1px solid #d2deeea6;
}
.qq-account-meta div { display: grid; min-width: 0; gap: 5px; }
.qq-account-meta span { color: #64748b; font-size: 11px; }
.qq-account-meta strong { color: #526783; font-size: 12px; font-weight: 600; overflow-wrap: anywhere; }
.qq-account-grid + .form-help { margin-top: 14px; }
.qq-info-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px; max-height: min(60vh, 560px); overflow-y: auto; }
.qq-info-item { display: grid; gap: 5px; padding: 10px 12px; border: 1px solid var(--el-border-color-light); border-radius: 10px; overflow-wrap: anywhere; }
.qq-info-item span { color: var(--el-text-color-secondary); font-size: 12px; }
.qq-info-item code { color: var(--el-text-color-primary); white-space: pre-wrap; }
@media (max-width: 600px) {
  .qq-page-heading > .qq-heading-actions { flex: 0 0 100%; }
  .qq-account-card { padding: 13px; }
  .qq-account-meta { grid-template-columns: 1fr 1fr; }
  .qq-account-meta div:last-child { grid-column: 1 / -1; }
  .qq-account-actions .el-button { flex: 1 1 calc(50% - 4px); }
  .qq-info-grid { grid-template-columns: 1fr; }
}
.slider-failed, .slider-manual, .identity-content { display: grid; gap: 10px; min-width: 0; }
.slider-failed { text-align: center; }
.slider-failed-icon, .slider-failed-reason { color: var(--el-color-warning); }
.slider-failed-actions, .other-verify-btns { display: flex; justify-content: center; gap: 8px; flex-wrap: wrap; }
.slider-failed-actions .el-button, .other-verify-btns .el-button { margin: 0; }
.other-verify-qr { display: block; width: min(200px, 100%); height: auto; margin: 0 auto; }
.other-verify-tip { line-height: 1.7; }
.other-verify-active { border-color: var(--el-color-primary); }
</style>
