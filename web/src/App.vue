<script setup lang="ts">
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import AppHeader from './components/AppHeader.vue'
import ErrorBanner from './components/ErrorBanner.vue'

const route = useRoute()
const showHeader = computed(() => route.name !== undefined && route.name !== 'login')
</script>

<template>
  <AppHeader v-if="showHeader" />
  <ErrorBanner />
  <main>
    <RouterView />
  </main>
</template>
