<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { ArrowRight, Calendar, Clock, Collection, Connection, Monitor, Refresh, User } from '@element-plus/icons-vue'
import { getUserQQAccounts, type UserQQAccount } from '../../api/qq'
import {
  getAutoPKConfig, getAutoPKState, getDailyWelfare, getPetAutoControlConfig,
  getPetAutoControlLogs, getPetAutoControlState,
  type AutoPKConfig, type AutoPKState, type DailyWelfare, type PetAutoControlConfig,
  type PetAutoControlLog, type PetAutoControlState,
} from '../../api/pet'
import { formatDateTime } from '../../utils/format'
import { useAuthStore } from '../../stores/auth'

const auth = useAuthStore()
const accounts = ref<UserQQAccount[]>([])
const selected = ref('')
const account = computed(() => accounts.value.find(item => item.qq_number === selected.value))
const onlineCount = computed(() => accounts.value.filter(item => item.status === 1).length)
const accountLoading = ref(false)
const accountsError = ref(false)
const detailLoading = ref(false)
const detailError = ref(false)
const logsError = ref(false)
const revision = ref(0)
const config = ref<PetAutoControlConfig | null>(null)
const pk = ref<AutoPKConfig | null>(null)
const pkState = ref<AutoPKState | null>(null)
const welfare = ref<DailyWelfare | null>(null)
const state = ref<PetAutoControlState | null>(null)
const logs = ref<PetAutoControlLog[]>([])
const careReady = computed(() => Boolean(config.value && pk.value && welfare.value))
const shortcuts = [
  { to: '/pet', name: '宠物小屋', note: '资料与成长', icon: Collection, tone: 'blue' },
  { to: '/pet/auto-control', name: '自动照料', note: '计划与托管', icon: Calendar, tone: 'green' },
  { to: '/pet/friends', name: '好友乐园', note: '拜访与互动', icon: User, tone: 'rose' },
  { to: '/pet/daily-stats', name: '每日统计', note: '查看成长记录', icon: Clock, tone: 'amber' },
]
const modules = computed(() => {
  const c = config.value
  return [
    { id: 'plan', name: '每日计划', on: c?.enabled },
    { id: 'care', name: '日常照料', on: c && (c.auto_feed_enabled || c.auto_bathe_enabled || c.auto_feed_friend_enabled || c.auto_bathe_friend_enabled) },
    { id: 'recall', name: '自动召回', on: pk.value && (pk.value.recall_on_hire || pk.value.recall_on_hire_75) },
    { id: 'coinbag', name: '福袋寻宝', on: c && (c.auto_coin_bag_self_enabled || c.auto_coin_bag_friend_enabled) },
    { id: 'poke', name: '好友互动', on: c && (c.auto_poke_enabled || c.auto_touch_friend_enabled) },
    { id: 'pk', name: '好友 PK', on: pk.value?.enabled },
    { id: 'welfare', name: '每日福利', on: welfare.value?.items.some(item => item.enabled && item.available) },
  ]
})
const shanghaiDate = new Intl.DateTimeFormat('sv-SE', { timeZone: 'Asia/Shanghai' })
const progress = computed(() => {
  const c = config.value
  const todayConfig = c?.last_reset_date === shanghaiDate.format(new Date()) ? c : null
  const emptyCount = c ? 0 : null
  return [
    { label: '学习', value: todayConfig?.school_executed ?? emptyCount, unit: '次' },
    { label: '打工', value: todayConfig?.work_executed ?? emptyCount, unit: '次' },
    { label: '冒险', value: todayConfig?.adventure_executed ?? emptyCount, unit: '次' },
    { label: '好友 PK', value: pkState.value?.today_starts, unit: '次' },
    { label: '踩一踩', value: todayConfig?.auto_poke_daily_count ?? emptyCount, unit: '位' },
    { label: '领取福袋', value: state.value?.coin_bag_today_count, unit: '次' },
  ]
})
function accountLink(path: string, module?: string) {
  return { path, query: { qq: selected.value || undefined, module } }
}

