<script setup>
import {computed,ref,watch,useId,onMounted,onUnmounted} from 'vue'
import Icon from './Icon.vue'

const props=defineProps({traffic:Object,overview:Boolean,size:Function})
defineEmits(['details'])
const period=ref('week'),pointer=ref(null),canvas=ref(null),width=ref(640)
const gradient=useId()
const hours=computed(()=>period.value==='today')
const series=computed(()=>hours.value?(props.traffic.hourly||[]).map((value,i)=>({value,label:String(i).padStart(2,'0')+':00'})):(props.traffic.daily||[]).map(d=>({value:d.gb,label:d.date.slice(5).replace('-','/')})))
const active=computed(()=>Math.min(pointer.value??series.value.length-1,series.value.length-1))
const selected=computed(()=>series.value[active.value])
const labels=computed(()=>{
 const narrow=width.value<510
 if(hours.value)return (narrow?[0,6,12,18,23]:[0,3,6,9,12,15,18,21,23]).map(i=>({i,text:String(i).padStart(2,'0')+(narrow?'':':00')}))
 return series.value.map((p,i)=>({i,text:p.label})).filter(t=>!narrow||t.i%2===0)
})
const scale=computed(()=>{
 const peak=Math.max(0,...series.value.map(p=>p.value))
 const [factor,unit]=peak===0||peak>=1?[1,'GB']:peak>=1/1024?[1024,'MB']:peak>=1/1048576?[1048576,'KB']:[1073741824,'B']
 const raw=(peak*factor||1)/4
 const order=10**Math.floor(Math.log10(raw))
 const step=[1,1.5,2,2.5,3,4,5,6,8,10].find(n=>n*order>=raw)*order
 return {max:4*step/factor,ticks:Array.from({length:5},(_,i)=>Number((i*step).toPrecision(4))+' '+unit)}
})
const left=computed(()=>width.value<510?56:67)
const right=computed(()=>width.value-22)
const x=i=>left.value+(right.value-left.value)*i/(hours.value?23:6)
const y=value=>181-162*value/scale.value.max
const line=computed(()=>series.value.map((p,i)=>(i?'L':'M')+x(i)+' '+y(p.value)).join(' '))
const area=computed(()=>line.value+' L'+x(series.value.length-1)+' 181 L'+x(0)+' 181 Z')
function point(e){
 const px=e.clientX-canvas.value.getBoundingClientRect().left
 const i=Math.round((px-left.value)/(right.value-left.value)*(hours.value?23:6))
 pointer.value=Math.max(0,Math.min(series.value.length-1,i))
}
function step(e){
 const last=series.value.length-1
 const keys={Home:0,End:last,ArrowLeft:active.value-1,ArrowDown:active.value-1,ArrowRight:active.value+1,ArrowUp:active.value+1}
 if(!Object.hasOwn(keys,e.key))return
 e.preventDefault()
 pointer.value=Math.max(0,Math.min(last,keys[e.key]))
}
watch([period,()=>props.traffic.daily?.at(-1)?.date],()=>pointer.value=null)
let observer
onMounted(()=>{
 observer=new ResizeObserver(([entry])=>{if(entry.contentRect.width)width.value=entry.contentRect.width})
 observer.observe(canvas.value)
})
onUnmounted(()=>observer?.disconnect())
</script>

<template>
 <section class="card chart trend">
   <div class="line top">
     <h2>流量趋势</h2>
     <div class="period" role="group" aria-label="统计周期">
       <button v-for="(title,key) in {week:'近七日',today:'当天'}" :key="key" :aria-pressed="period===key" @click="period=key">{{title}}</button>
     </div>
     <button v-if="overview" class="link" @click="$emit('details')">流量详情<Icon name="arrow"/></button>
   </div>
   <div class="line readout">
     <div v-if="selected">{{selected.label}} <strong>{{size(selected.value)}}</strong></div>
     <span v-else>暂无流量记录</span>
     <span>UTC</span>
   </div>
   <div ref="canvas" class="canvas">
     <svg v-if="selected" :viewBox="'0 0 '+width+' 218'" role="slider" tabindex="0"
       :aria-label="hours?'当天每小时流量':'近七日每日流量'" aria-valuemin="0" :aria-valuemax="series.length-1"
       :aria-valuenow="active" :aria-valuetext="selected.label+' '+size(selected.value)"
       @keydown="step" @pointermove="point" @pointerdown="point"
       @pointerleave="$event.pointerType==='mouse' && (pointer=null)" @blur="pointer=null">
       <defs>
         <linearGradient :id="gradient" x1="0" y1="0" x2="0" y2="1">
           <stop offset="0" stop-color="var(--green)" stop-opacity=".24"/>
           <stop offset="1" stop-color="var(--green)" stop-opacity=".015"/>
         </linearGradient>
       </defs>
       <g v-for="(label,i) in scale.ticks" :key="i">
         <line :x1="left" :x2="right" :y1="181-40.5*i" :y2="181-40.5*i" stroke="var(--line)" :stroke-dasharray="i?'4 5':'none'"/>
         <text x="0" :y="185-40.5*i">{{label}}</text>
       </g>
       <text v-for="tick in labels" :key="tick.i" :x="x(tick.i)" y="209" text-anchor="middle">{{tick.text}}</text>
       <path :d="area" :fill="'url(#'+gradient+')'"/>
       <path :d="line" fill="none" stroke="var(--green)" stroke-width="2.5" stroke-linejoin="round" stroke-linecap="round"/>
       <line :x1="x(active)" :x2="x(active)" y1="14" y2="181" stroke="var(--gold)" stroke-dasharray="3 4" opacity=".55"/>
       <circle v-for="(p,i) in series" :key="i" :cx="x(i)" :cy="y(p.value)" :r="active===i?5:hours?2:3" :fill="active===i?'var(--gold)':'var(--surface)'" :stroke="active===i?'var(--gold)':'var(--green)'" stroke-width="2"/>
     </svg>
   </div>
   <p v-if="hours&&traffic.unassigned">另有 {{size(traffic.unassigned)}} 仅计入当天总量，缺少小时明细。</p>
 </section>
</template>
<style scoped>
.trend{grid-template-columns:minmax(0,1fr);gap:12px}
.top{flex-wrap:wrap;justify-content:flex-start}
.top h2{margin-right:auto}
.period{display:flex;gap:3px;border-radius:12px;background:var(--field);padding:3px;border:1px solid var(--line)}
.period button{min-width:76px;min-height:36px;border-radius:9px}
.period [aria-pressed=true]{background:#eed5a914;color:var(--gold);border-color:#eed5a94a}
.readout,.trend p{font-size:14px;color:var(--muted)}
.readout{min-height:32px}
strong{color:var(--ink);margin-left:9px;font-size:20px}
.canvas{height:218px;min-width:0}
.canvas svg{width:100%;height:100%;touch-action:pan-y;cursor:crosshair;user-select:none}
.canvas svg:focus-visible{outline:2px solid var(--gold);outline-offset:5px;border-radius:8px}
text{fill:var(--muted);font-size:12px}
@media(max-width:540px){
 .period button{padding-inline:8px;min-width:58px}
 .top .link{order:1;padding:0}
 .top:has(.link) .period{order:2;width:100%}
 .top:has(.link) .period button{flex:1}
}
</style>