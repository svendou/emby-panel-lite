<script setup>
import {computed,ref,watch,onUnmounted} from 'vue'
import Icon from './Icon.vue'
import PanelSelect from './PanelSelect.vue'
import {mediaRoute} from '../history'
import {band} from '../decisions'

const props=defineProps({api:Function,node:Number,slot:Number,revision:Number,load:Object})
const windows={'24h':'近 24 小时','7d':'近 7 天','30d':'近 30 天'}
const periods=ref(Array.from({length:5},()=>({Name:'—'})))
const rates={low:'低',medium:'中',high:'高',ultra:'超高'}
const columns=computed(()=>data.value?.Bands??Object.keys(rates))
const ranges={low:'< 20',medium:'20–50',high:'> 50 至 80',ultra:'> 80'}
const routes=['direct','vps']
const period=ref('7d'),source=ref(''),route=ref('direct')
const data=ref(null),error=ref(''),sources=ref([]),selection=ref(null)
const options=computed(()=>[{value:'',label:'全部片源'},...sources.value.map(s=>({value:s,label:'片源 · '+s.slice(0,8)}))])
let generation=0,timer
async function update(clear=false){
  const seq=++generation
  clearTimeout(timer)
  if(clear){data.value=null;error.value='';selection.value=null}
  try{
    const params=new URLSearchParams({node:props.node,source:source.value,period:period.value})
    const result=await props.api('/api/routing/quality?'+params)
    if(seq!==generation)return
    // A shorter window can have no plays from the selected source.
    sources.value=[...new Set([...result.Sources,...(source.value?[source.value]:[])])]
    periods.value=result.Windows
    data.value=result
    error.value=''
  }catch(e){
    if(seq===generation){error.value=e.message;data.value=null}
  }finally{
    if(seq===generation)timer=setTimeout(refresh,60000)
  }
}
function refresh(){
  if(!document.hidden)update()
}

watch(()=>props.node,()=>{source.value='';sources.value=[]},{flush:'sync'})
watch([()=>props.node,period,source,()=>props.slot,()=>props.revision],()=>update(true),{immediate:true})
document.addEventListener('visibilitychange',refresh)
onUnmounted(()=>{generation++;clearTimeout(timer);document.removeEventListener('visibilitychange',refresh)})
const lines=computed(()=>data.value?.Lines)
const activeSlot=computed(()=>data.value?.Slot??props.slot)
const current=computed(()=>Math.max(0,periods.value.findIndex(w=>activeSlot.value>=w.Start&&activeSlot.value<w.End)))
const hour=h=>h==null?'—':String(h).padStart(2,'0')
const span=(start,end)=>hour(start)+':00–'+hour(end)+':00'
const ratio=(n,d)=>d?Math.round(n/d*100)+'%':'—'
const mean=c=>c?.Scored?Number((c.Score/c.Scored).toFixed(1)):'—'
const target=c=>c?.Targets&&c.Targets===c.Scored?Number((c.Target/c.Targets).toFixed(1)):'—'
const state=c=>target(c)==='—'?'':c.Score>=c.Target?'pass':'miss'
const cell=(i,key)=>lines.value?.[route.value].Periods[i][key]
const active=computed(()=>{
  if(selection.value)return selection.value
  for(const i of [current.value,...periods.value.keys()]){
    for(const key of columns.value)if(cell(i,key)?.Scored)return [i,key]
  }
  return [current.value,'low']
})
const detail=computed(()=>{
  const [i,key]=active.value,c=cell(i,key)
  return [periods.value[i].Name+' · '+band[key],(c?.Plays||0)+' 次播放',(c?.Scored||0)+' 次评分',
    ...(c?.Scored?['平均达标线 '+target(c),{pass:'均分达标',miss:'均分未达标','':'门槛未知'}[state(c)]]:[])]
})
function select(i,key){selection.value=[i,key]}
function navigate(event,i,key){
  const keys=columns.value,j=keys.indexOf(key)
  const move={ArrowLeft:-1,ArrowRight:1,ArrowUp:-keys.length,ArrowDown:keys.length}[event.key]
  if(!move)return
  event.preventDefault()
  if(move===-1&&j===0||move===1&&j===keys.length-1)return
  const buttons=event.target.closest('table').querySelectorAll('button')
  buttons[i*keys.length+j+move]?.focus()
}
const advice={
  few_direct:['样本不足','直连评分不足 3 次'],few_relay:['样本不足','VPS 评分不足 3 次'],
  qualified:['直连','直连已达标'],better:['VPS','达标且领先至少 10 分'],
  below:['暂不推荐','两线均未达标'],close:['暂不推荐','VPS 领先不足 10 分'],
  devices:['样本不足','可比较设备不足'],no_target:['暂不推荐','缺少历史达标线'],
  unknown_source:['样本不足','片源未确认'],node:['—',''],source:['—','']
}
const scopePrompt=computed(()=>({node:'请选择单个节点',source:'请选择单个片源'})[data.value?.Advice.low])
const currentRows=computed(()=>columns.value.map(key=>{
  const reason=data.value?.Advice[key]
  const [label,note]=advice[reason]||['—','—']
  return {key,reason,label,note,d:lines.value?.direct.Current[key],v:lines.value?.vps.Current[key]}
}))
</script>

