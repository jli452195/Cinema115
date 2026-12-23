<script setup lang="ts">
import { IconServer, IconServer2 } from '@tabler/icons-vue'

defineProps<{
  name: string; subtitle: string; secondary?: boolean; listening?: boolean; error?: string
  port?: number; url?: string; pendingLabel?: string; disabled: boolean
}>()
defineEmits<{ configure: [] }>()
</script>

<template>
  <article class="proxy-card proxy-server" :aria-label="name">
    <header class="proxy-server-head">
      <span class="proxy-service-icon" :class="{ secondary }">
        <component :is="secondary ? IconServer2 : IconServer" :size="20" stroke="1.8" aria-hidden="true" />
      </span>
      <div class="min-w-0">
        <h3 class="truncate" :title="name">{{ name }}</h3>
        <p class="proxy-help truncate" :title="subtitle">{{ subtitle }}</p>
      </div>
      <span :id="secondary ? undefined : 'proxy-runtime-status'" role="status" class="proxy-chip"
        :data-tone="error ? 'danger' : listening ? 'success' : undefined">
        {{ pendingLabel || (error ? '运行异常' : listening ? '监听中' : '已停止') }}
      </span>
    </header>
    <p v-if="error" role="alert" class="proxy-alert is-error">{{ error }}</p>
    <slot name="warning" />
    <dl class="proxy-specs">
      <div>
        <dt>监听端口</dt>
        <dd class="font-mono" :class="{ 'proxy-port-active': listening }">{{ port ? (listening ? ':' + port : '未监听（' + port + '）') : '待核实' }}</dd>
      </div>
      <div>
        <dt>原服务器</dt>
        <dd class="truncate font-mono" :title="url || '未配置'">{{ url || '未配置' }}</dd>
      </div>
      <slot />
    </dl>
    <slot name="confirm" />
    <footer v-show="!$slots.confirm" class="proxy-server-foot">
      <slot name="actions" />
      <button type="button" class="proxy-soft-button" :disabled="disabled" aria-haspopup="dialog" @click="$emit('configure')">配置</button>
    </footer>
  </article>
</template>
