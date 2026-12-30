<script setup>
import {ref,computed,onMounted,onUnmounted} from 'vue'
import Icon from './Icon.vue'

const props=defineProps({api:Function,nodes:Array,storage:Boolean})
const data=ref(null), pending=ref(false), error=ref(''), filter=ref(0)
const names=computed(()=>new Map(props.nodes?.map(n=>[n.id,n.name])))
const rows=computed(()=>[...data.value.items,...data.value.recent].filter(r=>!filter.value||filter.value===r.Node).slice(0,12))
const band={unknown:'码率未知',low:'低码率',medium:'中码率',high:'高码率'}
const status={unknown:'样本不足',observe:'观察中',healthy:'达标',degraded:'降级',failed:'请求失败',short_play_ignored:'短播忽略'}
const reason={both_failed:'双线路异常，暂缓切换',retry:'同集快速重试',blocked:'临时熔断',peak:'时段风险',probe:'恢复试播',default:'优先直连'}
const time=n=>n?new Date(n*1000).toLocaleString('zh-CN',{hour12:false}):'等待首次清理'
const slot=h=>(h===8?'早高峰候选 · ':h>=18?'晚高峰候选 · ':'')+h+'–'+(h+2)+' 时'
const fmt=n=>n?n.toFixed(1)+' 秒':'—'
const mb=n=>(n/1048576).toFixed(1)+' MB'
let timer
async function refresh(row,all=false){
  if(pending.value)return
  if(row&&!confirm('清除该节点'+(all?'所有设备':'当前设备')+'的分流学习记录？'))return
  pending.value=true
  try{
    const url='/api/routing?node='+filter.value
    data.value=await (row?props.api(url,'POST',{node:row.Node,device:all?'':row.Device},{'X-Panel-Action':'reset-learning'}):props.api(url))
    error.value=''
  }catch(e){error.value=e.message}
  finally{pending.value=false}
}
onMounted(()=>{
  refresh()
  if(!props.storage)timer=setInterval(()=>{if(!document.hidden)refresh()},15000)
})
onUnmounted(()=>clearInterval(timer))
</script>

<template>
  <p v-if="error" role="alert">{{error}}</p>
  <p v-if="data?.pressure" role="alert">SQLite 已用空间达到 256 MiB，请检查存储余量。系统将提前清理统计。</p>
  <p v-if="data?.failure" role="alert">统计写入或清理异常，请检查 SQLite 和可用空间。</p>
  <dl v-if="storage && data">
    <div><dt>数据页 / 库文件</dt><dd>{{mb(data.used)}} / {{mb(data.size)}}</dd></div>
    <div><dt>流量明细</dt><dd>{{data.events.toLocaleString()}} / 200,000</dd></div>
    <div><dt>上次清理</dt><dd>{{time(data.last)}}</dd></div>
    <div><dt>下次清理</dt><dd>{{time(data.next)}}</dd></div>
  </dl>
  <section v-else-if="!storage && data" class="card routing">
    <div class="line">
      <h2>智能分流</h2>
      <button class="soft" :disabled="pending" @click="refresh()"><Icon name="refresh"/>刷新</button>
    </div>
    <div class="line">
      <p>北京时间 · {{slot(data.slot)}}</p>
      <select v-model="filter" :disabled="pending" @change="refresh()" aria-label="筛选节点">
        <option :value="0">全部节点</option>
        <option v-for="n in nodes" :key="n.id" :value="n.id">{{n.name}}</option>
      </select>
    </div>
    <button v-if="filter" class="link danger" :disabled="pending" @click="refresh({Node:filter},true)">清除选中节点学习记录</button>
    <p v-if="!rows.length">在节点编辑中选择「智能分流」，开始播放后可查看线路和评分。</p>
    <details v-for="(r,i) in rows" :key="[r.Node,r.Device,r.At,i].join('-')">
      <summary>{{names.get(r.Node)}} · {{band[r.Band]}} · {{r.Route==='vps'?'VPS':'直连'}} · {{status[r.Status]}} {{r.Score>=0?r.Score+' 分':''}}</summary>
      <p>{{time(r.At)}} · {{slot(r.Slot)}} · 设备 {{r.Device.slice(0,6)||'未知'}} · 源 {{r.Source.slice(0,6)}}</p>
      <p>{{reason[r.Reason]}} · {{r.Recommendation==='both_failed'?'两条线路均异常，请检查片源和权限':r.Recommendation==='vps'?'建议 VPS':'建议直连'}} · {{r.AutomaticThreshold?'自动达标线':'历史达标线'}} {{r.Threshold}} 分 · 置信度 {{({low:'低',medium:'中',high:'高'})[r.Confidence]}}</p>
      <p>首段推进 {{fmt(r.Startup)}} · 推进率 {{r.Samples?Math.round(r.Ratio*100)+'%':'—'}} · 拖动恢复 {{fmt(r.Seek)}}</p>
      <p v-if="r.AutomaticThreshold">本次选路前 · {{r.FeedbackCount}} 次有效反馈 · {{r.ThresholdAdjusted?'已自动调整':'使用初始达标线'}}</p>
      <p>历史样本 {{r.Total}} 次 / {{r.Days}} 天{{r.Risk?' · 高风险时段':''}}<template v-if="r.ProbeAfter"> · 允许试播 {{time(r.ProbeAfter)}}</template></p>
      <p v-if="r.Upstream">上游 HTTP {{r.Upstream}} · 响应头 {{r.FirstByteMS}} ms</p>
      <div class="tools">
        <button v-if="r.Device" class="link" :disabled="pending" @click="refresh(r)">清除此设备记录</button>
        <button class="link danger" :disabled="pending" @click="refresh(r,true)">清除本节点记录</button>
      </div>
    </details>
  </section>
</template>
<style scoped>
.routing{padding:20px;display:grid;gap:14px;min-width:0}
select{max-width:45%;color:var(--text);background:var(--field);border:1px solid var(--line);padding:8px;border-radius:10px}
details{border-top:1px solid var(--line);padding-top:12px;overflow-wrap:anywhere}
summary{cursor:pointer;font-weight:600}
p,.tools{font-size:14px;line-height:1.8;color:var(--muted)}
details p,.tools{margin-top:8px}
</style>
