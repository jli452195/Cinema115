<script setup lang="ts">
import { IconPlus } from '@tabler/icons-vue'
import { ref } from 'vue'
import ManagementLayout from '../components/ManagementLayout.vue'
import RegistrationLibrarySettings from '../components/RegistrationLibrarySettings.vue'
import PortalInvitesPanel from '../components/PortalInvitesPanel.vue'
import '../styles/settingsHeader.css'
import '../styles/portalInvites.css'

defineProps<{ token: string }>()
defineEmits<{ logout: [] }>()
const invites = ref<InstanceType<typeof PortalInvitesPanel>>()
const librarySettings = ref<InstanceType<typeof RegistrationLibrarySettings>>()
const registrationPaused = ref(false)
const registrationError = ref('')
</script>

<template>
  <ManagementLayout class="portal-invites-page settings-page" title="注册邀请" description="分享邀请，创建 Emby 账号。每个邀请仅可使用一次，未使用的邀请可随时撤销。" :parent="{ label: '用户与邀请', to: '/users' }" @logout="$emit('logout')">
    <template #actions>
      <RouterLink to="/emby/proxy" class="settings-header-link">播放与下载设置</RouterLink>
      <RouterLink to="/users/list" class="settings-header-link">用户管理</RouterLink>
      <button type="button" class="invite-theme invite-button invite-button-primary" aria-haspopup="dialog" @click="invites?.openGenerator()"><IconPlus aria-hidden="true" />生成邀请</button>
    </template>
    <PortalInvitesPanel ref="invites" :token="token" :registration-paused="registrationPaused" :registration-error="registrationError" @edit-libraries="librarySettings?.openEditor()">
      <template #settings><RegistrationLibrarySettings ref="librarySettings" :token="token" @state-change="registrationPaused = $event.loaded && !$event.selectedCount; registrationError = $event.error" /></template>
    </PortalInvitesPanel>
  </ManagementLayout>
</template>