<template>
  <section class="quality" aria-label="线路质量" :aria-busy="!data&&!error">
    <div class="filters">
      <h3>线路质量</h3>
      <PanelSelect v-if="node" v-model="source" :options="options" label="质量统计片源"/>
      <div class="toggle" role="group" aria-label="质量统计周期">
        <button v-for="(name,key) in windows" :key="key" :aria-pressed="key===period" @click="period=key">{{name}}</button>
      </div>
    </div>
    <p v-if="error" role="alert">{{error}} <button class="link" @click="update(true)">重试</button></p>
    <div class="totals">
      <div v-for="r in routes" :key="r" class="total" :class="r">
        <div class="metric"><b>{{mediaRoute(r).label}}</b><strong>{{mean(lines?.[r].Total)}}</strong>实测均分</div>
        <div class="facts">
          <span>播放 {{lines?.[r].Total.Plays??'—'}}</span>
          <span>评分 {{lines?.[r].Total.Scored??'—'}}</span>
          <span>达标率 {{ratio(lines?.[r].Total.Passed,lines?.[r].Total.Targets)}}</span>
        </div>
        <div class="facts">
          <span>完播 {{lines?.[r].Total.Completed??'—'}}</span>
          <span>异常 {{lines?.[r].Total.Bad??'—'}} · {{ratio(lines?.[r].Total.Bad,lines?.[r].Total.Plays)}}</span>
          <span>快速重播 {{lines?.[r].Total.Replays??'—'}}</span>
        </div>
      </div>
      <div class="total upload" v-if="load">
        <div class="metric"><b>全站上行</b><strong>{{load.mbps.toFixed(1)}}</strong>Mbps</div>
        <div class="facts">VPS · 近 10 秒均值</div>
        <div class="facts"><span>请求 {{load.streams}}</span><span v-if="load.capacity">容量 {{load.capacity}} Mbps</span></div>
      </div>
    </div>
    <div class="compare">
      <section>
        <div class="head">
          <h3>时段质量</h3>
          <div class="toggle" role="group" aria-label="时段质量线路">
            <button v-for="r in routes" :key="r" :aria-pressed="route===r" @click="route=r">{{mediaRoute(r).label}}</button>
          </div>
        </div>
        <table class="matrix" :aria-label="mediaRoute(route).label+'实测均分'">
          <thead><tr><th>时段</th><th v-for="key in columns" :key="key" :title="ranges[key]+' Mbps'">{{rates[key]}}<span>码率</span></th></tr></thead>
          <tbody><tr v-for="({Name:name,Start:from,End:to},i) in periods" :key="i" :class="{now:i===current}">
            <th scope="row">{{name}} <time>{{hour(from)}}–{{hour(to)}} 时</time></th>
            <td v-for="key in columns" :key="key">
              <button :class="state(cell(i,key))" :aria-pressed="active[0]===i&&active[1]===key"
                :aria-label="[name,band[key],mean(cell(i,key)),(cell(i,key)?.Scored||0)+' 次评分'].join(' ')"
                @keydown="navigate($event,i,key)" @focus="select(i,key)" @click="select(i,key)">
                {{mean(cell(i,key))}}
              </button>
            </td>
          </tr></tbody>
        </table>
        <div class="detail" aria-live="polite"><span v-for="item in detail" :key="item">{{item}}</span></div>
      </section>
      <section class="suggest">
        <div class="head"><h3>当前时段建议</h3><time>{{span(activeSlot,activeSlot+2)}}</time></div>
        <table aria-label="按码率查看当前时段建议">
          <thead><tr><th>码率</th><th>直连</th><th>VPS</th><th>建议</th></tr></thead>
          <tbody><tr v-for="r in currentRows" :key="r.key">
            <th scope="row">{{rates[r.key]}}</th>
            <td v-for="(c,j) in [r.d,r.v]" :key="j">{{mean(c)}}<span>{{c?.Scored||0}} 次</span></td>
            <td><b :class="r.reason">{{r.label}}</b><span>{{r.note}}</span></td>
          </tr></tbody>
        </table>
        <p v-if="scopePrompt">{{scopePrompt}}，查看对应的线路建议。</p>
        <p v-else>仅供参考，实际选路还会考虑设备、网络和重播情况。</p>
      </section>
    </div>
    <details class="rules">
      <summary>统计口径与码率范围 <Icon name="down"/></summary>
      <p>按起播时间统计已结束且线路明确的播放。近 7 天和近 30 天包含今天。仅记录和临时评分不计入均分，未知码率只计入线路汇总。没有评分时显示「—」。</p>
      <p>低码率低于 20 Mbps，中码率 20 至 50 Mbps，高码率超过 50 至 80 Mbps，超高码率超过 80 Mbps。点击分数可查看样本。绿色表示均分达到这批评分的平均达标线，橙色表示未达到。达标率按每次评分当时的达标线计算。</p>
      <p>早晚高峰仅表示时间。建议只比较单节点、单片源在当前两小时段的历史实测分。直连至少 3 次评分且均分达标时优先直连。否则，两线各需 3 次评分，跨设备比较时各需至少 2 台设备。VPS 达标且领先至少 10 分才建议中转。</p>
      <p>升级后逐步积累，最多保留 30 天、10 万条。周期和片源仅影响线路质量，全站上行、分流有效率及播放列表另行统计。</p>
    </details>
  </section>