watch([selected, revision], async ([qq], _, onCleanup) => {
  config.value = null
  pk.value = null
  pkState.value = null
  welfare.value = null
  state.value = null
  logs.value = []
  detailError.value = logsError.value = false
  detailLoading.value = Boolean(qq)
  if (!qq) return
  let stale = false
  onCleanup(() => { stale = true })
  const results = await Promise.allSettled([
    getPetAutoControlConfig(qq), getAutoPKConfig(qq), getAutoPKState(qq),
    getDailyWelfare(qq), getPetAutoControlState(qq), getPetAutoControlLogs(qq, 6),
  ])
  if (stale) return
  const [c, p, pkProgress, w, status, history] = results
  if (c.status === 'fulfilled') config.value = c.value.data
  if (p.status === 'fulfilled') pk.value = p.value.data
  if (pkProgress.status === 'fulfilled') pkState.value = pkProgress.value.data
  if (w.status === 'fulfilled') welfare.value = w.value.data
  if (status.status === 'fulfilled') state.value = status.value.data
  if (history.status === 'fulfilled') logs.value = history.value.data || []
  logsError.value = history.status === 'rejected'
  detailError.value = results.slice(0, -1).some(result => result.status === 'rejected')
  detailLoading.value = false
})

async function refresh() {
  accountLoading.value = true
  accountsError.value = false
  try {
    accounts.value = (await getUserQQAccounts()).data || []
    if (!account.value) {
      selected.value = (accounts.value.find(item => item.status === 1) || accounts.value[0])?.qq_number || ''
    }
    revision.value += 1
  } catch {
    accountsError.value = true
  } finally {
    accountLoading.value = false
  }
}

onMounted(refresh)
</script>

