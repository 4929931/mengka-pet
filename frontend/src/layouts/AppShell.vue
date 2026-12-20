<script setup lang="ts">
import ThemePicker from './ThemePicker.vue'
import PawMark from './PawMark.vue'
import { computed, onMounted, ref, watch } from 'vue'
import { RouterView, useRoute } from 'vue-router'
import { Fold, Expand, Present, User, Link, Grid, Operation, ChatDotRound, SetUp, Postcard, Menu } from '@element-plus/icons-vue'
import { useAuthStore } from '../stores/auth'
import { useSystemStore } from '../stores/system'
import { getVersion } from '../api/system'

const route = useRoute()
const auth = useAuthStore()
const system = useSystemStore()
const collapsed = ref(false)
const mobileNavVisible = ref(false)
const version = ref('v1.0.1')
const title = computed(() => String(route.meta.title || system.name))
const links = computed(() => [
  { to: '/', label: '概览', icon: Grid },
  { to: '/qq-account', label: '我的 QQ', icon: Link },
  { to: '/pet', label: 'QQ 宠物', icon: Present },
  { to: '/pet/auto-control', label: '自动控制', icon: Operation },
  { to: '/pet/friends', label: '好友管理', icon: ChatDotRound },
  ...(auth.user?.role === 'admin' ? [
    { to: '/admin/mokant', label: '萌卡节点', icon: SetUp },
    { to: '/admin/qq-accounts', label: 'QQ 管理', icon: Postcard },
  ] : []),
  { to: '/profile', label: '个人信息', icon: User },
])
const activeMenu = computed(() => links.value
  .filter(link => route.path === link.to || (link.to !== '/' && route.path.startsWith(`${link.to}/`)))
  .sort((a, b) => b.to.length - a.to.length)[0]?.to || route.path)

onMounted(() => system.load())
onMounted(async () => { try { const result = await getVersion(); if (result.data?.version) version.value = `v${result.data.version}` } catch {} })
watch([title, () => system.name], ([page, value]) => { document.title = `${page} - ${value}` }, { immediate: true })
watch(() => route.fullPath, () => { mobileNavVisible.value = false })

</script>

<template>
  <el-container class="app-shell" direction="horizontal">
    <aside class="app-header" :class="{ compact: collapsed }">
      <el-button class="mobile-menu-button" text :icon="Menu" aria-label="打开导航" @click="mobileNavVisible = true" />
      <div class="brand"><PawMark /><span>{{ system.name }}<small>{{ version }}</small><small>by:伏藏</small></span></div>
      <nav aria-label="主导航" class="portal-nav">
        <RouterLink v-for="link in links" :key="link.to" :to="link.to"
          :title="link.label" :aria-label="link.label" :class="{ selected: activeMenu === link.to }">
          <el-icon><component :is="link.icon" /></el-icon><span>{{ link.label }}</span>
        </RouterLink>
      </nav>
      <div class="nav-tools"><ThemePicker /><el-button text class="collapse-button" :aria-label="collapsed ? '展开导航' : '收起导航'"
        :icon="collapsed ? Expand : Fold" @click="collapsed = !collapsed" />
      </div>
    </aside>
    <el-main class="app-main"><div class="page-wrap"><RouterView /></div></el-main>
    <el-drawer v-model="mobileNavVisible" direction="ltr" size="min(84vw, 320px)" :with-header="false" class="mobile-nav-drawer">
      <div class="mobile-nav-head"><PawMark /><div><strong>{{ system.name }}</strong><span>{{ version }}</span><span>by:伏藏</span></div></div>
      <el-menu :default-active="activeMenu" router class="mobile-nav-menu" @select="mobileNavVisible = false">
        <el-menu-item v-for="link in links" :key="link.to" :index="link.to">
          <el-icon><component :is="link.icon" /></el-icon><template #title>{{ link.label }}</template>
        </el-menu-item>
      </el-menu>
    </el-drawer>
  </el-container>
</template>
