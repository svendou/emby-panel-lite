<script setup>
import {ref,computed} from 'vue'
import RoutingAnalysis from './RoutingAnalysis.vue'
import RoutingPanel from './RoutingPanel.vue'
import PlaybackDiagnostics from './PlaybackDiagnostics.vue'
import DeviceProfiles from './DeviceProfiles.vue'
import RouteSimulator from './RouteSimulator.vue'
import NetworkPanel from './NetworkPanel.vue'
import BudgetPanel from './BudgetPanel.vue'
import Icon from './Icon.vue'

const props=defineProps({api:Function,nodes:Array,routing:Boolean})
defineEmits(['manage'])
const smart=computed(()=>props.nodes.filter(n=>n.enabled && n.strategy==='smart'))
const tabs=[['overview','分流总览','route'],['analysis','效果分析','trend'],['devices','设备画像','user'],['networks','网络环境','server'],['cost','流量额度','traffic'],['decisions','决策详情','activity'],['simulator','分流模拟器','play']]
const tab=ref('overview'),preset=ref(null)
function simulate(data){
  preset.value=data
  tab.value='simulator'
}
</script>

<template>
  <div class="diagnostics">
    <PlaybackDiagnostics v-if="!routing" :visible="true" :api="api" :nodes="nodes"/>
    <div v-if="routing" class="diag-switch" role="group" aria-label="智能分流工具">
      <button v-for="[key,title,icon] in tabs" :key="key" :aria-pressed="tab===key" @click="tab=key; preset=null"><Icon :name="icon"/>{{title}}</button>
    </div>
    <RoutingPanel v-if="routing && (tab==='overview'||tab==='decisions')" :key="tab" :decisions="tab==='decisions'" visible :api="api" @manage="$emit('manage')" @simulate="simulate"/>
    <RoutingAnalysis v-if="routing && tab==='analysis'" :api="api" :nodes="smart"/>
    <DeviceProfiles v-if="routing && tab==='devices'" :api="api" :nodes="smart" @simulate="simulate"/>
    <NetworkPanel v-if="routing && tab==='networks'" :api="api" :nodes="smart"/>
    <BudgetPanel v-if="routing && tab==='cost'" :api="api"/>
    <RouteSimulator v-if="routing && tab==='simulator'" :api="api" :nodes="smart" :preset="preset" @manage="$emit('manage')"/>
  </div>
</template>

<style>
.diagnostics {
  display:grid;grid-template-columns:minmax(0,1fr);
  align-items:start;gap:20px;--inset:clamp(18px,1.85vw,26px)
}
.diag-switch {width:100%}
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
  .diag-switch {display:grid;grid-template-columns:repeat(7,minmax(0,1fr));border-radius:14px;background:var(--field);padding:4px;border:1px solid var(--line)}
  .diag-switch [aria-pressed=true] {color:var(--gold);background:#eed5a915;border-color:#eed5a931;box-shadow:var(--shine)}
@media(max-width:980px){.diag-switch button{padding-inline:3px}}
@media(max-width:850px){
 .diag-switch{grid-template-columns:repeat(12,minmax(0,1fr))}
 .diag-switch button{grid-column:span 3}
 .diag-switch button:nth-last-child(-n+3){grid-column:span 4}
}
@media(max-width:500px){.diag-switch svg{display:none}.diag-switch button{padding-inline:0;font-size:13px}}
@media(max-width:290px){.diag-switch{grid-template-columns:1fr 1fr}.diag-switch button:nth-child(n){grid-column:auto}}
@media(max-width:460px){
  .diagnostics {--inset:16px}
  .diag-card {min-height:356px}
  .diag-toolbar {margin-top:14px;padding-bottom:14px;flex-wrap:wrap}
  .diag-head h2 {font-size:18px;gap:7px}
  .diag-switch button {padding-inline:4px}
}
</style>