<template>
  <div class="pet-overview">
    <header class="portal-overview-heading">
      <div><p>概览</p><h1>欢迎回来，<span>{{ auth.user?.username }}</span></h1></div>
      <el-tooltip content="刷新概览" placement="bottom">
        <el-button :icon="Refresh" :loading="accountLoading || detailLoading" aria-label="刷新概览" @click="refresh" />
      </el-tooltip>
    </header>
    <el-alert v-if="accountsError || detailError" class="portal-overview-alert" type="warning"
      :closable="false" title="部分概览数据暂时无法加载，请稍后刷新。" />
    <section v-loading="accountLoading" class="portal-summary-grid" aria-label="账号与自动照料">
      <article class="portal-summary-card portal-account-summary">
        <header>
          <span class="portal-section-label"><el-icon class="portal-tone-blue"><Monitor /></el-icon>当前账号</span>
          <el-tag v-if="account" size="small" :type="account.status === 1 ? 'success' : account.status === 2 ? 'warning' : 'info'">
            {{ account.status === 1 ? '在线' : account.status === 2 ? '登录中' : '离线' }}
          </el-tag>
        </header>
        <template v-if="account">
          <div class="portal-account-identity">
            <img :src="`https://q1.qlogo.cn/g?b=qq&nk=${encodeURIComponent(selected)}&s=100`" alt="" referrerpolicy="no-referrer" width="44" height="44">
            <div><strong>{{ account.nickname || account.qq_number }}</strong><span v-if="account.nickname">{{ account.qq_number }}</span></div>
          </div>
          <el-select v-model="selected" aria-label="切换概览账号">
            <el-option v-for="item in accounts" :key="item.qq_number" :value="item.qq_number" :label="item.qq_number" />
          </el-select>
          <footer><router-link class="portal-text-link" to="/qq-account">管理账号 <el-icon><ArrowRight /></el-icon></router-link></footer>
        </template>
        <template v-else-if="!accountsError">
          <p class="portal-empty-account">尚未绑定 QQ 账号</p>
          <router-link class="portal-text-link" to="/qq-account">添加 QQ 账号 <el-icon><ArrowRight /></el-icon></router-link>
        </template>
      </article>
      <article class="portal-summary-card">
        <header><span class="portal-section-label"><el-icon class="portal-tone-blue"><Connection /></el-icon>QQ 账号</span></header>
        <dl class="portal-account-counts">
          <div><dt>已绑定</dt><dd>{{ accountsError ? '—' : accounts.length }} <small>个</small></dd></div>
          <div><dt>当前在线</dt><dd class="portal-tone-green">{{ accountsError ? '—' : onlineCount }} <small>个</small></dd></div>
        </dl>
      </article>
      <article v-loading="detailLoading" class="portal-summary-card portal-care-summary">
        <header>
          <span class="portal-section-label"><el-icon class="portal-tone-green"><Calendar /></el-icon>自动照料</span>
          <router-link :to="accountLink('/pet/auto-control')" class="portal-subtle-link">管理 <el-icon><ArrowRight /></el-icon></router-link>
        </header>
        <div class="portal-care-count"><strong>{{ careReady ? modules.filter(item => item.on).length : '—' }}<small> / {{ modules.length }}</small></strong><span>已开启模块</span></div>
        <div class="portal-module-status">
          <span v-for="item in modules" :key="item.id">
            <i :class="{ 'is-on': item.on }" />
            <router-link :to="accountLink('/pet/auto-control', item.id)">{{ item.name }}</router-link>
          </span>
        </div>
      </article>
    </section>
    <nav class="portal-shortcuts" aria-label="常用功能">
      <router-link v-for="item in shortcuts" :key="item.to" :to="accountLink(item.to)">
        <span class="portal-shortcut-icon" :class="'portal-tone-' + item.tone"><el-icon><component :is="item.icon" /></el-icon></span>
        <div><strong>{{ item.name }}</strong><small>{{ item.note }}</small></div><el-icon><ArrowRight /></el-icon>
      </router-link>
    </nav>
    <div class="portal-overview-columns">
      <section class="portal-activity-section">
        <header class="portal-section-heading">
          <h2><el-icon><Clock /></el-icon>运行记录</h2>
          <router-link :to="accountLink('/pet/auto-control')" class="portal-subtle-link">全部记录 <el-icon><ArrowRight /></el-icon></router-link>
        </header>
        <div v-loading="detailLoading" class="portal-activity-content">
          <el-empty v-if="!logs.length && !detailLoading" :image-size="64"
            :description="logsError ? '运行记录加载失败' : selected ? '暂无运行记录' : '绑定 QQ 账号后查看照料记录'" />
          <article v-for="log in logs" :key="log.id" class="portal-log-row">
            <time>{{ formatDateTime(log.created_at) }}</time>
            <span class="portal-log-tag" :class="{ 'is-warning': !log.success }">{{ log.success ? '完成' : '提醒' }}</span>
            <p>{{ log.message }}</p>
          </article>
        </div>
        <div v-if="selected && state" class="portal-current-activity">
          <i :class="{ 'is-running': state.running }" />
          <span>{{ state.current_option || state.message || '等待下一次照料' }}</span>
          <router-link :to="accountLink('/pet/auto-control', 'plan')">查看计划 <el-icon><ArrowRight /></el-icon></router-link>
        </div>
      </section>
      <section v-loading="detailLoading" class="portal-today-section">
        <header class="portal-section-heading"><h2><el-icon><Calendar /></el-icon>今日进度</h2><span>北京时间</span></header>
        <dl class="portal-today-grid">
          <div v-for="item in progress" :key="item.label"><dt>{{ item.label }}</dt><dd>{{ item.value ?? '—' }}<small>{{ item.unit }}</small></dd></div>
        </dl>
        <footer class="portal-progress-footer">
          <router-link :to="accountLink('/pet/daily-stats')" class="portal-subtle-link">成长日报 <el-icon><ArrowRight /></el-icon></router-link>
        </footer>
      </section>
    </div>
  </div>
</template>

