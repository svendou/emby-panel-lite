<script setup>
import {computed,onMounted,onUnmounted,ref,watch} from 'vue'
import Icon from './Icon.vue'

const props=defineProps(['api','nodes','visible'])
const data=ref(null)
const error=ref('')
const pending=ref('')
const synced=ref('')
const rows=computed(()=>data.value?.items || [])
const active=computed(()=>data.value?.active)
const names=computed(()=>new Map(props.nodes.map(n=>[n.id,n.name])))
const percent=n=>Math.round(n*100)+'%'
const clock=d=>new Date(d).toLocaleTimeString('zh-CN',{hour12:false})
const labels={start:'开始播放',stop:'停止播放',progress:'上报进度',pause:'暂停',control:'播放操作',seek:'跳转进度',missing:'未获取有效进度',stream:'媒体请求',range:'Range 请求',repeat:'重复区间',redirect:'跨域跳转'}
const total=k=>rows.value.reduce((sum,r)=>sum+r[k],0)
const totals=computed(()=>[
  ['媒体请求',total('requests')],['跨域跳转',total('redirects')],
  ['Range 请求',total('ranges')],['进度上报',total('progress')]
])
function assessment(row){
  if (!row.linked) return ['未关联','paused']
  if (row.stalls) return ['疑似卡顿','offline']
  if (row.repeats>=2) return ['有重复请求','checking']
  if (row.samples<2) return ['样本不足','paused']
  if (row.ratio<.7) return ['进度偏慢','checking']
  return ['进度正常','online']
}
let timeout,closed=false
async function sync(action=''){
  if(closed || pending.value || (!props.visible&&!action))return
  clearTimeout(timeout)
  pending.value=action || 'refresh'
  try{
    data.value=action ? await props.api('/api/diagnostics','POST',{action},{'X-Panel-Action':'diagnostics'}) : await props.api('/api/diagnostics')
    synced.value=clock(Date.now())
    error.value=''
  }catch(e){error.value=e.message}
  finally{
    pending.value=''
    if(!closed && props.visible && !document.hidden && (active.value || rows.value.length || error.value)){
      timeout=setTimeout(()=>sync(),active.value?5000:15000)
    }
  }
}
function visible(){
  if(document.hidden)clearTimeout(timeout)
  else sync()
}
watch(()=>props.visible,shown=>{if(shown)sync();else clearTimeout(timeout)})
onMounted(()=>{document.addEventListener('visibilitychange',visible);sync()})
onUnmounted(()=>{closed=true;clearTimeout(timeout);document.removeEventListener('visibilitychange',visible)})
</script>

