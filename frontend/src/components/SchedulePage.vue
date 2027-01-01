<script setup>
import {computed,onUnmounted,ref} from 'vue'
import {zoneLabel,viewClock} from '../viewZone'
import {timeline,clock,weekdays} from '../schedule'
import {playback} from '../playback'
import Icon from './Icon.vue'
const props=defineProps({nodes:Array})
defineEmits(['configure','manage'])
const now=ref(viewClock())
const timer=setInterval(()=>now.value=viewClock(),1000)
onUnmounted(()=>clearInterval(timer))
const day=ref(0)
const chosen=computed(()=>day.value||now.value.day)
const rows=computed(()=>props.nodes.map(node=>{
  const scheduled=node.strategy==='schedule'
  const rules=node.schedule||[]
  const spans=scheduled?timeline(rules,chosen.value):node.strategy==='vps'?[[0,1440]]:[]
  const relay=scheduled?timeline(rules,now.value.day).some(([a,b])=>a<=now.value.minute&&now.value.minute<b):node.strategy==='vps'
  return {node,spans,scheduled,relay}
}))
const pc=n=>n/14.4+'%'
</script>
<template>
  <section class="card plans" aria-label="每周时间表">
    <div class="heading">
      <h2><Icon name="route"/>每周时间表</h2>
      <span>{{zoneLabel}} · 周{{weekdays[now.day-1]}} {{clock(now.minute)}}</span>
    </div>
    <div class="days" role="group" aria-label="查看星期">
      <button v-for="(name,i) in weekdays" :key="i" :aria-pressed="chosen===i+1" @click="day=now.day===i+1?0:i+1">周{{name}}</button>
    </div>
    <div class="legend"><span>直连</span><span>VPS 中转</span><button v-if="day" class="link" @click="day=0">回到今天</button></div>
    <article v-for="{node:n,spans,scheduled,relay} in rows" :key="n.id">
      <div class="identity">
        <h3>{{n.name}}</h3>
        <span>{{playback[n.strategy]}}</span>
        <b :class="n.enabled?(relay?'warning':'online'):''">{{!n.enabled?'节点已暂停':relay?'当前 VPS':'当前直连'}}</b>
      </div>
      <div class="scale">
        <div class="ticks"><span v-for="h in ['00','06','12','18','24']" :key="h">{{h}}</span></div>
        <div class="track" aria-hidden="true">
          <i v-for="([a,b],i) in spans" :key="i" :style="{left:pc(a),width:pc(b-a)}"></i>
          <em v-if="chosen===now.day" :style="{left:pc(now.minute)}"></em>
        </div>
        <div class="periods">
          <span v-if="!spans.length">全天直连</span>
          <span v-else-if="!scheduled">全天 VPS</span>
          <span v-else v-for="([a,b],i) in spans" :key="i">VPS {{clock(a)}}–{{clock(b)}}</span>
        </div>
      </div>
      <button class="soft" @click="$emit('configure',n)">{{scheduled?'编辑时段':'设置分流'}}</button>
    </article>
    <div v-if="!nodes.length" class="diag-center">
      <h3>暂无节点</h3><button class="link" @click="$emit('manage')">添加节点<Icon name="arrow"/></button>
    </div>
  </section>
</template>
<style scoped>
.plans {padding:clamp(16px,2vw,28px);font-size:14px;color:var(--muted)}
.heading,h2,.legend,.identity,.periods,.ticks {display:flex;align-items:center;gap:10px;flex-wrap:wrap}
.heading,.ticks {justify-content:space-between}
h2,h3 {color:var(--ink);overflow-wrap:anywhere}
h2 svg {color:var(--gold)}
.days {display:grid;grid-template-columns:repeat(7,minmax(0,1fr));gap:4px;padding:4px;margin-top:22px;background:var(--field);border:1px solid var(--line);border-radius:14px}
.days button {min-height:44px;padding-inline:0}
.days [aria-pressed=true] {background:#eed5a917;color:var(--gold);border-color:#eed5a940;box-shadow:var(--shine)}
.legend {height:60px;gap:18px}
.legend span::before {content:"";display:inline-block;width:10px;height:10px;border-radius:3px;margin-right:8px;background:var(--green)}
.legend span+span::before {background:var(--gold)}
.legend button {margin-left:auto}
article {display:grid;grid-template-columns:minmax(175px,1fr) minmax(0,2.8fr) auto;gap:clamp(16px,3vw,42px);align-items:center;padding:24px 0;border-top:1px solid var(--line)}
article:last-child {padding-bottom:8px}
.identity h3 {width:100%;font-size:17px}
.ticks {font-size:13px}
.track {height:16px;position:relative;border-radius:6px;background:var(--green);margin:8px 0 12px;box-shadow:var(--shine)}
.track i {position:absolute;inset-block:0;background:var(--gold);border-radius:4px}
.track em {position:absolute;inset-block:-4px;width:3px;background:var(--field);box-shadow:0 0 0 1px var(--ink);border-radius:2px}
.periods {gap:4px 16px;color:var(--ink)}
@media(max-width:760px){
  article {grid-template-columns:minmax(0,1fr) auto;gap:16px 8px;padding-block:18px}
  .scale {grid-area:2/1/3/3}
  .identity {gap:4px 10px}
  .soft {padding-inline:11px}
}
@media(max-width:400px){.days{gap:0;padding:2px}.days button{font-size:13px}.legend{gap:12px}.legend button{padding-inline:0}}
</style>
