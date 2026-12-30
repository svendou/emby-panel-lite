<script setup>
import {ref,computed,onMounted,onUnmounted} from 'vue'
import Icon from './Icon.vue'
import RoutingToolbar from './RoutingToolbar.vue'
defineEmits(['manage'])

const props=defineProps({api:Function,storage:Boolean})
const data=ref(null), pending=ref(false), error=ref(''), filter=ref(0)
const nodes=computed(()=>data.value?.smartNodes||[])
const names=computed(()=>new Map(nodes.value.map(n=>[n.id,n.name])))
const selected=computed(()=>nodes.value.length===1?nodes.value[0].id:filter.value)
const rows=computed(()=>[...data.value.items,...data.value.recent].slice(0,12))
const dialog=ref(null),target=ref(null)
const band={unknown:'码率未知',low:'低码率',medium:'中码率',high:'高码率'}
const status={unknown:'样本不足',observe:'观察中',healthy:'达标',degraded:'降级',failed:'请求失败',short_play_ignored:'短播忽略'}
const reason={both_failed:'双线路异常，暂缓切换',retry:'同集快速重试',blocked:'临时熔断',peak:'时段风险',probe:'恢复试播',default:'优先直连'}
const time=n=>n?new Date(n*1000).toLocaleString('zh-CN',{hour12:false}):'等待首次清理'
const slot=h=>h+'–'+(h+2)+' 时'+(h===8?' · 早高峰候选':h>=18?' · 晚高峰候选':'')
const fmt=n=>n?n.toFixed(1)+' 秒':'—'
const mb=n=>(n/1048576).toFixed(1)+' MB'
let timer
const shortId=value=>value?.slice(0,6)||'未知'
function confirmClear(node,device){
  target.value={node,device,name:names.value.get(node),scope:device?'device':'node'}
  dialog.value.showModal()
}
const routingUrl=node=>'/api/routing?node='+node
function clearLearning(){
  const {node,scope,device}=target.value
  dialog.value.close()
  const body={node,device:scope==='node'?'':device}
  return load(filter.value,()=>props.api(routingUrl(filter.value),'POST',body,{'X-Panel-Action':'reset-learning'}))
}
function refresh(node=filter.value){
  return load(node,()=>props.api(routingUrl(node)))
}
async function load(node,request){
  if(pending.value)return
  pending.value=true
  try{
    let result=await request()
    if(node && !result.smartNodes.some(n=>n.id===node)){
      node=0
      result=await props.api(routingUrl(node))
    }
    filter.value=node
    data.value=result
    error.value=''
  }catch(e){
    error.value=e.message
    data.value=null
  }finally{pending.value=false}
}
function poll(){
  if(!document.hidden && !dialog.value?.open)refresh()
}
onMounted(()=>{
  refresh()
  if(!props.storage){
    timer=setInterval(poll,15000)
    document.addEventListener('visibilitychange',poll)
  }
})
onUnmounted(()=>{
  clearInterval(timer)
  document.removeEventListener('visibilitychange',poll)
})
</script>