<template>
  <div class="observer">
  <section class="card diag-card watch" :class="{'beam-wrap':active}" aria-label="实时观察">
    <div class="diag-head">
      <h2><Icon name="activity"/>实时观察</h2>
      <div class="watch-actions">
        <span v-if="data" :class="{online:active}" role="status"><i class="dot"/>{{active?'观察中':rows.length?'已结束':'未开始'}}</span>
        <button class="icon" title="刷新实时观察" aria-label="刷新实时观察" :disabled="!!pending" @click="sync()"><Icon name="refresh" :class="{spin:pending==='refresh'}"/></button>
      </div>
    </div>
    <div v-if="error" role="alert">{{error}}</div>
    <div v-if="!data && !error" class="diag-loading" role="status" aria-label="读取观察状态"></div>
    <div v-if="data" class="diag-toolbar">
      <span>全部节点 · 不切换线路</span>
      <button class="primary" :disabled="!!pending" @click="sync(active?'stop':'start')"><Icon :name="active?'stop':'play'"/>{{active?'停止观察':'开始观察'}}</button>
    </div>
    <div v-if="active || rows.length" class="line expiry">
      <p v-if="active">每 5 秒刷新 · {{clock(data.until)}} 自动停止</p>
      <p v-else>{{clock(data.clearAt)}} 自动清空，重新观察将替换记录。</p>
      <button v-if="!active" class="danger" :disabled="!!pending" @click="sync('clear')">清空记录</button>
    </div>
    <div v-if="active || rows.length" class="counts">
      <div v-for="[label,value] in totals" :key="label"><span>{{label}}</span><strong>{{value}}</strong></div>
    </div>
    <div v-if="!rows.length && data" class="guide">
      <h3>{{active?'等待播放器请求':'如何测试播放'}}</h3>
      <ol class="spine-story">
        <li>{{active?'在播放器中重新打开一集视频。':'点击「开始观察」，5 分钟后自动停止。'}}</li>
        <li>播放约 60 秒，拖动一次进度条。</li>
        <li>再播放 20～30 秒，退出后对照事件时间。</li>
      </ol>
    </div>
    <aside class="notes">
      <details>
        <summary>如何判断卡顿和重复请求</summary>
        <p>面板只能看到经过 VPS 的请求。跳转后，手机直接向视频源发起的重试不可见。</p>
        <p>同一会话在 10 秒内再次请求同一资源的相同字节区间，会计为重复。预加载和拖动也可能产生重复请求。</p>
        <p>进度比例按实际播放进度与对应倍速下应播放的时长计算。连续两个有效区间低于 70% 记一次疑似卡顿。已识别的暂停、跳转和倍速变化会跳过，短柱图展示最近 12 个有效区间。</p>
        <p>只在内存中保留最近 32 条记录。停止后保留 30 分钟，重启服务后清空。源编号用于区分媒体源，不显示视频地址。</p>
      </details>
    </aside>
  </section>
  <section v-if="rows.length" class="sessions" aria-label="播放记录">
    <div class="line"><h2>播放记录</h2><p>更新于 {{synced}}</p></div>
    <article v-for="r in rows" :key="r.id" class="card record">
      <div class="line identity-line">
        <div>
          <h3>{{names.get(r.node) || '节点 '+r.node}} <span>· #{{r.id}}</span></h3>
          <p>{{r.client || '客户端未知'}} · {{r.redirects?'已返回跳转':r.fullProxy?'服务端处理':'普通代理'}}{{r.source?' · 源 '+r.source:''}}</p>
        </div>
        <span :class="['badge',assessment(r)[1]]"><i class="dot"/>{{assessment(r)[0]}}</span>
      </div>
      <div class="readings">
        <div><span>Range 请求</span><b>{{r.ranges}} 次</b><small>重复区间 {{r.linked?r.repeats:'—'}}</small></div>
        <div><span>进度上报</span><b>{{r.progress}} 次</b><small>最近间隔 {{r.interval?r.interval.toFixed(1)+' 秒':'—'}}</small></div>
        <div><span>进度比例</span><b>{{r.samples?percent(r.ratio):'—'}}</b><small>有效区间 {{r.samples}}</small></div>
        <div><span>疑似卡顿</span><b :class="{offline:r.stalls}">{{r.samples>=2?r.stalls+' 次':'—'}}</b>
          <div class="spark" v-if="r.history?.length" aria-label="最近有效区间的进度比例">
            <i v-for="(v,i) in r.history" :key="i" :class="v<.7?'offline':'online'" :style="{height:percent(v)}" :title="percent(v)"/>
          </div>
          <small v-else>等待有效上报</small>
        </div>
      </div>
      <div class="line foot">
        <span class="event-totals"><span>开始 {{r.starts}} · 停止 {{r.stops}}</span><span>媒体请求 {{r.requests}} · 跨域跳转 {{r.redirects}}</span></span>
        <span>{{r.linked && r.stops?'已停止':r.paused?'已暂停':'最近活动'}} · {{clock(r.last)}}</span>
      </div>
      <p v-if="!r.linked" class="reason">缺少播放会话或设备与影片标识，仅汇总请求，无法判断卡顿。</p>
      <p v-else-if="!r.progress" class="reason">尚未收到进度上报，无法判断播放是否流畅。</p>
      <p v-else-if="r.lastStall" class="reason">最近一次疑似卡顿出现在 {{clock(r.lastStall)}}，请结合播放器表现核对。</p>
      <details class="events" v-if="r.events?.length">
        <summary>查看最近 {{r.events.length}} 条事件</summary>
        <ol class="spine-story">
          <li v-for="(event,index) in r.events" :key="index">
            <time :datetime="event.at">{{clock(event.at)}}</time>
            <span>{{labels[event.kind]}}</span>
            <b v-if="event.percent!=null" :class="event.percent<70?'warning':'online'">{{event.percent}}%</b>
          </li>
        </ol>
      </details>
    </article>
  </section>
  </div>
</template>

