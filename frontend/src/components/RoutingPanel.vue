<script setup>
import {ref,watch,computed,onMounted,onUnmounted} from 'vue'
import Icon from './Icon.vue'
import {mediaRoute,useHistory} from '../history'
import HistoryPager from './HistoryPager.vue'
import RouteTrends from './RouteTrends.vue'
import RoutingToolbar from './RoutingToolbar.vue'
defineEmits(['manage'])

const props=defineProps({api:Function,storage:Boolean,visible:Boolean})
const {data,pending,error,filter,pages,load:refresh}=useHistory(props.api,'/api/routing','recent')
const nodes=computed(()=>data.value?.smartNodes||[])
const names=computed(()=>new Map(nodes.value.map(n=>[n.id,n.name])))
const selected=computed(()=>nodes.value.length===1?nodes.value[0].id:filter.value)
const groups=computed(()=>[
  {title:'当前播放',rows:data.value.items,live:true},
  ...(data.value.paused?.length?[{title:'已暂停',rows:data.value.paused,live:true}]:[]),
  {title:'分流历史',rows:data.value.recent,live:false}
])
const dialog=ref(null),target=ref(null)
const phase={loading:'加载中',playing:'播放中',paused:'已暂停',silent:'上报中断',stopped:'已停止',stall:'疑似卡顿',failed:'失败'}
const band={ultra:'超高码率',unknown:'码率未知',low:'低码率',medium:'中码率',high:'高码率'}
const status={loading_stall:'疑似加载卡顿',insufficient:'信息不足',unknown:'加载中',pending:'等待选路',unrouted:'线路未确认',suspected_stall:'疑似卡顿',observe:'观察中',healthy:'达标',degraded:'降级',failed:'请求失败',short_play_ignored:'历史短播'}
const grade={pending:'等待确认',insufficient:'证据不足',strong:'明显改善',effective:'有效改善',slight:'轻微改善',flat:'收益有限',worse:'评分下降',failed:'中转异常',reopened:'中转后再次重播',below_target:'改善后仍未达标'}
const scope={device:'同设备同网络的其他码率',network:'同网络',slot:'同节点同时段',node:'同节点'}
const reason={source_issue:'疑似片源异常，暂缓切换',no_gain:'近期切换未带来明显改善',cold:'参考相似播放记录，首次尝试中转',busy:'VPS 上行接近容量，优先直连',better:'近期 VPS 均分明显更高',relay_poor:'近期 VPS 表现不佳，优先直连',completed:'多集直连完播，已达到学习门槛',replay:'一分钟内重播，按网络波动处理',both_failed:'双线路异常，暂缓切换',retry:'同集快速重试',blocked:'临时熔断',peak:'时段风险',probe:'恢复试播',default:'优先直连'}
function verdict(r,live){
  if(r.Isolated)return '同一集直连和中转都出现异常，近期其他影片直连正常。已单独处理这集，暂不影响其他影片的学习。'
  if(r.Phase==='paused')return '暂停期间不评分，继续播放沿用原线路。'
  if(r.Phase==='silent' && live)return '客户端上报中断，暂时保留会话。'
  if(r.Status==='loading_stall'){
    const note=r.LogOnly||r.Route!=='direct'?'不计入直连统计。':'直连统计按 25% 权重计算。'
    return live?'播放已开始，尚无有效进度。收到进度后会重新评分。':'没有收到有效播放进度，按疑似加载卡顿记低分。'+note
  }
  if(r.LogOnly)return r.Samples?'已记录播放进度，缺少选路或设备信息。本次不参与线路学习。':'已记录请求，缺少完整的播放上报或选路信息。本次不参与线路学习。'
  if(!r.Route)return r.Samples?'已收到播放进度，未确认外部线路。参考分不参与选路。':'已收到播放上报，尚未收到可分流的外部媒体请求。'
  if(r.Status==='short_play_ignored')return '旧版记录，仅补算参考分。'
  if(r.Recommendation==='both_failed')return '双线路异常，请检查片源和权限。'
  if(r.Status==='suspected_stall' && r.Recommendation==='vps' && r.Route==='direct'){
    return live?'直连推进缓慢，退出后 60 秒内重开同一集会优先使用 VPS。':'直连推进缓慢，本次记录符合快速重试条件。'
  }
  if(r.Provisional)return '参考分随有效进度更新，暂不计入长期统计。'
  if(r.Score<0)return '尚未收到有效进度上报。'
  return r.Recommendation==='vps'?'建议 VPS':'建议直连'
}
const time=n=>n?new Date(n*1000).toLocaleString('zh-CN',{hour12:false,timeZone:'Asia/Shanghai'}):'等待首次清理'
const slot=h=>h+'–'+(h+2)+' 时'+(h===8?' · 早高峰候选':h>=18?' · 晚高峰候选':'')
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
  return refresh(filter.value,[0],endpoint=>props.api(endpoint,'POST',body,{'X-Panel-Action':'reset-learning'}))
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
      <h2><Icon name="route"/>智能节点</h2>
      <button class="icon" title="刷新智能分流" aria-label="刷新智能分流" :disabled="pending" @click="refresh()"><Icon name="refresh" :class="{spin:pending}"/></button>
    </div>
    <p v-if="error" role="alert">{{error}}</p>
    <div v-else-if="!data" class="diag-loading" role="status" aria-label="读取智能节点"></div>
    <template v-else>
      <div class="diag-toolbar">
        <RoutingToolbar v-if="nodes.length" :key="[nodes.length,selected].join('-')" :nodes="nodes" :selected="selected" :pending="pending" @select="refresh($event,[0])" @clear="confirmClear"/>
        <span v-else>未启用智能分流</span>
        <span class="slot">北京时间 · {{slot(data.slot)}}</span>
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
        <p>在节点设置中选择「智能分流」并启用节点。</p>
        <button v-if="!nodes.length" class="link" @click="$emit('manage')">管理节点<Icon name="arrow"/></button>
      </div>
      <template v-else>
        <RouteTrends :trends="data.trends" :load="data.load"/>
        <section v-for="group in groups" :key="group.title" class="route-group" :aria-label="group.title">
          <div class="line group-title">
            <h3>{{group.title}}<span v-if="group.live" class="live-count">{{group.rows.length}}</span></h3>
            <span>{{group.live?'每 5 秒刷新':'最近 24 小时'}}</span>
          </div>
          <p v-if="!group.rows.length" class="empty-group">{{group.live?'暂无播放会话。请通过智能节点打开视频。':pages.length>1?'本页记录已过期。':'暂无已结束的分流记录。'}}</p>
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
              <span class="score" :class="{offline:['failed','degraded','suspected_stall','loading_stall'].includes(r.Status)}">
                {{r.Score>=0?r.Score+' 分':'—'}}
              </span>
              <Icon name="down"/>
            </summary>
            <div class="expanded">
            <p><template v-if="r.Isolated">疑似片源异常 · </template>{{status[r.Status]||'状态未知'}}<template v-if="r.Provisional && r.Status!=='loading_stall'"> · 参考分</template><template v-if="r.QuickReplay"> · 快速重播</template></p>
            <p v-if="r.QuickReplay && !r.Isolated">退出 {{r.ReplaySeconds}} 秒后重播同一影片，按网络波动处理。</p>
            <p v-if="r.Effect && !r.Isolated" class="outcome">
              直连转 VPS · {{grade[r.Effect.Grade]}}
              <template v-if="!['insufficient','pending'].includes(r.Effect.Grade)"> · {{r.PreviousScore}} → {{r.Score}} 分（{{r.Effect.Gain>0?'+':''}}{{r.Effect.Gain}}）</template>
              <template v-if="r.Effect.Grade==='pending'"> · 停止 60 秒后确认</template>
            </p>
            <p v-if="r.PreviousScore!=null && (!r.Effect || ['insufficient','pending'].includes(r.Effect.Grade) || r.Isolated)">上次评分 {{r.PreviousScore>=0?r.PreviousScore+' 分':'暂无'}}<template v-if="!r.QuickReplay"> · 距上次 {{r.ReplaySeconds}} 秒</template></p>
            <p :class="{warning:r.Status==='suspected_stall'}">{{verdict(r,group.live)}}</p>
            <div v-if="r.Route||r.Samples" class="reading-grid">
          <span>首段推进<b>{{fmt(r.Startup)}}</b></span>
          <span>推进率<b>{{r.Samples?Math.round(r.Ratio*100)+'%':'—'}}</b></span>
          <span>拖动恢复<b>{{fmt(r.Seek)}}</b></span>
        </div>
        <p v-if="r.ReportEvery">上报周期约 {{fmt(r.ReportEvery)}}<template v-if="group.live"> · 距上报 {{Math.round(r.Silence)}} 秒</template> · 卡顿 {{r.Stalls}} 次，估计 {{r.StallSeconds.toFixed(1)}} 秒</p>
        <p v-if="r.Duration">进度 {{Math.min(100,Math.round(100*r.Position/r.Duration))}}% · 有效观看 {{Math.min(100,Math.round(100*r.Covered/r.Duration))}}%{{r.Completed?' · 已完播':''}}</p>
        <template v-if="r.Route && !r.LogOnly">
        <p v-if="r.TargetMbps || r.Route==='vps'">目标 {{r.TargetMbps?r.TargetMbps.toFixed(1)+' Mbps':'未知'}}<template v-if="r.Route==='vps'"> · 近 10 秒中转 {{(r.DeliveredMbps||0).toFixed(1)}} Mbps</template></p>
        <p v-if="r.Cold">冷启动参考 · {{scope[r.Cold.Scope]}} · 直连 {{r.Cold.DirectMean}} 分（{{r.Cold.Direct}} 次） · VPS {{r.Cold.RelayMean}} 分（{{r.Cold.Relay}} 次）</p>
        <p v-if="r.Verified">选路前 7 天内同组切换 · 最近 {{r.Verified}} 次中 {{r.Helped}} 次有效</p>
        <p v-if="r.Tolerance?.Floor && r.Threshold===r.Tolerance.Floor">本次达标线采用长时间观看记录推算。</p>
        <p v-if="r.Tolerance && (r.Tolerance.Long || r.Tolerance.Finished)">直连观看习惯 · 长播 {{r.Tolerance.Long}} 次 · 完播 {{r.Tolerance.Finished}} 次 · 首段推进中位数 {{fmt(r.Tolerance.Startup)}} · 每小时卡顿中位数 {{r.Tolerance.StallsPerHour}} 次</p>
        <p v-if="r.DirectStats">选路时近 24 小时均分 · 直连 {{r.DirectStats.Count?r.DirectStats.Average:'—'}}（{{r.DirectStats.Count}} 次） · VPS {{r.RelayStats.Count?r.RelayStats.Average:'—'}}（{{r.RelayStats.Count}} 次）</p>
        <p>{{reason[r.Reason]}} · 有效区间 {{r.Samples||0}} 次 · 置信度 {{({low:'低',medium:'中',high:'高'})[r.Confidence]}}</p>
        <p>{{r.AutomaticThreshold?'自动达标线':'历史达标线'}} {{r.Threshold}} 分<template v-if="r.AutomaticThreshold"> · 已确认 {{r.CompletedCount||0}} 集直连完播 · {{r.FeedbackCount}} 次时段反馈 · {{r.ThresholdAdjusted?'已调整':'初始值'}}</template></p>
        <p>{{slot(r.Slot)}} · 样本 {{r.Total}} 次 / {{r.Days}} 天{{r.Risk?' · 高风险时段':''}}<template v-if="r.ProbeAfter"> · 允许试播 {{time(r.ProbeAfter)}}</template></p>
        <p>设备 {{shortId(r.Device)}} · 网络 {{shortId(r.Network)}} · 源 {{shortId(r.Source)}}</p>
        <p v-if="r.Upstream">上游 HTTP {{r.Upstream}} · 响应头 {{r.FirstByteMS}} ms</p>
        </template>
        <div class="record-actions">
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
.group-title {padding:22px 0 14px;font-size:14px;color:var(--muted)}
.group-title h3 {color:var(--ink)}
.live-count {padding:2px 9px;margin-left:8px;border-radius:9px;background:#7ddcbb12;color:var(--green);font-size:13px}
.empty-group {padding:18px;background:var(--subtle);border-radius:12px;margin-bottom:14px;text-align:center}
.route-line {display:grid;grid-template-columns:minmax(0,1.18fr) minmax(84px,1.08fr) minmax(62px,.9fr) minmax(153px,1.65fr) minmax(72px,.88fr) .68fr .68fr .67fr 18px;align-items:center;gap:12px;padding:15px 0}
.route-labels {color:var(--muted);font-size:13px;background:var(--subtle);padding-block:10px}
.route-labels span:last-child{text-align:right}
@media(min-width:901px){.route-line>:first-child {padding-left:10px}}
.route-time,.rate {color:var(--muted)}
.outcome {color:var(--gold);font-weight:600}
.expanded {padding:4px 12px 10px}
.reading-grid {margin-top:12px}
.route-name,.device {min-width:0;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.phase.playing {color:var(--green)}
.phase.paused,.phase.stall,.phase.silent {color:var(--gold)}
.phase.failed {color:var(--red,#f39393)}
.phase.stopped {color:var(--muted)}
summary::-webkit-details-marker {display:none}
summary:hover b {color:var(--gold)}
summary b {font-size:16px}
summary svg {color:var(--muted)}
details[open] summary svg {transform:rotate(180deg)}
.score {text-align:right}
details p {margin-bottom:7px;line-height:1.7}
.record-actions {display:flex;flex-wrap:wrap;gap:6px;margin:8px 0 14px}
@media(max-width:900px){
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
