<script setup>
import {computed,onMounted,onUnmounted,ref} from 'vue'
import Icon from './Icon.vue'

const props=defineProps(['api','nodes'])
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
  if(closed || pending.value)return
  clearTimeout(timeout)
  pending.value=action || 'refresh'
  try{
    data.value=action ? await props.api('/api/diagnostics','POST',{action},{'X-Panel-Action':'diagnostics'}) : await props.api('/api/diagnostics')
    synced.value=clock(Date.now())
    error.value=''
  }catch(e){error.value=e.message}
  finally{
    pending.value=''
    if(!closed && !document.hidden && (active.value || rows.value.length || error.value)){
      timeout=setTimeout(()=>sync(),active.value?5000:15000)
    }
  }
}
function visible(){
  if(document.hidden)clearTimeout(timeout)
  else sync()
}
onMounted(()=>{document.addEventListener('visibilitychange',visible);sync()})
onUnmounted(()=>{closed=true;clearTimeout(timeout);document.removeEventListener('visibilitychange',visible)})
</script>

<template>
  <section class="card watch">
    <div class="line controls">
      <div>
        <h2 :class="{online:active}"><Icon name="activity"/>{{!data?'读取中…':active?'正在观察':rows.length?'观察已结束':'仅观察播放行为'}}</h2>
        <p v-if="active">每 5 秒刷新 · {{clock(data.until)}} 自动停止 · 不切换线路</p>
        <p v-else-if="rows.length">记录将在 {{clock(data.clearAt)}} 清空。再次开始会替换本次记录。</p>
        <p v-else>最多观察 5 分钟，可随时停止。所有节点保持当前播放方式。</p>
      </div>
      <div class="tools">
        <button class="soft" :disabled="!!pending" @click="sync()"><Icon name="refresh" :class="{spin:pending==='refresh'}"/>刷新</button>
        <button v-if="!active && rows.length" class="danger" :disabled="!!pending" @click="sync('clear')">清空记录</button>
        <button v-if="data" class="primary" :disabled="!!pending" @click="sync(active?'stop':'start')">{{active?'停止观察':'开始观察'}}</button>
      </div>
    </div>
    <div v-if="error" role="alert">{{error}}</div>
    <div v-if="active || rows.length" class="counts">
      <div v-for="[label,value] in totals" :key="label"><span>{{label}}</span><strong>{{value}}</strong></div>
    </div>
  </section>
  <section v-if="!rows.length && data" class="card guide">
    <h2>{{active?'等待播放器请求':'怎么测试直连'}}</h2>
    <ol>
      <li>在「节点」确认测试线路使用普通代理。开始观察后，重新打开一集视频。</li>
      <li>正常播放约 60 秒，拖动一次进度条，再播放 20～30 秒后退出。回到这里查看重复请求和进度上报。</li>
      <li>遇到卡顿时记下时间，方便对照最近一次活动。完成测试后点「停止观察」。</li>
    </ol>
  </section>
  <section v-else-if="rows.length" class="sessions" aria-label="播放记录">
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
        <ol>
          <li v-for="(event,index) in r.events" :key="index">
            <time :datetime="event.at">{{clock(event.at)}}</time>
            <span>{{labels[event.kind]}}</span>
            <b v-if="event.percent!=null" :class="event.percent<70?'warning':'online'">{{event.percent}}%</b>
          </li>
        </ol>
      </details>
    </article>
  </section>
  <aside class="notes">
    <p>面板只能看到经过 VPS 的请求。跳转后，手机直接向视频源发起的重试不可见。</p>
    <details>
      <summary>如何判断重复请求和疑似卡顿</summary>
      <p>同一会话在 10 秒内再次请求同一资源的相同字节区间，会计为重复。预加载和拖动也可能产生重复请求。</p>
      <p>进度比例按实际播放进度与对应倍速下应播放的时长计算。连续两个有效区间低于 70% 记一次疑似卡顿。已识别的暂停、跳转和倍速变化会跳过，短柱图展示最近 12 个有效区间。</p>
      <p>只在内存中保留最近 32 条记录。停止后保留 30 分钟，重启服务后清空。源编号用于区分媒体源，不显示视频地址。</p>
    </details>
  </aside>
</template>

<style scoped>
.watch,.record,.guide {padding:22px 24px;min-width:0}
.controls,.identity-line,.foot,.controls .tools {flex-wrap:wrap;gap:14px}
.controls h2 {display:flex;align-items:center;gap:9px}
.controls p,.identity-line p {margin-top:6px}
.watch p,.sessions p,.notes,.foot,.counts span,.readings span {color:var(--muted);font-size:14px}
.counts,.readings {display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:18px;margin-top:20px}
.counts,.foot {padding-top:18px;border-top:1px solid var(--line)}
.counts strong,.readings b {display:block;font-size:25px;line-height:1.25;margin-top:5px;overflow-wrap:anywhere}
.guide h2,.notes summary {color:var(--gold)}
.guide ol {padding-left:22px;line-height:1.75;margin:16px 0 0}
.guide li+li {margin-top:8px}
.guide li::marker {color:var(--muted)}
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
.notes summary {cursor:pointer;padding:8px 0}
.watch [role=alert] {margin-top:12px}
@media(max-width:640px){
  .watch,.record,.guide {padding:16px}
  .counts,.readings {grid-template-columns:repeat(2,minmax(0,1fr));gap:14px}
  .controls .tools {width:100%;gap:6px}
  .controls button {padding-inline:8px}
  .identity-line {align-items:start;gap:8px}
  .counts strong,.readings b {font-size:22px}
}
</style>