</template>
<style scoped>
.quality {font-size:14px;container-type:inline-size;color:var(--muted)}
.filters,.head,.metric,.facts,.toggle,.detail,.rules summary {display:flex;align-items:center}
.filters {gap:10px;flex-wrap:wrap;margin:18px 0 14px}
.filters h3 {margin-right:auto}
h3,th[scope],.metric b,.metric strong,.detail span:first-child {color:var(--ink)}
.filters :deep(.panel-select) {width:182px;min-height:42px}
.toggle {padding:3px;background:var(--field);border:1px solid var(--line);border-radius:12px}
.toggle button {min-height:34px;padding:4px 12px;flex:1;border-radius:9px}
.toggle [aria-pressed=true] {background:#edd5a917;color:var(--gold);box-shadow:var(--shine)}
.totals {display:grid;grid-template-columns:1.22fr 1.22fr 1fr;gap:12px}
.total {padding:16px 18px;border-radius:16px;border:1px solid var(--line);box-shadow:var(--shine);background:linear-gradient(132deg,var(--tint,var(--subtle)),transparent 95%),var(--subtle)}
.direct {--tint:#57d6b214}
.vps {--tint:#e9b96a14}
.metric {gap:8px;flex-wrap:wrap}
.metric b {font-size:16px;margin-right:auto}
.metric strong {font-size:26px;line-height:1.25;letter-spacing:-.025em}
.direct b,.qualified,.matrix .pass {color:var(--green)}
.vps b,.better,.matrix .miss {color:var(--gold)}
.facts,.detail {gap:4px 14px;flex-wrap:wrap;margin-top:8px;font-size:13px}
.facts span,.detail span {white-space:nowrap}
.compare {display:grid;grid-template-columns:1.13fr 1fr;gap:clamp(24px,3cqw,38px);margin:24px 0 12px}
.compare>section {min-width:0}
.head {justify-content:space-between;margin-bottom:6px;min-height:42px;gap:6px;flex-wrap:wrap}
.head button {padding-inline:18px}
.head time,.rules summary {color:var(--gold)}
table {width:100%;border-spacing:0;text-align:center;font-size:14px}
th,td {font-weight:400;padding:0}
th:first-child {text-align:left}
thead th {font-size:13px;height:38px}
.matrix th:first-child {width:30%}
.matrix time {font-size:13px;color:var(--muted);margin-left:4px;white-space:nowrap}
.matrix .now th {color:var(--gold);font-weight:600}
.matrix td {width:17.5%;padding:3px}
.matrix button {width:100%;background:var(--subtle);border-radius:9px;min-height:41px;padding:3px;font-size:15px;font-weight:550}
.matrix .pass {background:#65d9ac19}
.matrix .miss {background:#f4c67c17}
.matrix button:is(:hover,[aria-pressed=true]) {border-color:currentColor;box-shadow:var(--shine)}
.matrix button:focus-visible {outline-offset:1px}
.detail {min-height:30px;gap:3px 12px}
.suggest {position:relative}
.suggest table {table-layout:fixed}
.suggest thead th:first-child {width:15%}
.suggest thead th:last-child {width:43%;text-align:left;padding-left:5%}
.suggest td {height:59px;color:var(--ink)}
.suggest tbody :is(th,td) {border-top:1px solid var(--line)}
.suggest td:last-child {text-align:left;color:var(--muted);padding-left:5%}
.suggest span {display:block;font-size:13px;color:var(--muted)}
.suggest p {margin-top:13px;font-size:13px}
.rules {margin-bottom:12px}
.rules summary {width:fit-content;gap:6px;min-height:40px;cursor:pointer}
.rules summary::-webkit-details-marker {display:none}
.rules[open] svg {transform:rotate(180deg)}
.rules p {line-height:1.7;margin-bottom:8px}
@media(prefers-reduced-motion:no-preference) {
  @supports (animation-timeline:view()) {
    .suggest::after {content:"";position:absolute;bottom:0;left:-3%;width:1px;height:100%;background:linear-gradient(transparent,var(--gold),transparent);opacity:.5;transform-origin:top;animation:read-progress linear both;animation-timeline:view();animation-range:entry 0% cover 65%}
    @keyframes read-progress {from{transform:scaleY(0)}to{transform:scaleY(1)}}
  }
}
@container(max-width:970px){
  .totals {grid-template-columns:1fr 1fr}
  .upload {grid-column:1/-1;display:flex;align-items:center;gap:8px 20px;flex-wrap:wrap}
  .upload .facts {margin:0}
  .upload .metric {gap:10px}
  .compare {grid-template-columns:1fr;gap:20px}
  .suggest {border-top:1px solid var(--line);padding-top:16px}
  .suggest::after {left:0;top:0;height:1px;width:100%;background:linear-gradient(90deg,transparent,var(--gold),transparent)}
}
@container(max-width:605px){
  .filters .toggle {width:100%}
  .toggle button {padding-inline:5px;min-height:39px}
  .totals {gap:8px}
  .total {padding:12px}
  .metric {gap:4px 6px;font-size:13px}
  .metric strong {font-size:21px}
  .facts {gap:4px 10px}
  .total:not(.upload) .facts {display:grid}
  .total:not(.upload) b {width:100%}
  .upload .metric {width:100%}
  .upload .metric+.facts {margin-right:auto}
  .matrix time {display:block;margin:0;font-size:12px}
  .matrix th:first-child {width:24%}
  .matrix td {padding:2px;width:19%}
  .matrix button {font-size:14px;min-height:44px}
  .matrix thead span {display:none}
  .detail {min-height:48px;display:grid;grid-template-columns:auto auto 1fr;gap:4px 10px}
  .detail span:nth-child(4) {grid-column:1/3}
  .detail span:nth-child(5) {grid-column:3}
  .suggest td:last-child,.suggest thead th:last-child {padding-left:2%}
  .suggest td {height:68px}
}
@container(max-width:345px){
  .filters :deep(.panel-select) {width:156px}
  .filters button {font-size:13px;padding-inline:3px}
  .total {padding:10px 8px}
  .detail {font-size:12px;gap:4px 6px}
  .head button {padding-inline:10px}
  .matrix button {font-size:13px;padding:0}
}
</style>
