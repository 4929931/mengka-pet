<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import type { InputInstance } from 'element-plus'

const props = defineProps<{ account: string | number | null; warning: string; pending?: boolean }>()
const emit = defineEmits<{ cancel: []; confirm: [] }>()
const phrase = '我已确认删除'
const inputId = useId()
const inputRef = ref<InputInstance>()
const confirmation = ref('')
const canConfirm = computed(() => props.account !== null && !props.pending && confirmation.value === phrase)

watch(() => props.account, () => { confirmation.value = '' })

function cancel() {
  if (props.pending || props.account === null) return
  confirmation.value = ''
  emit('cancel')
}

function onVisibilityChange(visible: boolean) {
  if (!visible) cancel()
}

function confirm() {
  if (!canConfirm.value) return
  // Consume the confirmation before the parent renders its pending state.
  confirmation.value = ''
  emit('confirm')
}
</script>

<template>
  <el-dialog
    :model-value="account !== null"
    title="删除 QQ 账号"
    width="min(92vw, 460px)"
    :close-on-click-modal="false"
    :close-on-press-escape="!pending"
    :show-close="!pending"
    @update:model-value="onVisibilityChange"
    @opened="inputRef?.focus()"
  >
    <p class="delete-qq-warning">{{ warning }}</p>
    <label :for="inputId" class="delete-qq-label">请输入 <strong>「{{ phrase }}」</strong> 后再点击确认删除。</label>
    <el-input :id="inputId" ref="inputRef" v-model="confirmation" autocomplete="off" :disabled="pending" />
    <template #footer>
      <el-button :disabled="pending" @click="cancel">取消</el-button>
      <el-button type="danger" :disabled="!canConfirm" :loading="pending" @click="confirm">确认删除</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.delete-qq-warning { margin: 0 0 16px; line-height: 1.65; }
.delete-qq-label { display: block; margin-bottom: 8px; line-height: 1.55; }
</style>