<style scoped>
.pet-overview {
  --portal-accent: var(--ink-accent);
  --portal-text: var(--el-text-color-primary);
  --portal-border: var(--edge);
  --portal-radius: 14px;
  --portal-font-size: 15px;
  --portal-tint: var(--el-color-primary-light-9);
}
.pet-overview a { text-decoration: none; }
.portal-shortcuts a { color: var(--portal-text); }
.portal-module-status a { color: inherit; }
.portal-module-status a:hover { text-decoration: underline; }
.portal-account-counts { display: grid; grid-template-columns: repeat(2, minmax(0,1fr)); gap: 12px; margin: 26px 0; }
.portal-account-counts dt { color: #758398; font-size: 12px; }
.portal-account-counts dd { margin: 6px 0 0; font-size: 26px; font-weight: 600; }
.portal-account-counts small { font-size: 11px; font-weight: 400; }
.portal-empty-account { margin-top: 24px; font-weight: 600; }
.portal-progress-footer { border-top: 1px solid #f0f2f5; padding: 12px 18px; }
.portal-overview-heading { display:flex; align-items:center; justify-content:space-between; gap:16px; margin-bottom:18px; position:relative; isolation:isolate; overflow:hidden; padding:22px 24px; border-radius:16px; border:1px solid var(--edge); background:linear-gradient(108deg,white 8%,var(--el-color-primary-light-9) 65%,white) }
.portal-overview-heading::after { content:""; position:absolute; width:270px; height:270px; border:1px solid var(--edge); right:3%; top:-48px; border-radius:50%; z-index:-1; box-shadow:0 0 0 36px var(--wash),0 0 0 37px var(--edge); background:radial-gradient(ellipse,var(--el-color-primary-light-8),transparent 65%) }
.portal-overview-heading h1 { margin:0; font-size:clamp(20px,2vw,28px); font-weight:750; color:#112026; overflow-wrap:anywhere }
.portal-overview-heading h1 span { color:var(--ink-accent) }
.portal-overview-heading p { margin:0 0 7px; color:var(--ink-accent); font-size:13px; font-weight:600 }
.portal-overview-heading .el-button { flex:none; height:38px; width:38px; padding:0; color:var(--ink-accent); border-radius:50% }
@media(max-width:600px) { .portal-overview-heading { padding:16px } .portal-overview-heading::after { right:-170px } }
.portal-overview-alert{margin-bottom:16px}
.portal-summary-grid{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:18px}
.portal-summary-card{min-width:0;min-height:218px;padding:18px 20px 0;background:#fff;border:1px solid var(--portal-border);border-radius:var(--portal-radius)}
.portal-summary-card>header{display:flex;min-height:24px;align-items:center;justify-content:space-between;gap:8px}
.portal-section-label{display:flex;align-items:center;gap:8px;font-size:calc(var(--portal-font-size) - 2px);font-weight:600}
.portal-section-label .el-icon{font-size:16px}
.portal-subtle-link{display:inline-flex;flex:0 0 auto;align-items:center;gap:4px;font-size:11px;color:#929dad!important}
.portal-subtle-link:hover,.portal-text-link{color:var(--portal-accent)!important}
.portal-text-link{display:inline-flex;align-items:center;gap:6px;font-size:12px}
.portal-tone-blue{color:var(--portal-accent)}
.portal-tone-green{color:#27a77a}
.portal-tone-amber{color:#d49a29}
.portal-tone-rose{color:#d4718d}
.portal-account-identity{display:flex;align-items:center;gap:12px;margin:18px 0 12px}
.portal-account-identity img{flex:0 0 44px;border-radius:50%;background:#f1f4f8}
.portal-account-identity>div{display:flex;min-width:0;flex-direction:column;gap:4px}
.portal-account-identity strong{overflow:hidden;font-size:16px;font-weight:600;text-overflow:ellipsis;white-space:nowrap}
.portal-account-identity span{font-size:11px;color:#94a0b1}
.portal-account-summary .el-select{width:100%;margin-bottom:12px}
.portal-summary-card>footer{display:flex;align-items:center;justify-content:space-between;gap:8px;min-height:42px;margin-top:14px;border-top:1px solid #f0f2f5;color:#98a2b2;font-size:10px}
.portal-care-count{display:flex;align-items:baseline;gap:12px;margin:18px 0 15px}
.portal-care-count strong{color:#27a77a;font-size:29px;font-weight:600;line-height:1.3}
.portal-care-count small{font-size:13px;font-weight:400;color:#b1b8c4}
.portal-care-count>span{font-size:11px;color:#99a3b3}
.portal-module-status{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:10px 8px;padding:2px 0 18px}
.portal-module-status>span{display:flex;align-items:center;gap:6px;font-size:10px;color:#8994a4;white-space:nowrap}
.portal-module-status i,.portal-current-activity>i{display:inline-block;width:5px;height:5px;flex:0 0 5px;border-radius:50%;background:#ccd3de}
.portal-module-status i.is-on,.portal-current-activity>i.is-running{background:#2fb185}
.portal-shortcuts{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));margin:20px 0 24px;border:1px solid var(--portal-border);border-radius:var(--portal-radius);background:#fff}
.portal-shortcuts>a{display:flex;min-width:0;align-items:center;gap:12px;padding:17px 20px}
.portal-shortcuts>a+a{border-left:1px solid #f0f2f5}
.portal-shortcuts>a:hover{background:#fafbfd}
.portal-shortcut-icon{display:grid;width:37px;height:37px;flex:0 0 37px;place-items:center;background:var(--portal-tint);border-radius:8px;font-size:20px}
.portal-shortcut-icon.portal-tone-green{background:#eef8f4}
.portal-shortcut-icon.portal-tone-amber{background:#fff8eb}
.portal-shortcut-icon.portal-tone-rose{background:#fdf0f4}
.portal-shortcuts>a>div{display:flex;min-width:0;flex:1;flex-direction:column;gap:3px}
.portal-shortcuts strong{font-size:calc(var(--portal-font-size) - 2px);font-weight:600}
.portal-shortcuts small{font-size:10px;color:#a1aab8}
.portal-shortcuts>a>.el-icon{color:#c0c7d2;font-size:11px}
.portal-overview-columns{display:grid;grid-template-columns:minmax(0,1fr) 300px;align-items:start;gap:20px}
.portal-activity-section,.portal-today-section{min-width:0;border:1px solid var(--portal-border);border-radius:var(--portal-radius);background:#fff;overflow:hidden}
.portal-section-heading{display:flex;min-height:54px;align-items:center;justify-content:space-between;gap:8px;padding:12px 18px;border-bottom:1px solid #f0f2f5}
.portal-section-heading h2{display:flex;align-items:center;gap:8px;margin:0;font-size:calc(var(--portal-font-size) - 1px);font-weight:600}
.portal-section-heading h2>.el-icon{color:#99a5b8;font-size:16px}
.portal-section-heading>span{font-size:10px;color:#a6aebc}
.portal-activity-content{min-height:308px;padding:4px 18px 12px}
.portal-activity-content .el-empty{min-height:280px}
.portal-log-row{display:grid;grid-template-columns:128px 48px minmax(0,1fr);align-items:baseline;gap:10px;padding:12px 0;border-bottom:1px solid #f3f5f8;font-size:11px}
.portal-log-row time{font-size:10px;color:#a3acba}
.portal-log-tag{padding:2px 4px;border-radius:3px;background:#edf8f3;color:#2b9d78;text-align:center;font-size:10px}
.portal-log-tag.is-warning{color:#b58528;background:#fff7e9}
.portal-log-row p{margin:0;color:#6a778a;overflow-wrap:anywhere;line-height:1.7}
.portal-current-activity{display:flex;align-items:center;gap:7px;padding:13px 18px;background:#fafcfd;border-top:1px solid #f0f2f5;font-size:10px;color:#98a3b3}
.portal-current-activity>span{flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.portal-current-activity a{display:flex;align-items:center;gap:5px;color:#91a0b3}
.portal-today-grid{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:18px 8px;margin:0;padding:18px}
.portal-today-grid dt{font-size:10px;color:#9aa4b3}
.portal-today-grid dd{margin:5px 0 0;color:#607087;font-size:19px;font-weight:600}
.portal-today-grid small{margin-left:4px;color:#adb5c2;font-size:9px;font-weight:400}
@media (max-width: 1100px) {
  .portal-shortcuts > a { padding: 14px 10px; gap: 8px; }
  .portal-overview-columns { grid-template-columns: minmax(0, 1fr) 250px; gap: 14px; }
}
@media (max-width: 870px) {
  .portal-summary-grid { grid-template-columns: repeat(2, minmax(0,1fr)); gap: 12px; }
  .portal-care-summary { grid-column: 1 / -1; }
  .portal-summary-card { min-height: 0; padding: 16px; }
  .portal-overview-columns { grid-template-columns: minmax(0,1fr); }
  .portal-shortcuts { grid-template-columns: repeat(2, minmax(0,1fr)); }
  .portal-shortcuts > a:nth-child(3) { border-left: 0; }
  .portal-shortcuts > a:nth-child(n+3) { border-top: 1px solid #f0f2f5; }
}
@media (max-width: 550px) {
  .portal-summary-grid { grid-template-columns: minmax(0,1fr); }
  .portal-log-row { grid-template-columns: 44px minmax(0,1fr); gap: 5px 9px; }
  .portal-log-row time { grid-column: 1 / -1; }
}
</style>
