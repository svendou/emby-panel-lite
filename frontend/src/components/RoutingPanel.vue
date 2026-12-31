<script setup>
import {viewZone,zoneLabel,formatViewTime} from '../viewZone'
import {ref,watch,computed,onMounted,onUnmounted} from 'vue'
import Icon from './Icon.vue'
import {mediaRoute,useHistory} from '../history'
import HistoryPager from './HistoryPager.vue'
import RouteQuality from './RouteQuality.vue'
import RouteTrends from './RouteTrends.vue'
import RoutingToolbar from './RoutingToolbar.vue'
import {reason,band,grade} from '../decisions'
import DecisionView from './DecisionView.vue'
defineEmits(['manage','simulate'])

const props=defineProps({api:Function,storage:Boolean,visible:Boolean,decisions:Boolean})
const {data,pending,error,filter,pages,load:refresh}=useHistory(props.api,'/api/routing','recent')
const nodes=computed(()=>data.value?.smartNodes||[])
const names=computed(()=>new Map(nodes.value.map(n=>[n.id,n.name])))
const selected=computed(()=>nodes.value.length===1?nodes.value[0].id:filter.value)
const plays=rows=>rows.filter(r=>r.Phase!=='request')
const groups=computed(()=>props.decisions?[{title:'决策记录',rows:plays(data.value.recent),live:false}]:[
  {title:'当前播放',rows:plays(data.value.items),live:true},
  ...(data.value.paused?.length?[{title:'已暂停',rows:data.value.paused,live:true}]:[]),
  {title:'分流历史',rows:plays(data.value.recent),live:false}
])
const revision=ref(0)
const dialog=ref(null),target=ref(null)
const phase={completed:'已完播',switched:'已切集',replaced:'已替换',sampling:'采样中',incomplete:'未确认',loading:'加载中',playing:'播放中',paused:'已暂停',silent:'上报中断',stopped:'已停止',stall:'疑似卡顿',failed:'失败'}
const status={loading_stall:'疑似加载卡顿',insufficient:'信息不足',unknown:'样本不足',pending:'等待选路',unrouted:'线路未确认',suspected_stall:'疑似卡顿',observe:'观察中',healthy:'达标',degraded:'降级',failed:'请求失败',short_play_ignored:'历史短播'}
function qualityLabel(r,live){
  if(adjusted(r))return '直连体验不佳'
  if(r.Status==='unknown' && live && r.Phase==='loading')return '加载中'
  return status[r.Status]||'状态未知'
}
function adjusted(r){
  return r.Route==='direct' && r.Adjustment?.Confirmed
}
function verdict(r,live){
  if(adjusted(r))return '快速重播 · 已修正'
  if(r.Isolated)return '疑似片源异常，暂不参与学习'
  if(r.Phase==='paused')return '已暂停，保留原线路'
  if(r.Phase==='silent' && live)return '上报中断'
  if(r.Status==='loading_stall')return r.LogOnly||r.Route!=='direct'?'疑似加载卡顿':'疑似加载卡顿 · 25% 权重'
  if(r.LogOnly)return '仅记录，不参与学习'
  if(!r.Route)return '线路未确认'
  if(r.Reason==='network')return '网络指定'+mediaRoute(r.Route).label
  if(r.Reason==='manual')return '设备指定'+mediaRoute(r.Route).label
  if(r.Recommendation==='both_failed')return '双线路异常'
  if(r.Provisional)return '参考分'
  if(r.Score<0)return ''
  return r.Recommendation==='vps'?'建议 VPS':'建议直连'
}
const time=n=>n?formatViewTime(n):'等待首次清理'
const slot=h=>h+'–'+(h+2)+' 时'
const fmt=n=>n?n.toFixed(1)+' 秒':'—'
const mb=n=>(n/1048576).toFixed(1)+' MB'
let timer
const shortId=value=>value?.slice(0,6)||'未知'
function confirmClear(node,device){
  target.value={node,device,name:names.value.get(node),scope:device?'device':'node'}
  dialog.value.showModal()
}
function clearLearning(){
  const {node,scope,device}=target.value
  dialog.value.close()
  const body={node,device:scope==='node'?'':device}
  return refresh(filter.value,[0],endpoint=>props.api(endpoint,'POST',body,{'X-Panel-Action':'reset-learning'})).then(()=>revision.value++)
}
function poll(){
  if(props.visible && !document.hidden && !dialog.value?.open)refresh()
}
watch(()=>props.visible,poll)
onMounted(()=>{
  refresh()
  if(!props.storage){
    timer=setInterval(poll,5000)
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
      <h2><Icon name="route"/>{{decisions?'决策详情':'智能节点'}}</h2>
      <button class="icon" title="刷新智能分流" aria-label="刷新智能分流" :disabled="pending" @click="refresh().then(()=>revision++)"><Icon name="refresh" :class="{spin:pending}"/></button>
    </div>
    <p v-if="error" role="alert">{{error}}</p>
    <div v-else-if="!data" class="diag-loading" role="status" aria-label="读取智能节点"></div>
    <template v-else>
      <div class="diag-toolbar">
        <RoutingToolbar v-if="nodes.length" :key="[nodes.length,selected].join('-')" :nodes="nodes" :selected="selected" :pending="pending" @select="refresh($event,[0])" @clear="confirmClear"/>
        <span v-else>未启用智能分流</span>
        <span class="slot" :title="viewZone">{{zoneLabel}} · {{slot(data.slot)}}</span>
      </div>
      <p v-if="data.failure||data.pressure" role="alert">统计存储异常，请在设置中检查 SQLite。</p>
      <div v-if="!nodes.length" class="diag-center">
        <svg width="144" height="64" viewBox="0 0 144 64" fill="none" stroke="currentColor" stroke-width="1.6" aria-hidden="true">
          <path d="M18 32H52C84 32 68 12 98 12H126M52 32C84 32 68 52 98 52H126" stroke-opacity=".55"/>
          <circle cx="18" cy="32" r="7"/><circle cx="126" cy="12" r="5"/><circle cx="126" cy="52" r="5"/>
          <rect x="43" y="23" width="18" height="18" rx="5" fill="var(--surface)" transform="rotate(45 52 32)"/>
          <path d="M96 8l4 4-4 4m0 32 4 4-4 4"/>
        </svg>
        <h3>还没有智能节点</h3>
        <button v-if="!nodes.length" class="link" @click="$emit('manage')">管理节点<Icon name="arrow"/></button>
      </div>
      <template v-else>
        <RouteQuality v-if="!decisions" :api="api" :node="selected" :slot="data.slot" :revision="revision" :load="data.load"/>
        <RouteTrends v-if="!decisions" :trends="data.trends"/>
        <section v-for="group in groups" :key="group.title" class="route-group" :aria-label="group.title">
          <div class="line group-title">
            <h3>{{group.title}}<span v-if="group.live" class="live-count">{{group.rows.length}}</span></h3>
            <span>{{group.live?'每 5 秒刷新':'最近 24 小时'}}</span>
          </div>
          <p v-if="!group.rows.length" class="empty-group">{{group.live?'暂无播放会话。':pages.length>1?'本页记录已过期。':'暂无已结束的分流记录。'}}</p>
          <div v-else class="route-line route-labels"><span v-for="label in ['节点','设备','状态','开始时间','码率','线路','推进率','评分']" :key="label">{{label}}</span></div>
          <details v-for="(r,i) in group.rows" :key="[r.Node,r.Device,r.At,r.Source,i].join('-')">
            <summary class="route-line">
              <b class="route-name" :title="names.get(r.Node)">{{names.get(r.Node)}}</b>
              <span class="device">{{r.Client||'未知'}}</span>
              <span class="phase" :class="r.Phase">{{phase[r.Phase]||status[r.Status]||'未知'}}</span>
              <span class="route-time">{{time(r.At)}}</span>
              <span class="rate">{{band[r.Band]||'码率未知'}}</span>
              <span class="route-type" :class="mediaRoute(r.Route).tone">{{mediaRoute(r.Route).label}}</span>
              <span class="ratio">{{r.Samples?Math.round(r.Ratio*100)+'%':'—'}}</span>
              <span class="score" :class="{offline:adjusted(r)||['failed','degraded','suspected_stall','loading_stall'].includes(r.Status)}">
                {{r.Score>=0?(adjusted(r)?r.Adjustment.Effective:r.Score)+' 分':'—'}}
              </span>
              <Icon name="down"/>
            </summary>
            <div class="expanded">
            <DecisionView v-if="r.Decision" :decision="r.Decision" :reference="r.Cold"/>
            <p v-else-if="r.Route">{{reason[r.Reason]}}</p>
            <div class="decision-status">
              <b>{{qualityLabel(r,group.live)}}</b>
              <span v-if="r.PlaybackRate && (r.RateInferred || r.PlaybackRate!==1)">{{r.RateInferred?'推断倍速':'播放倍速'}} {{r.PlaybackRate}}×</span>
              <span v-if="r.QuickReplay">{{r.ReplaySeconds}} 秒后重播</span>
              <span v-if="verdict(r,group.live)!==qualityLabel(r,group.live)">{{verdict(r,group.live)}}</span>
            </div>
            <p v-if="r.Adjustment" class="outcome">
              <template v-if="r.Route==='direct'">{{r.Adjustment.Seconds}} 秒后重播 · </template>
              直连原始 {{r.Adjustment.Original}} 分 →
              <template v-if="r.Adjustment.Confirmed">
                有效 {{r.Adjustment.Effective}} 分
                <template v-if="r.Effect"> · VPS {{r.Score}} 分（{{r.Effect.Gain>0?'+':''}}{{r.Effect.Gain}}） · {{grade[r.Effect.Grade]}}</template>
                <template v-else> · VPS 流畅</template>
              </template>
              <template v-else>候选 {{r.Adjustment.Effective}} 分 · {{group.live?'等待 VPS 验证':'VPS 停止 60 秒后确认'}}</template>
            </p>
            <p v-else-if="r.Effect && !r.Isolated" class="outcome">
              直连转 VPS · {{grade[r.Effect.Grade]}}
              <template v-if="r.Effect.Grade==='reopened'"> · 保留直连原分</template>
              <template v-else-if="r.Effect.Grade==='pending'"> · 停止 60 秒后确认</template>
              <template v-else-if="r.Effect.Grade!=='insufficient'"> · {{r.PreviousScore}} → {{r.Score}} 分（{{r.Effect.Gain>0?'+':''}}{{r.Effect.Gain}}）</template>
            </p>
            <p v-if="!r.Adjustment && r.PreviousScore!=null && (!r.Effect || ['insufficient','pending','reopened'].includes(r.Effect.Grade) || r.Isolated)">上次评分 {{r.PreviousScore>=0?r.PreviousScore+' 分':'暂无'}}<template v-if="!r.QuickReplay"> · 距上次 {{r.ReplaySeconds}} 秒</template></p>
            <div v-if="r.Route||r.Samples" class="reading-grid">
              <span>首段推进<b>{{fmt(r.Startup)}}</b></span>
              <span>推进率<b>{{r.Samples?Math.round(r.Ratio*100)+'%':'—'}}</b></span>
              <span>{{r.SeekSamples?'拖动恢复 P75':'拖动恢复'}}<b>{{fmt(r.Seek)}}</b></span>
              <span>卡顿次数<b>{{r.Stalls||0}} 次</b></span>
              <span>有效观看<b>{{r.Duration?Math.min(100,Math.round(100*r.Covered/r.Duration))+'%':'—'}}</b></span>
              <span>完播<b>{{r.Completed?'是':r.Duration?'否':'未知'}}</b></span>
            </div>
            <details class="measurements" v-if="r.Route||r.Samples">
              <summary>播放与学习数据</summary>
              <dl>
                <div><dt>设备</dt><dd>{{shortId(r.Device)}}</dd></div>
                <div><dt>网络</dt><dd>{{shortId(r.Network)}}</dd></div>
                <div><dt>片源</dt><dd>{{shortId(r.Source)}}</dd></div>
                <div><dt>有效区间</dt><dd>{{r.Samples||0}} 次</dd></div>
                <div><dt>置信度</dt><dd>{{({low:'低',medium:'中',high:'高'})[r.Confidence]||'—'}}</dd></div>
                <div><dt>上报周期</dt><dd>{{fmt(r.ReportEvery)}}</dd></div>
                <div v-if="group.live"><dt>距上次上报</dt><dd>{{Math.round(r.Silence||0)}} 秒</dd></div>
                <div><dt>估计卡顿</dt><dd>{{(r.StallSeconds||0).toFixed(1)}} 秒</dd></div>
                <div v-if="r.Duration"><dt>播放进度</dt><dd>{{Math.min(100,Math.round(100*r.Position/r.Duration))}}%</dd></div>
                <div v-if="r.FrameRate"><dt>视频帧率</dt><dd>{{r.FrameRate}} FPS</dd></div>
                <div v-if="r.TargetMbps"><dt>目标码率</dt><dd>{{r.TargetMbps.toFixed(1)}} Mbps</dd></div>
                <div v-if="r.Route==='vps'"><dt>中转速率</dt><dd>{{(r.DeliveredMbps||0).toFixed(1)}} Mbps</dd></div>
                <div v-if="r.RangeRestarts"><dt>异常 Range 重连</dt><dd>{{r.RangeRestarts}} 次</dd></div>
                <div v-if="r.RelaySignal"><dt>中转卡顿依据</dt><dd>{{({slow:'持续低速',reconnect:'频繁重连',startup:'首包过慢'})[r.RelaySignal]}}且推进缓慢</dd></div>
                <div v-else-if="r.SlowRelay"><dt>吞吐观察</dt><dd>低于目标码率一半</dd></div>
                <div v-if="r.Upstream"><dt>上游响应</dt><dd>HTTP {{r.Upstream}} · {{r.FirstByteMS}} ms</dd></div>
                <template v-if="r.Route && !r.LogOnly">
                  <div v-if="!r.Decision"><dt>选路达标线</dt><dd>{{r.Threshold}} 分</dd></div>
                  <div><dt>{{r.Decision?.Facts?.Shared?.ThresholdScope?'同源参考完播':'直连完播'}}</dt><dd>{{r.CompletedCount||0}} 集</dd></div>
                  <div><dt>时段反馈</dt><dd>{{r.FeedbackCount||0}} 次</dd></div>
                  <div><dt>时段样本</dt><dd>{{r.Total}} 次 / {{r.Days}} 天</dd></div>
                  <div><dt>有效切换</dt><dd>{{r.Helped||0}} / {{r.Verified||0}}</dd></div>
                  <div v-if="r.ProbeAfter"><dt>允许试播</dt><dd>{{time(r.ProbeAfter)}}</dd></div>
                </template>
              </dl>
            </details>
        <div class="record-actions">
          <button v-if="r.Decision" class="link" @click="$emit('simulate',{node:r.Node,decision:r.Decision,hour:r.Slot})">带入模拟器</button>
          <button v-if="r.Device" class="link" :disabled="pending" @click="confirmClear(r.Node,r.Device)">清除此设备记录</button>
          <button class="link danger" :disabled="pending" @click="confirmClear(r.Node)">清除本节点记录</button>
        </div>
            </div>
          </details>
          <HistoryPager v-if="!group.live" :pages="pages" :next="data.nextBefore" :pending="pending" @turn="refresh(filter,$event)"/>
        </section>
      </template>
    </template>
    <dialog ref="dialog" @close="target=null" class="delete" aria-labelledby="clear-learning">
      <div class="dialog-inner">
        <h2 id="clear-learning">清除学习记录？</h2>
        <p>将删除「{{target?.name}}」{{target?.scope==='device'?'设备 '+shortId(target.device):'所有设备'}}的评分、学习记录及设备设置{{target?.scope==='device'?'':'和网络设置'}}，无法恢复。</p>
        <div class="actions">
          <button class="soft" autofocus @click="dialog.close()">取消</button>
          <button class="destructive" :disabled="pending" @click="clearLearning">确认清除</button>
        </div>
      </div>
    </dialog>
  </section>
</template>
<style scoped>
.slot {font-size:13px;text-align:right;overflow-wrap:anywhere}
.decision-status {display:flex;gap:10px 18px;flex-wrap:wrap;align-items:center;margin:10px 0;font-size:14px}
.decision-status span {color:var(--muted)}
.measurements {padding:8px 0;border:0}
.measurements summary {color:var(--gold)}
.measurements dl {display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:0 24px}
.measurements dd {font-size:14px}
.reading-grid {display:grid;grid-template-columns:repeat(6,minmax(0,1fr));gap:12px 0;background:var(--subtle);border-radius:12px;padding:12px 0;margin-bottom:14px;color:var(--muted);font-size:13px;text-align:center}
.reading-grid span+span {border-left:1px solid var(--line)}
.reading-grid b {display:block;font-size:15px;margin-top:3px;color:var(--ink)}
.diag-center svg {color:var(--gold);margin-bottom:10px}
details {border-bottom:1px solid var(--line);overflow-wrap:anywhere}
details:last-of-type {border:0}
.group-title {padding:22px 0 14px;font-size:14px;color:var(--muted)}
.group-title h3 {color:var(--ink)}
.live-count {padding:2px 9px;margin-left:8px;border-radius:9px;background:#7ddcbb12;color:var(--green);font-size:13px}
.empty-group {padding:18px;background:var(--subtle);border-radius:12px;margin-bottom:14px;text-align:center}
.route-line {display:grid;grid-template-columns:minmax(0,1.18fr) minmax(84px,1.08fr) minmax(62px,.9fr) minmax(153px,1.65fr) minmax(72px,.88fr) .68fr .68fr .67fr 18px;align-items:center;gap:12px;padding:15px 0}
.route-labels {color:var(--muted);font-size:13px;background:var(--subtle);padding-block:10px}
.route-labels span:last-child{text-align:right}
@media(min-width:901px){.route-line>:first-child {padding-left:10px}}
.route-time,.rate {color:var(--muted)}
.outcome {color:var(--gold);font-weight:600;text-wrap:balance;font-variant-numeric:tabular-nums}
.expanded {padding:4px 12px 10px}
.reading-grid {margin-top:12px}
.route-name,.device {min-width:0;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.phase.playing,.phase.completed {color:var(--green)}
.phase.paused,.phase.stall,.phase.silent {color:var(--gold)}
.phase.failed {color:var(--red,#f39393)}
.phase.stopped,.phase.switched,.phase.incomplete,.phase.replaced {color:var(--muted)}
summary::-webkit-details-marker {display:none}
summary:hover b {color:var(--gold)}
summary b {font-size:16px}
summary svg {color:var(--muted)}
details[open] summary svg {transform:rotate(180deg)}
.score {text-align:right}
details p {margin-bottom:7px;line-height:1.7}
.record-actions {display:flex;flex-wrap:wrap;gap:6px;margin:8px 0 14px}
@media(max-width:900px){
  .reading-grid {grid-template-columns:repeat(3,minmax(0,1fr))}
  .reading-grid span:nth-child(4) {border-left:0}
  .measurements dl {grid-template-columns:1fr 1fr}
  .route-labels {display:none}
  .route-line {grid-template-columns:minmax(0,1fr) minmax(0,1fr) auto auto 18px;gap:10px 12px}
  .route-name {grid-column:1;grid-row:1}
  .device {grid-column:2;grid-row:1}
  .phase {grid-column:3;grid-row:1}
  .route-time {grid-column:1/3;grid-row:2}
  .rate {grid-column:3;grid-row:2}
  .route-type {grid-column:4;grid-row:1;text-align:right}
  .score {grid-column:4;grid-row:2}
  .ratio {display:none}
  .route-line svg {grid-column:5;grid-row:1/3}
  .expanded {padding-inline:0}
}
@media(max-width:540px){
  .measurements dl {grid-template-columns:minmax(0,1fr)}
  .slot {text-align:left}
  .routing .diag-toolbar {display:grid;grid-template-columns:minmax(0,1fr)}
  .route-line {grid-template-columns:minmax(0,1fr) minmax(0,1fr) auto 18px;gap:9px 6px}
  .phase {text-align:right}
  .rate {grid-column:2;grid-row:2}
  .route-time {grid-column:1/3;grid-row:3}
  .route-type {grid-column:1;grid-row:2;text-align:left}
  .score {grid-column:3;grid-row:2}
  .ratio {display:block;grid-column:3;grid-row:3;text-align:right}
  .route-line svg {grid-column:4;grid-row:1/4}
}
</style>
