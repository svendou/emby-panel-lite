<script setup>
import {modes} from '../decisions'
import {useId} from 'vue'
import Icon from './Icon.vue'
const mode=defineModel()
defineProps({disabled:Boolean})
const name=useId()
</script>
<template>
  <fieldset :disabled="disabled">
    <legend>线路策略</legend>
    <div class="segments strategy">
      <label v-for="(title,k) in modes" :key="k">
        <input type="radio" v-model="mode" :name="name" :value="k">
        <span><Icon v-if="mode===k" name="check"/>{{title}}</span>
      </label>
    </div>
  </fieldset>
</template>
<style scoped>
.segments{padding:3px;gap:2px}
.segments span{height:37px;white-space:nowrap}
fieldset{container-type:inline-size}
@container(max-width:308px){.segments svg{display:none}.segments span{font-size:13px}}
</style>