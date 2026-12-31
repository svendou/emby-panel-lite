<script setup>
import {currentSlot,zoneLabel} from '../viewZone'
import {ref,computed,watch} from 'vue'
import Icon from './Icon.vue'
const props=defineProps({api:Function,node:Number,group:Object})
const emit=defineEmits(['simulate'])
const open=ref(false),slots=ref([]),error=ref('')
const chosen=ref(currentSlot()/2)
const current=computed(()=>slots.value[chosen.value])
watch([open,()=>props.group.Key],async ([visible,key],_,cleanup)=>{
 if(!visible)return
 let valid=true
 cleanup(()=>valid=false)
 slots.value=[]
 error.value=''
 try{
  const data=await props.api('/api/routing/periods?node='+props.node+'&key='+encodeURIComponent(key))
  if(valid)slots.value=data
 }catch(e){if(valid)error.value=e.message}
})
const stamp=h=>String(h).padStart(2,'0')
const status=p=>p.Risk?'高风险':p.Recovered?'已恢复':!p.Days?'暂无样本':p.Count<5||p.Days<2||p.Shared&&!p.Diverse&&p.Rate>15?'学习中':'正常'
</script>
<template>
  <section class="periods">
    <button class="toggle" type="button" :aria-expanded="open" @click="open=!open">
      <Icon name="activity"/>动态时段学习<Icon name="down"/>
    </button>
    <template v-if="open">
      <p v-if="error" role="alert">{{error}}</p>
      <div v-else-if="!current" class="diag-loading"></div>
      <template v-else>
        <div class="line"><b>近 30 天 · {{zoneLabel}}</b><span>{{current.Shared?'同源直连异常率':'直连异常率'}}</span></div>
        <div class="hours">
          <button v-for="(p,i) in slots" :key="i" :aria-pressed="chosen===i" :class="{risk:p.Risk}" :aria-label="p.Hour+' 至 '+(p.Hour+2)+' 时 '+status(p)" @click="chosen=i">
            <b>{{p.Days?p.Rate+'%':'—'}}</b><span>{{stamp(p.Hour)}} 时</span>
          </button>
        </div>
        <div class="line">
          <span>{{stamp(current.Hour)}}–{{stamp(current.Hour+2)}} 时 · {{status(current)}} · {{current.Days}} 天 · 参考 {{current.Span}} 小时</span>
          <button class="link" @click="emit('simulate',current.Hour)">模拟此时段 <Icon name="arrow"/></button>
        </div>
      </template>
    </template>
  </section>
</template>
<style scoped>
.periods{border-block:1px solid var(--line);padding:5px 0;color:var(--muted);font-size:14px}
.toggle{padding-left:0;color:var(--ink)}
.toggle[aria-expanded=true] svg:last-child{transform:rotate(180deg)}
.hours{display:grid;grid-template-columns:repeat(12,minmax(0,1fr));gap:6px;margin:14px 0}
.hours button{display:grid;gap:5px;background:var(--field);padding:10px 0}
.hours b{color:var(--green)}
.hours .risk b{color:var(--danger)}
.hours [aria-pressed=true]{border-color:var(--gold);color:var(--gold)}
.line{flex-wrap:wrap}
@media(max-width:980px){.hours{grid-template-columns:repeat(6,minmax(0,1fr))}}
@media(max-width:560px){.hours{grid-template-columns:repeat(3,minmax(0,1fr))}}
</style>