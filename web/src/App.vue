<script setup lang="ts">
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import AppShell from './components/AppShell.vue'
import ConfirmDialog from './components/ConfirmDialog.vue'
import ErrorBanner from './components/ErrorBanner.vue'

const route = useRoute()
// Until the router has resolved the first route nothing is shown, so the shell does not
// start polling on the login page.
const ready = computed(() => route.name !== undefined)
const bare = computed(() => route.name === 'login')
</script>

<template>
  <template v-if="ready">
    <template v-if="bare">
      <ErrorBanner />
      <main>
        <RouterView />
      </main>
    </template>
    <AppShell v-else>
      <RouterView />
    </AppShell>
  </template>
  <ConfirmDialog />
</template>
