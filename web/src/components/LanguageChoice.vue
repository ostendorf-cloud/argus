<script setup lang="ts">
// The language switch. It keeps the page: only the language in the path changes.
import { useRoute, useRouter } from 'vue-router'
import { locale, locales, rememberLocale, t } from '../i18n'
import { saveOwnerLocale } from '../state'

const route = useRoute()
const router = useRouter()

async function choose(code: string): Promise<void> {
  rememberLocale(code)
  // Sessions write to the owner in the language of the switch. This also holds when the
  // owner picks the language that is active already: the setting may still name another one.
  void saveOwnerLocale(code)
  if (code === locale.value) return
  await router.push({
    name: route.name ?? 'inbox',
    params: { ...route.params, locale: code },
    query: route.query,
    hash: route.hash,
  })
}
</script>

<template>
  <div class="segmented fill" role="radiogroup" :aria-label="t('language.label')">
    <button
      v-for="entry in locales"
      :key="entry.code"
      type="button"
      role="radio"
      :lang="entry.code"
      :aria-checked="locale === entry.code"
      :data-locale-option="entry.code"
      @click="choose(entry.code)"
    >
      {{ entry.name }}
    </button>
  </div>
</template>
