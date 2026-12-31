<script setup>
import {computed} from 'vue'
import {reason} from '../decisions'
import {mediaRoute} from '../history'
const props=defineProps({decision:{type:Object,required:true}})
const facts=computed(()=>props.decision.Facts)
const average=v=>v.Count?v.Average+' 分 · '+v.Count+' 次':'暂无样本'
</script>

<template>
  <section class="explain" aria-label="选路依据">
    <header>选路结果 <strong :class="mediaRoute(decision.Route).tone">{{mediaRoute(decision.Route).label}}</strong></header>
    <ol>
      <li v-for="(step,i) in decision.Steps" :key="i">{{reason[step]||step}}</li>
    </ol>
    <dl>
      <div><dt>达标线</dt><dd>{{facts.Threshold}} 分</dd></div>
      <div><dt>直连均分</dt><dd>{{average(facts.Direct)}}</dd></div>
      <div><dt>VPS 均分</dt><dd>{{average(facts.Relay)}}</dd></div>
      <div><dt>上行负载</dt><dd>{{facts.Upload}}<template v-if="facts.Capacity"> / {{facts.Capacity}}</template> Mbps</dd></div>
      <div v-if="facts.Health"><dt>近 30 分钟直连异常</dt><dd>{{facts.Health.Failed}} / {{facts.Health.Direct}} 台</dd></div>
      <div v-if="facts.Health"><dt>近 30 分钟 VPS 达标</dt><dd>{{facts.Health.Healthy}} / {{facts.Health.Relay}} 台</dd></div>
      <div v-if="facts.Verified"><dt>同组中转改善率</dt><dd>{{Math.round(facts.Helped/facts.Verified*100)}}% · {{facts.Helped}} / {{facts.Verified}}</dd></div>
      <div v-if="facts.Reserved"><dt>起播预留</dt><dd>{{Number(facts.Reserved.toFixed(2))}} Mbps</dd></div>
      <div v-if="facts.Period"><dt>时段学习</dt><dd>{{facts.Period.Span}} 小时 · {{facts.Period.Days?facts.Period.Rate+'% 异常':'暂无样本'}}</dd></div>
      <div v-if="facts.NetworkMode && facts.NetworkMode!=='auto'"><dt>网络策略</dt><dd>{{facts.NetworkMode==='vps'?'固定 VPS':'固定直连'}}</dd></div>
    </dl>
  </section>
</template>
<style scoped>
.explain {padding:18px;margin:6px 0 16px;border:1px solid var(--line);border-radius:14px;background:var(--subtle);font-size:14px}
header {display:flex;align-items:center;gap:12px;font-weight:600}
strong {font-size:19px}
ol {list-style:none;display:flex;gap:8px 14px;flex-wrap:wrap;margin:12px 0 16px;padding:0}
li {display:flex;align-items:center;gap:10px}
li::before {content:'';width:7px;height:7px;background:var(--gold);border-radius:50%;flex:none}
dl {display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:14px;padding-top:14px;border-top:1px solid var(--line)}
dl div {display:grid;gap:4px;border:none;padding:0;overflow-wrap:anywhere}
dd {font-weight:600}
@media(max-width:780px){dl{grid-template-columns:1fr 1fr}.explain{padding:14px}}
</style>