<template>
  <template v-if="storage">
    <p v-if="error" role="alert">{{error}}</p>
    <p v-if="data?.pressure" role="alert">SQLite 已用空间达到 256 MiB，请检查存储余量。系统将提前清理统计。</p>
    <p v-if="data?.failure" role="alert">统计写入或清理异常，请检查 SQLite 和可用空间。</p>
    <dl v-if="data">
      <div><dt>数据页 / 库文件</dt><dd>{{mb(data.used)}} / {{mb(data.size)}}</dd></div>
      <div><dt>流量明细</dt><dd>{{data.events.toLocaleString()}} / 200,000</dd></div>
      <div><dt>上次清理</dt><dd>{{time(data.last)}}</dd></div>
      <div><dt>下次清理</dt><dd>{{time(data.next)}}</dd></div>
    </dl>
  </template>
  <section v-else class="card diag-card routing" aria-label="智能分流">
    <div class="diag-head">
      <h2><Icon name="route"/>智能分流</h2>
      <button class="icon" title="刷新智能分流" aria-label="刷新智能分流" :disabled="pending" @click="refresh()"><Icon name="refresh" :class="{spin:pending}"/></button>
    </div>
    <p v-if="error" role="alert">{{error}}</p>
    <div v-else-if="!data" class="diag-loading" role="status" aria-label="读取智能节点"></div>
    <template v-else>
      <div class="diag-toolbar">
        <RoutingToolbar v-if="nodes.length" :key="[nodes.length,selected].join('-')" :nodes="nodes" :selected="selected" :pending="pending" @select="refresh" @clear="confirmClear"/>
        <span v-else>未启用智能分流</span>
        <span class="slot">北京时间 · {{slot(data.slot)}}</span>
      </div>
      <p v-if="data.failure||data.pressure" role="alert">统计存储异常，请在设置中检查 SQLite。</p>
      <div v-if="!rows.length" class="diag-center">
        <svg width="144" height="64" viewBox="0 0 144 64" fill="none" stroke="currentColor" stroke-width="1.6" aria-hidden="true">
          <path d="M18 32H52C84 32 68 12 98 12H126M52 32C84 32 68 52 98 52H126" stroke-opacity=".55"/>
          <circle cx="18" cy="32" r="7"/><circle cx="126" cy="12" r="5"/><circle cx="126" cy="52" r="5"/>
          <rect x="43" y="23" width="18" height="18" rx="5" fill="var(--surface)" transform="rotate(45 52 32)"/>
          <path d="M96 8l4 4-4 4m0 32 4 4-4 4"/>
        </svg>
        <h3>{{nodes.length?'等待播放':'还没有智能节点'}}</h3>
        <p>{{nodes.length?'播放后可查看线路、评分和选路原因。':'在节点设置中选择「智能分流」并启用节点。'}}</p>
        <button v-if="!nodes.length" class="link" @click="$emit('manage')">管理节点<Icon name="arrow"/></button>
      </div>
      <details v-for="(r,i) in rows" :key="[r.Node,r.Device,r.At,i].join('-')">
        <summary>
          <span class="route-name"><b>{{names.get(r.Node)}}</b><small>{{band[r.Band]}} · {{i<data.items.length?'播放中':time(r.At)}}</small></span>
          <span :class="r.Route==='vps'?'warning':'online'">{{r.Route==='vps'?'VPS':'直连'}}</span>
          <span class="score">{{r.Score>=0?r.Score+' 分':status[r.Status]}}<small v-if="r.Score>=0">{{status[r.Status]}}</small></span>
          <Icon name="down"/>
        </summary>
        <div class="reading-grid">
          <span>首段推进<b>{{fmt(r.Startup)}}</b></span>
          <span>推进率<b>{{r.Samples?Math.round(r.Ratio*100)+'%':'—'}}</b></span>
          <span>拖动恢复<b>{{fmt(r.Seek)}}</b></span>
        </div>
        <p>{{reason[r.Reason]}} · {{r.Recommendation==='both_failed'?'双线路异常，请检查片源和权限':r.Recommendation==='vps'?'建议 VPS':'建议直连'}} · 置信度 {{({low:'低',medium:'中',high:'高'})[r.Confidence]}}</p>
        <p>{{r.AutomaticThreshold?'自动达标线':'历史达标线'}} {{r.Threshold}} 分<template v-if="r.AutomaticThreshold"> · {{r.FeedbackCount}} 次有效反馈 · {{r.ThresholdAdjusted?'已调整':'初始值'}}</template></p>
        <p>{{slot(r.Slot)}} · 样本 {{r.Total}} 次 / {{r.Days}} 天{{r.Risk?' · 高风险时段':''}}<template v-if="r.ProbeAfter"> · 允许试播 {{time(r.ProbeAfter)}}</template></p>
        <p><template v-if="i<data.items.length">{{time(r.At)}} · </template>设备 {{shortId(r.Device)}} · 源 {{shortId(r.Source)}}</p>
        <p v-if="r.Upstream">上游 HTTP {{r.Upstream}} · 响应头 {{r.FirstByteMS}} ms</p>
        <div class="record-actions">
          <button v-if="r.Device" class="link" :disabled="pending" @click="confirmClear(r.Node,r.Device)">清除此设备记录</button>
          <button class="link danger" :disabled="pending" @click="confirmClear(r.Node)">清除本节点记录</button>
        </div>
      </details>
    </template>
    <dialog ref="dialog" @close="target=null" class="delete" aria-labelledby="clear-learning">
      <div class="dialog-inner">
        <h2 id="clear-learning">清除学习记录？</h2>
        <p>将删除「{{target?.name}}」{{target?.scope==='device'?'设备 '+shortId(target.device):'所有设备'}}的播放评分和学习记录，无法恢复。</p>
        <div class="actions">
          <button class="soft" autofocus @click="dialog.close()">取消</button>
          <button class="destructive" :disabled="pending" @click="clearLearning">确认清除</button>
        </div>
      </div>
    </dialog>
  </section>
</template>
<style scoped>
.slot {font-size:13px;text-align:right;white-space:nowrap}
.reading-grid {display:flex;justify-content:space-around;background:var(--subtle);border-radius:12px;padding:12px 0;margin-bottom:14px;color:var(--muted);font-size:13px;text-align:center}
.reading-grid span {flex:1}
.reading-grid span+span {border-left:1px solid var(--line)}
.reading-grid b {display:block;font-size:15px;margin-top:3px;color:var(--ink)}
.diag-center svg {color:var(--gold);margin-bottom:10px}
details {border-bottom:1px solid var(--line);overflow-wrap:anywhere}
details:last-of-type {border:0}
summary {display:grid;grid-template-columns:minmax(0,1fr) auto minmax(4em,auto) 18px;align-items:center;gap:14px;padding:17px 0}
summary::-webkit-details-marker {display:none}
summary:hover b {color:var(--gold)}
summary b {font-size:16px}
summary small {display:block;color:var(--muted);font-size:13px;margin-top:3px}
summary svg {color:var(--muted)}
details[open] summary svg {transform:rotate(180deg)}
.score {text-align:right}
details p {margin-bottom:7px;line-height:1.7}
.record-actions {display:flex;flex-wrap:wrap;gap:6px;margin:8px 0 14px}
@media(max-width:500px){
  .slot {text-align:left}
  .routing .diag-toolbar {display:grid;grid-template-columns:minmax(0,1fr)}
  summary {gap:8px}
}
</style>
