<script setup>
defineProps({name: {type: String, required: true}})
const paths = {
  trend: 'M3 4v16h18M6 15l5-6 4 3 6-8m-5 0h5v5',
  route: 'M5 17v-6a5 5 0 0 1 5-5h10m-4-4 4 4-4 4M5 12c0 4 4 6 8 6h7m-4-4 4 4-4 4M2 19a3 3 0 1 0 6 0 3 3 0 1 0-6 0',
  down: 'm6 9 6 6 6-6',
  more: 'M5 12h.1M12 12h.1M19 12h.1',
  play: 'M6 4l13 8-13 8z',
  stop: 'M5 5h14v14H5z',
  refresh: 'M20 10a8.2 8.2 0 0 0-14-4L3 9m0-5v5h5m-4 5a8.2 8.2 0 0 0 14 4l3-3m0 5v-5h-5',
  add: 'M12 5v14M5 12h14',
  close: 'M6 6l12 12M6 18 18 6',
  copy: 'M9 9h11v12H9zM15 6V3H4v12h2',
  link: 'M9 15l6-6M8 10l-3 3a4.2 4.2 0 0 0 6 6l3-3m-4-8 3-3a4.2 4.2 0 0 1 6 6l-3 3',
  server: 'M3 4h18v6H3zM3 14h18v6H3zM7 7h1m-1 10h1',
  activity: 'M2 12h5l3-8 4 16 3-8h5',
  traffic: 'M6 17v-6m6 6V4m6 13V8M3 21h18',
  arrow: 'M5 12h14m-6-6 6 6-6 6',
  check: 'M5 12l4 4 10-10',
  user: 'M16 8a4 4 0 1 1-8 0 4 4 0 1 1 8 0ZM4 21a8 7 0 0 1 16 0',
  exit: 'M10 4H4v16h6m-1-8h12m-5-5 5 5-5 5',
  lock: 'M5 10h14v11H5zM8 10V7a4 4 0 0 1 8 0v3m-4 4v3',
  download: 'M12 3v12m-5-5 5 5 5-5M4 16v4h16v-4',
  database: 'M4 6a8 3 0 1 0 16 0 8 3 0 0 0-16 0Zm0 0v12a8 3 0 0 0 16 0V6M4 12a8 3 0 0 0 16 0',
}
</script>

<template>
  <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor"
       stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
    <path :d="paths[name]" />
  </svg>
</template>
