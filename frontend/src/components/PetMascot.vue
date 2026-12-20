<script setup lang="ts">
defineProps<{ kind?: 'cat' | 'bunny' }>()
</script>

<template>
  <svg class="pet-mascot" viewBox="0 0 170 110" fill="none" aria-hidden="true" focusable="false">
    <ellipse cx="90" cy="96" rx="59" ry="10" fill="currentColor" opacity=".1" />
    <path d="M22 28v14m-7-7h14m119 15v12m-6-6h12M35 68v8m-4-4h8" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" opacity=".55" />
    <g v-if="kind === 'bunny'" stroke="#624452" stroke-width="2.5" stroke-linejoin="round">
      <path d="M64 52C49 18 53 7 64 8c11 1 19 21 20 35m15 0c0-16 7-35 17-34 12 1 13 18 2 43" fill="#fff8f2" />
      <path d="m64 20 8 22m43-22-7 23" stroke="#eeb5c0" stroke-width="5" stroke-linecap="round" />
    </g>
    <path v-else d="M55 60c-3-13-2-29 2-38 11 2 22 7 28 15h13c7-7 19-12 29-13 4 10 4 25-2 38" fill="#fff2db" stroke="#624452" stroke-width="2.5" stroke-linejoin="round" />
    <path v-if="kind !== 'bunny'" d="m60 32 14 10-13 10Zm62 2-14 9 12 9Z" fill="#efb4b6" />
    <path d="M48 70c0-19 18-35 42-35s44 16 44 35c0 20-14 29-43 29S48 91 48 70Z" fill="#fff9ee" stroke="#624452" stroke-width="2.5" />
    <path d="M60 77c4-4 9-4 14 0m34 0c5-4 10-4 14 0" stroke="#ed9cad" stroke-width="3" stroke-linecap="round" />
    <path d="M72 64v3m36-3v3m-25 8c2 3 5 4 8 0 3 4 6 3 8 0" stroke="#624452" stroke-width="2.6" stroke-linecap="round" />
    <path d="M78 96c0-6-4-10-8-10s-7 4-7 8m55 0c0-4-3-8-7-8s-8 4-8 10" stroke="#624452" stroke-width="2" stroke-linecap="round" />
  </svg>
</template>