<style scoped>
.observer {display:grid;grid-template-columns:minmax(0,1fr);gap:20px;container-type:inline-size}
.watch {min-height:0}
.counts {background:var(--subtle);border:1px solid var(--line);border-radius:16px;padding:18px}
.counts>div+div {padding-left:18px;border-left:1px solid var(--line)}
.notes {margin-top:10px}
@container(max-width:580px){
  .counts {padding:12px}
  .counts>div+div {padding-left:0;border:0}
}
.watch-actions,.watch-actions span {display:flex;align-items:center;gap:12px}
.watch-actions span {font-size:13px;color:var(--muted);gap:7px}
.watch-actions .online {color:var(--green)}
.guide {padding:22px 0 14px;flex:1}
.guide ol {counter-reset:step;margin:16px 0 0;padding:0;list-style:none;color:var(--muted);font-size:14px}
.guide li {position:relative;display:flex;gap:12px;align-items:baseline;min-height:26px}
.guide li::before {counter-increment:step;content:counter(step);flex:none;width:24px;line-height:24px;text-align:center;background:var(--subtle);border:1px solid var(--line);border-radius:50%;color:var(--gold);font-size:13px}
.guide li:not(:last-child) {padding-bottom:14px}
.guide li:not(:last-child)::after {content:"";position:absolute;top:26px;left:13px;bottom:0;border-left:1px solid var(--line)}
.expiry {margin-top:14px;flex-wrap:wrap;gap:4px}
.record {padding:var(--inset);min-width:0}
.identity-line,.foot {flex-wrap:wrap;gap:12px}
.identity-line p {margin-top:6px}
.watch p,.sessions p,.notes,.foot,.counts span,.readings span {color:var(--muted);font-size:14px}
.counts,.readings {display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:12px;margin-top:18px}
.foot {padding-top:18px;border-top:1px solid var(--line)}
.counts strong,.readings b {display:block;font-size:22px;line-height:1.25;margin-top:5px;overflow-wrap:anywhere}
.sessions {display:grid;gap:14px;grid-template-columns:minmax(0,1fr)}
.identity-line h3 {font-size:18px;overflow-wrap:anywhere}
.identity-line h3 span {color:var(--muted);font-weight:400;font-size:14px}
.readings small,.spark {display:flex;margin-top:6px;min-height:20px;font-size:13px;color:var(--muted)}
.spark {align-items:end;gap:3px;height:20px}
.spark i {display:block;min-height:2px;width:7px;background:currentColor;border-radius:2px}
.foot {margin-top:20px;gap:6px 16px}
.event-totals {display:flex;flex-wrap:wrap;gap:6px 14px}
.events {font-size:14px;margin-top:10px}
.events summary {cursor:pointer;color:var(--gold);padding:6px 0}
.events ol {list-style:none;margin:4px 0 0;padding:0}
.events li {display:grid;grid-template-columns:auto 1fr auto;align-items:center;gap:14px;border-top:1px solid var(--line);padding:9px 0}
.events time {color:var(--muted)}
.reason,.notes p {line-height:1.7}
.reason {margin-top:8px}
.notes details {margin-top:6px}
.notes summary {cursor:pointer;padding:8px 0;color:var(--gold)}
.watch [role=alert] {margin-top:12px}
.beam-wrap {position:relative;isolation:isolate}
.beam-wrap::before {content:"";pointer-events:none;position:absolute;inset:-1px;border:1px solid #7ddcbb66;border-radius:inherit}
@property --beam-angle {syntax:"<angle>";initial-value:0deg;inherits:false}
@media(prefers-reduced-motion:no-preference){
  @supports (mask-composite:exclude) {
    .beam-wrap::before {border:none;padding:1px;background:conic-gradient(from var(--beam-angle),transparent 76%,#7ddcbb88,transparent);mask:linear-gradient(#000 0 0) content-box,linear-gradient(#000 0 0);mask-composite:exclude;animation:beamSpin 8s linear infinite}
    @keyframes beamSpin {to{--beam-angle:360deg}}
  }
  @supports(animation-timeline:view()){
    .spine-story li {animation:trace linear backwards;animation-timeline:view();animation-range:entry 0% entry 100%}
    @keyframes trace {from{opacity:.65;transform:translateY(4px)}}
  }
}
@container(max-width:490px){
  .readings {grid-template-columns:repeat(2,minmax(0,1fr));gap:14px}
  .identity-line {align-items:start;gap:8px}
  .diag-toolbar button {padding-inline:10px}
}
@container(max-width:460px){
  .counts {grid-template-columns:repeat(2,minmax(0,1fr))}
  .watch-actions {gap:6px}
  .diag-toolbar {font-size:13px}
}
</style>
