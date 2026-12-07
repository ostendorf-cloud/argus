<script setup lang="ts">
import PageHeader from '../components/PageHeader.vue'
import PushToggle from '../components/PushToggle.vue'
import ThemeChoice from '../components/ThemeChoice.vue'
import { savingPause, setGlobalPause, settings } from '../state'

// The shell polls the settings, so this view only shows and changes them.
async function onPause(event: Event): Promise<void> {
  const input = event.target as HTMLInputElement
  const wanted = input.checked
  if (!(await setGlobalPause(wanted))) input.checked = !wanted
}
</script>

<template>
  <PageHeader title="Settings" description="Switches of the workspace and of this browser." />
  <div class="page narrow">
    <section class="card stack" aria-labelledby="settings-pause">
      <div class="row spread">
        <h2 id="settings-pause">Global pause</h2>
        <label class="switch">
          <input
            type="checkbox"
            role="switch"
            data-test="global-pause"
            :checked="settings?.global_pause ?? false"
            :disabled="settings === null || savingPause"
            @change="onPause"
          />
          <span>{{ settings?.global_pause ? 'On' : 'Off' }}</span>
        </label>
      </div>
      <p class="muted">
        While the pause is on, the scheduler starts no new step in any repository. You can still
        answer cards and add work. A banner at the top of every page shows that the pause is on.
      </p>
      <p class="muted small">
        To hold back less, pause one repository under Repositories or one work item on its page.
      </p>
    </section>

    <section class="card stack" aria-labelledby="settings-push">
      <h2 id="settings-push">Notifications</h2>
      <p class="muted">
        A push notification tells you when a card opens. It is set per browser, so switch it on
        on every device that should ring.
      </p>
      <PushToggle />
    </section>

    <section class="card stack" aria-labelledby="settings-theme">
      <h2 id="settings-theme">Theme</h2>
      <p class="muted">System follows the setting of this device. The choice is kept in this browser.</p>
      <div class="theme-choice">
        <ThemeChoice />
      </div>
    </section>
  </div>
</template>

<style scoped>
.theme-choice {
  max-width: 340px;
}
</style>
