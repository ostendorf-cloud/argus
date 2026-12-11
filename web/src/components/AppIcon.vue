<script lang="ts">
// The icons of the app: 24 px grid, stroke only, one stroke width. Drawn for Argus.
interface Shape {
  paths: string[]
  /** cx, cy, r */
  circles?: [number, number, number][]
}

const box = 'M5 4h14a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2z'

const shapes = {
  inbox: {
    paths: ['M4 13l2.5-7h11L20 13', 'M4 13v5a1 1 0 0 0 1 1h14a1 1 0 0 0 1-1v-5', 'M4 13h4.5l1 2h5l1-2H20'],
  },
  intake: { paths: ['M12 4v10', 'M8 10.5l4 4 4-4', 'M4 15v3a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-3'] },
  work: {
    paths: ['M4 6l1.5 1.5L8 5', 'M4 12l1.5 1.5L8 11', 'M4 18l1.5 1.5L8 17', 'M11 6h9', 'M11 12h9', 'M11 18h9'],
  },
  repositories: {
    paths: ['M6 7v10', 'M18 10v1a3 3 0 0 1-3 3H9a3 3 0 0 0-3 3'],
    circles: [
      [6, 5, 2],
      [6, 19, 2],
      [18, 8, 2],
    ],
  },
  devices: {
    paths: ['M5 4h14a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2z', 'M8 20h8', 'M12 16v4'],
  },
  usage: { paths: ['M4 20h16', 'M7 20v-6', 'M12 20V6', 'M17 20v-9'] },
  decisions: {
    paths: ['M7 3h7l5 5v12a1 1 0 0 1-1 1H7a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1z', 'M14 3v5h5', 'M9 14l2 2 4-4'],
  },
  settings: {
    paths: ['M4 7h10', 'M18 7h2', 'M4 17h2', 'M10 17h10'],
    circles: [
      [16, 7, 2],
      [8, 17, 2],
    ],
  },
  menu: { paths: ['M4 6h16', 'M4 12h16', 'M4 18h16'] },
  user: { paths: ['M12 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8z', 'M4 20a8 8 0 0 1 16 0'] },
  close: { paths: ['M6 6l12 12', 'M18 6L6 18'] },
  sidebar: { paths: [box, 'M9 4v16'] },
  chevrons: { paths: ['M8 9l4-4 4 4', 'M8 15l4 4 4-4'] },
  logout: { paths: ['M10 4H6a1 1 0 0 0-1 1v14a1 1 0 0 0 1 1h4', 'M15 8l4 4-4 4', 'M19 12H9'] },
  bell: { paths: ['M6 16v-5a6 6 0 0 1 12 0v5l1.5 2h-15L6 16z', 'M10 20.5a2 2 0 0 0 4 0'] },
  sun: {
    paths: [
      'M12 2.5v2',
      'M12 19.5v2',
      'M2.5 12h2',
      'M19.5 12h2',
      'M5.3 5.3l1.4 1.4',
      'M17.3 17.3l1.4 1.4',
      'M5.3 18.7l1.4-1.4',
      'M17.3 6.7l1.4-1.4',
    ],
    circles: [[12, 12, 4]],
  },
  moon: { paths: ['M20 14.5A8 8 0 0 1 9.5 4a8 8 0 1 0 10.5 10.5z'] },
  plus: { paths: ['M12 5v14', 'M5 12h14'] },
  pause: { paths: ['M9 5v14', 'M15 5v14'] },
  play: { paths: ['M7 5l12 7-12 7V5z'] },
  check: { paths: ['M5 12.5l4.5 4.5L19 7.5'] },
  minus: { paths: ['M6 12h12'] },
  alert: { paths: ['M12 4l9 16H3l9-16z', 'M12 10v4.5', 'M12 17.2v.3'] },
  edit: { paths: ['M4 20h4l10-10-4-4L4 16v4z', 'M13 7l4 4'] },
  copy: {
    paths: [
      'M10 9h9a1 1 0 0 1 1 1v9a1 1 0 0 1-1 1h-9a1 1 0 0 1-1-1v-9a1 1 0 0 1 1-1z',
      'M6 15H5a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1h9a1 1 0 0 1 1 1v1',
    ],
  },
  book: { paths: ['M5 4h12a2 2 0 0 1 2 2v14H7a2 2 0 0 1-2-2V4z', 'M5 18a2 2 0 0 1 2-2h12'] },
  back: { paths: ['M19 12H5', 'M11 6l-6 6 6 6'] },
  pipeline: { paths: ['M7.5 6h9', 'M6 8.5v3a2 2 0 0 0 2 2h8a2 2 0 0 1 2 2v1.5'], circles: [[6, 6, 2], [18, 18, 2]] },
} satisfies Record<string, Shape>

export type IconName = keyof typeof shapes
</script>

<script setup lang="ts">
import { computed } from 'vue'

const props = withDefaults(defineProps<{ name: IconName; size?: number }>(), { size: 20 })
const shape = computed<Shape>(() => shapes[props.name])
</script>

<template>
  <!-- Decorative: the control around it carries the name. -->
  <svg
    class="icon"
    :width="size"
    :height="size"
    viewBox="0 0 24 24"
    fill="none"
    stroke="currentColor"
    stroke-width="1.75"
    stroke-linecap="round"
    stroke-linejoin="round"
    aria-hidden="true"
    focusable="false"
  >
    <path v-for="d in shape.paths" :key="d" :d="d" />
    <circle v-for="c in shape.circles ?? []" :key="c.join()" :cx="c[0]" :cy="c[1]" :r="c[2]" />
  </svg>
</template>
