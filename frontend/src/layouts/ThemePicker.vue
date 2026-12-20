<script setup lang="ts">
import { ref } from 'vue'
import { Brush, Check } from '@element-plus/icons-vue'
import { color, setColor, palette } from '../theme'
const draft = ref(color.value)
function apply(value: string) {
  setColor(value.trim())
  draft.value = color.value
}
</script>

<template>
  <el-popover trigger="click" :width="254" placement="bottom-end" @show="draft = color">
    <template #reference>
      <button class="theme-toggle" aria-label="自定义主题色" title="自定义主题色"><el-icon><Brush /></el-icon></button>
    </template>
    <div class="picker">
      <header><strong>主题色</strong><el-button link @click="apply(palette[0])">恢复默认</el-button></header>
      <div class="swatches">
        <button v-for="hex in palette" :key="hex" :style="{ background: hex }" :aria-label="hex"
          :aria-pressed="hex === color" @click="apply(hex)"><el-icon v-if="hex === color"><Check /></el-icon></button>
      </div>
      <label>自定义<input type="color" aria-label="选取颜色" :value="color" @input="apply(($event.target as HTMLInputElement).value)" />
        <input v-model="draft" class="hex" maxlength="7" aria-label="十六进制颜色" @change="apply(draft)" @keydown.enter="apply(draft)" />
      </label>
    </div>
  </el-popover>
</template>

<style scoped>
button { display:grid; place-items:center; border:0; cursor:pointer; border-radius:50%; width:28px; height:28px; color:white; }
.theme-toggle { width:36px; height:36px; color:var(--ink-accent); background:var(--el-color-primary-light-9); font-size:18px; flex:none }
.theme-toggle:hover { background:var(--el-color-primary-light-8) }
.picker { display:grid; gap:16px; padding:4px }
header,.swatches,label { display:flex; align-items:center; justify-content:space-between }
input[type=color] { width:34px; height:30px; padding:0; border:none; background:none; cursor:pointer }
.hex { width:96px; border:1px solid var(--el-border-color); border-radius:7px; padding:7px 10px; font:14px monospace; color:#243347 }
</style>
