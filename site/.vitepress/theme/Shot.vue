<script setup lang="ts">
// Adapted from the sibling project go-playhead's site (Apache-2.0, same author).
import { computed } from 'vue';
import { withBase } from 'vitepress';

// A screenshot from public/screenshots: a capture of the real web app running `foreman demo` with its scripted model
// (scripts/take-shots.mjs). They show the app's default dark theme in both site themes; names that end in "-light"
// show its light theme. Names that start with "phone-" are 390 px wide captures (taken at 2x) and are shown narrow.
const props = defineProps<{ name: string; alt: string; caption?: string }>();
const phone = computed(() => props.name.startsWith('phone-'));
const src = computed(() => withBase(`/screenshots/${props.name}.png`));
</script>

<template>
  <figure class="foreman-shot" :class="{ 'foreman-shot-phone': phone }">
    <a :href="src" target="_blank" rel="noopener" :title="`${caption ?? alt} (full size)`">
      <img :src="src" :alt="alt" loading="lazy" :width="phone ? 780 : 1440" :height="phone ? 1328 : 900" />
    </a>
    <figcaption v-if="caption">{{ caption }}</figcaption>
  </figure>
</template>
