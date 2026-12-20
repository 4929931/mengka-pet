import { createRouter, createWebHistory } from 'vue-router'
import AuthLayout from '../layouts/AuthLayout.vue'
import UserLayout from '../layouts/UserLayout.vue'
import SystemLayout from '../layouts/SystemLayout.vue'
import LoginView from '../views/auth/LoginView.vue'
import RegisterView from '../views/auth/RegisterView.vue'
import OverviewView from '../views/user/OverviewView.vue'
import ProfileView from '../views/user/ProfileView.vue'
import QQAccountView from '../views/user/QQAccountView.vue'
import PetView from '../views/user/pet/PetView.vue'
import PetAutoControlView from '../views/user/pet/PetAutoControlView.vue'
import PetPKSettingsView from '../views/user/pet/PetPKSettingsView.vue'
import PetDailyStatsView from '../views/user/pet/PetDailyStatsView.vue'
import PetFriendsView from '../views/user/pet/PetFriendsView.vue'
import PetActionsView from '../views/user/pet/PetActionsView.vue'
import PetHistoryView from '../views/user/pet/PetHistoryView.vue'
import PetTasksView from '../views/user/pet/PetTasksView.vue'
import MokantAdminView from '../views/admin/MokantView.vue'
import QQAccountsView from '../views/admin/QQAccountsView.vue'
import ForbiddenView from '../views/system/ForbiddenView.vue'
import NotFoundView from '../views/system/NotFoundView.vue'
import ErrorView from '../views/system/ErrorView.vue'
import { useAuthStore } from '../stores/auth'

const userChildren = [
  { path: '', component: OverviewView, meta: { title: '概览', requiresAuth: true } },
  { path: 'profile', component: ProfileView, meta: { title: '个人信息', requiresAuth: true } },
  { path: 'qq-account', component: QQAccountView, meta: { title: '我的 QQ', requiresAuth: true } },
  { path: 'pet', component: PetView, meta: { title: 'QQ 宠物', requiresAuth: true } },
  { path: 'pet/auto-control', component: PetAutoControlView, meta: { title: '自动控制', requiresAuth: true } },
  { path: 'pet/pk', component: PetPKSettingsView, meta: { title: '手动 PK', requiresAuth: true } },
  { path: 'pet/daily-stats', component: PetDailyStatsView, meta: { title: '每日统计', requiresAuth: true } },
  { path: 'pet/friends', component: PetFriendsView, meta: { title: '好友管理', requiresAuth: true } },
  { path: 'pet/actions', component: PetActionsView, meta: { title: '宠物操作', requiresAuth: true } },
  { path: 'pet/history', component: PetHistoryView, meta: { title: '操作记录', requiresAuth: true } },
  { path: 'pet/tasks', component: PetTasksView, meta: { title: '宠物任务', requiresAuth: true } },
  { path: 'admin', redirect: '/admin/qq-accounts' },
  { path: 'admin/mokant', component: MokantAdminView, meta: { title: '萌卡节点', requiresAuth: true, requiresAdmin: true } },
  { path: 'admin/qq-accounts', component: QQAccountsView, meta: { title: 'QQ 管理', requiresAuth: true, requiresAdmin: true } },
]

const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', component: UserLayout, children: userChildren },
    { path: '/login', component: AuthLayout, children: [{ path: '', component: LoginView, meta: { title: '登录', guestOnly: true } }] },
    { path: '/register', component: AuthLayout, children: [{ path: '', component: RegisterView, meta: { title: '注册', guestOnly: true } }] },
    { path: '/403', component: SystemLayout, children: [{ path: '', component: ForbiddenView, meta: { title: '无权访问' } }] },
    { path: '/404', component: SystemLayout, children: [{ path: '', component: NotFoundView, meta: { title: '页面不存在' } }] },
    { path: '/error', component: SystemLayout, children: [{ path: '', component: ErrorView, meta: { title: '系统错误' } }] },
    { path: '/:pathMatch(.*)*', redirect: '/404' },
  ],
  scrollBehavior: () => ({ top: 0 }),
})

router.beforeEach(async (to) => {
  const auth = useAuthStore()
  if (!auth.initialized) await auth.loadMe()
  if (to.meta.requiresAuth && !auth.isAuthenticated) return { path: '/login', query: { redirect: to.fullPath } }
  if (to.meta.requiresAdmin && auth.user?.role !== 'admin') return '/403'
  if (to.meta.guestOnly && auth.isAuthenticated) return '/'
  return true
})

export default router
