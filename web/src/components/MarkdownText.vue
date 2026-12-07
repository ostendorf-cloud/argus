<script setup lang="ts">
import { computed } from 'vue'
import { renderMarkdown } from '../lib/markdown'

// "html" takes text that is already rendered and sanitised, as renderDocument returns it.
const props = defineProps<{ source?: string; html?: string; prose?: boolean }>()
const rendered = computed(() => props.html ?? renderMarkdown(props.source ?? ''))
</script>

<template>
  <!-- The HTML went through DOMPurify in lib/markdown. -->
  <div class="markdown" :class="{ prose }" v-html="rendered"></div>
</template>
