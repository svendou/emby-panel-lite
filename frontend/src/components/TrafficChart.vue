<script setup>
import {computed,ref,watch,useId,onMounted,onUnmounted} from 'vue'
import PanelSelect from './PanelSelect.vue'
import Icon from './Icon.vue'

const props=defineProps({traffic:Object,overview:Boolean,size:Function})
defineEmits(['details'])
const period=ref('today'),resolution=ref(5),pointer=ref(null),canvas=ref(null),width=ref(640)
const gradient=useId()
const today=computed(()=>period.value==='today')
const choices=[{label:'5 分钟',value:5},{label:'1 小时',value:60}]
const minutes=computed(()=>props.traffic.intervals?.length?resolution.value:60)
const divisions=computed(()=>today.value?1440/minutes.value:6)
const clock=m=>String(Math.floor(m/60)).padStart(2,'0')+':'+String(m%60).padStart(2,'0')
const series=computed(()=>{
 if(!today.value)return (props.traffic.daily||[]).map(d=>({value:d.gb,label:d.date.slice(5).replace('-','/')}))
 const values=minutes.value===5?props.traffic.intervals:props.traffic.hourly
 return (values||[]).map((value,i)=>({value,label:clock(i*minutes.value)+'–'+clock((i+1)*minutes.value)}))
})
const active=computed(()=>Math.min(pointer.value??series.value.length-1,series.value.length-1))
const selected=computed(()=>series.value[active.value])
const labels=computed(()=>{
 const narrow=width.value<510
 if(today.value)return (narrow?[0,6,12,18,24]:[0,3,6,9,12,15,18,21,24]).map(h=>({i:h*60/minutes.value,text:clock(h*60).slice(0,narrow?2:5)}))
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
const x=i=>left.value+(right.value-left.value)*i/divisions.value
const y=value=>181-162*value/scale.value.max
const line=computed(()=>series.value.map((p,i)=>(i?'L':'M')+x(i)+' '+y(p.value)).join(' '))
const area=computed(()=>line.value+' L'+x(series.value.length-1)+' 181 L'+x(0)+' 181 Z')
function point(e){
 const px=e.clientX-canvas.value.getBoundingClientRect().left
 const i=Math.round((px-left.value)/(right.value-left.value)*divisions.value)
 pointer.value=Math.max(0,Math.min(series.value.length-1,i))
}
function step(e){
 const last=series.value.length-1
 const keys={Home:0,End:last,ArrowLeft:active.value-1,ArrowDown:active.value-1,ArrowRight:active.value+1,ArrowUp:active.value+1}
 if(!Object.hasOwn(keys,e.key))return
 e.preventDefault()
 pointer.value=Math.max(0,Math.min(last,keys[e.key]))
}
watch([period,minutes,()=>props.traffic.daily?.at(-1)?.date],()=>pointer.value=null)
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
       <button v-for="(title,key) in {today:'当天',week:'近七日'}" :key="key" :aria-pressed="period===key" @click="period=key">{{title}}</button>
     </div>
     <button v-if="overview" class="link" @click="$emit('details')">流量详情<Icon name="arrow"/></button>
   </div>
   <div class="line readout">
     <div v-if="selected">{{selected.label}} <strong>{{size(selected.value)}}</strong></div>
     <span v-else>暂无流量记录</span>
     <div class="timeline">
       <span v-if="overview&&today">今日累计 {{traffic.partialToday?'≥ ':''}}{{size(traffic.today)}}</span>
       <span>北京时间</span>
       <PanelSelect v-if="today&&traffic.intervals?.length" v-model="resolution" :options="choices" label="流量统计间隔"/>
       <span v-else-if="today&&selected">每小时</span>
     </div>
   </div>
   <div ref="canvas" class="canvas">
     <svg v-if="selected" :viewBox="'0 0 '+width+' 218'" role="slider" tabindex="0"
       :aria-label="today?'当天每'+minutes+'分钟流量':'近七日每日流量'" aria-valuemin="0" :aria-valuemax="series.length-1"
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
       <circle v-if="today&&minutes===5" :cx="x(active)" :cy="y(selected.value)" r="5" fill="var(--gold)"/>
       <circle v-else v-for="(p,i) in series" :key="i" :cx="x(i)" :cy="y(p.value)" :r="active===i?5:today?2:3" :fill="active===i?'var(--gold)':'var(--surface)'" :stroke="active===i?'var(--gold)':'var(--green)'" stroke-width="2"/>
     </svg>
   </div>
   <p v-if="today&&traffic.partialToday">部分旧记录只有 UTC 日汇总，今日流量和请求数仅含可确认的记录。</p>
   <p v-else-if="today&&traffic.partialRequests">部分旧记录仅保留小时流量，今日请求数仅含有明细的请求。</p>
   <p v-if="!today&&traffic.legacyGB">另有 {{size(traffic.legacyGB)}} 旧记录只保留 UTC 日汇总，无法按北京时间拆分。</p>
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
.readout{min-height:38px;flex-wrap:wrap;gap:8px;font-variant-numeric:tabular-nums}
.timeline{display:flex;flex-wrap:wrap;align-items:center;gap:12px}
.timeline .panel-select{min-height:38px;padding:6px 10px;min-width:100px;font-size:14px;border-radius:10px}
.timeline>span{white-space:nowrap}
strong{color:var(--ink);margin-left:9px;font-size:20px}
.canvas{height:218px;min-width:0}
.canvas svg{width:100%;height:100%;touch-action:pan-y;cursor:crosshair;user-select:none}
.canvas svg:focus-visible{outline:2px solid var(--gold);outline-offset:5px;border-radius:8px}
text{fill:var(--muted);font-size:12px}
@media(max-width:540px){
 .timeline{width:100%;justify-content:space-between;gap:6px}
 .timeline span:first-child:nth-last-child(3){width:100%}
 .period button{padding-inline:8px;min-width:58px}
 .top .link{order:1;padding:0}
 .top:has(.link) .period{order:2;width:100%}
 .top:has(.link) .period button{flex:1}
}
</style>