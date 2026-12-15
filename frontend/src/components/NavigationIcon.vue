<script setup lang="ts">
import { computed } from 'vue'
import { accountIcons } from '../utils/accountNavigation'

const props = withDefaults(
  defineProps<{ name: keyof typeof accountIcons; size?: number; stroke?: number | string }>(),
  { size: 19, stroke: 1.75 },
)

// Telegram 使用同描边比例的饱满纸飞机路径，其余统一复用官方 Tabler 线框图标以保持全站风格一致。
const strokeWidth = computed(() => Number(props.stroke) || 1.75)
</script>

<template>
  <!-- Telegram：同描边比例的饱满纯线条纸飞机 -->
  <svg
    v-if="name === 'telegram'"
    :width="size"
    :height="size"
    viewBox="0 0 24 24"
    fill="none"
    stroke="currentColor"
    :stroke-width="strokeWidth"
    stroke-linecap="round"
    stroke-linejoin="round"
    aria-hidden="true"
    focusable="false"
  >
    <path d="M20.8 4.6 3.2 11.4c-.55.22-.52 1.02.04 1.2l4.76 1.55 2.05 4.85c.2.48.86.54 1.18.12l2.32-2.62 4.1 2.9c.52.36 1.24.08 1.38-.54L21.55 5.4c.12-.6-.44-1-.75-.8Z" />
    <path d="M8 14.15 17.5 8.1 10.65 15.4" />
  </svg>
  <!-- Emby：官方原标单色剪影 + 镂空播放三角（Simple Icons 范式） -->
  <svg
    v-else-if="name === 'emby'"
    :width="size"
    :height="size"
    viewBox="0 0 24 24"
    fill="currentColor"
    aria-hidden="true"
    focusable="false"
  >
    <path
      fill-rule="evenodd"
      clip-rule="evenodd"
      d="M11.1 3.3 15.3 7.5l.9-.9L20.7 11.1l-3.9 3.9.9.9L12.9 20.7 8.7 16.5l-.9.9L3.3 12.9l3.9-3.9-.9-.9L11.1 3.3Zm-.9 5.5v6.4L15.8 12l-5.6-3.2Z"
    />
  </svg>
  <component v-else :is="accountIcons[name]" :size="size" :stroke="String(stroke)" aria-hidden="true" focusable="false" />
</template>
