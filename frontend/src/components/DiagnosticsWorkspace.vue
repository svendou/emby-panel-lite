<script setup>
import {ref} from 'vue'
import RoutingPanel from './RoutingPanel.vue'
import PlaybackDiagnostics from './PlaybackDiagnostics.vue'
import Icon from './Icon.vue'

defineProps({api:Function,nodes:Array})
defineEmits(['manage'])
const watching=ref(false)
</script>

<template>
  <div class="diagnostics">
    <div class="diag-switch" role="group" aria-label="选择诊断工具">
      <button :aria-pressed="!watching" @click="watching=false"><Icon name="route"/>智能分流</button>
      <button :aria-pressed="watching" @click="watching=true"><Icon name="activity"/>实时观察</button>
    </div>
    <div :class="{'diag-hidden':watching}">
      <RoutingPanel :api="api" @manage="$emit('manage')"/>
    </div>
    <div :class="{'diag-hidden':!watching}">
      <PlaybackDiagnostics :api="api" :nodes="nodes"/>
    </div>
  </div>
</template>

<style>
.diagnostics {
  display:grid;grid-template-columns:minmax(0,1.08fr) minmax(0,1fr);
  align-items:start;gap:20px;--inset:clamp(18px,1.85vw,26px)
}
.diag-switch {display:none}
.diag-card {padding:var(--inset);min-height:400px;display:flex;flex-direction:column}
.diag-card :is(p,summary,button) {font-size:14px}
.diag-card summary {cursor:pointer}
.diag-card summary:focus-visible {outline:2px solid var(--gold);outline-offset:3px}
.diag-head,.diag-toolbar {display:flex;align-items:center;justify-content:space-between;gap:8px}
.diag-head h2 {display:flex;align-items:center;gap:10px;font-size:20px;letter-spacing:-.02em}
.diag-head h2 svg {color:var(--gold);width:21px;height:21px}
.diag-head .icon {color:var(--muted);border:1px solid var(--line);border-radius:50%}
.diag-head .icon:hover {color:var(--ink)}
.diag-toolbar {
  margin-top:18px;padding-bottom:18px;border-bottom:1px solid var(--line);
  font-size:14px;color:var(--muted);min-height:63px
}
.diag-card [role=alert] {margin-block:12px}
.diag-center {flex:1;display:grid;place-content:center;text-align:center;justify-items:center;gap:8px;padding:24px 0 14px}
.diag-center p {max-width:24em;line-height:1.7}
.diag-loading {height:190px;margin-top:20px;border-radius:14px;background:linear-gradient(var(--subtle) 44px,transparent 44px 60px,var(--subtle) 60px)}
@media(max-width:900px){
  .diagnostics {grid-template-columns:minmax(0,1fr);gap:14px}
  .diag-hidden {display:none}
  .diag-switch {display:grid;grid-template-columns:1fr 1fr;border-radius:14px;background:var(--field);padding:4px;border:1px solid var(--line)}
  .diag-switch [aria-pressed=true] {color:var(--gold);background:#eed5a915;border-color:#eed5a931;box-shadow:var(--shine)}
}
@media(max-width:460px){
  .diagnostics {--inset:16px}
  .diag-card {min-height:356px}
  .diag-toolbar {margin-top:14px;padding-bottom:14px;flex-wrap:wrap}
  .diag-head h2 {font-size:18px;gap:7px}
  .diag-switch button {padding-inline:4px}
}
</style>
