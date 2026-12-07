<script setup lang="ts">
import { computed } from 'vue'
import { renderMarkdown } from '../lib/markdown'

const props = defineProps<{ source: string }>()
const html = computed(() => renderMarkdown(props.source))
</script>

<template>
  <!-- The HTML went through DOMPurify in renderMarkdown. -->
  <div class="markdown" v-html="html"></div>
</template>
