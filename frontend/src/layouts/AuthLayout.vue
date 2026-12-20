<script setup lang="ts">
import PawMark from './PawMark.vue'
import ThemePicker from './ThemePicker.vue'
import { onMounted, watch } from 'vue'
import { RouterView } from 'vue-router'
import { useSystemStore } from '../stores/system'
const system = useSystemStore()
onMounted(() => system.load())
watch(() => system.name, value => { document.title = value }, { immediate: true })
</script>
<template>
  <div class="auth-layout">
    <div class="auth-shell">
      <header class="auth-brand"><PawMark />{{ system.name }}<ThemePicker /></header>
      <main class="auth-content"><RouterView /></main>
    </div>
  </div>
</template>
