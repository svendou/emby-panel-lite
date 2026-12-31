<script setup>
import {computed} from 'vue'
import {mediaRoute} from '../history'
const props=defineProps({trends:Array,load:Object})
const periods=['24–18','18–12','12–6','6–0']
const effects=computed(()=>{
  const total=field=>(props.trends||[]).reduce((sum,row)=>sum+(row[field]||0),0)
  const n=total('Verified'), helped=total('Helped')
  return {n,helped,rate:n?Math.round(helped/n*100)+'%':'—',waiting:total('Uncertain'),isolated:total('Isolated')}
})
const rows=computed(()=>['direct','vps'].map(route=>{
  const values=(props.trends||[]).filter(v=>v.Route===route)
  const sum=k=>values.reduce((n,v)=>n+v[k],0)
  const mean=items=>{
    const n=items.reduce((s,v)=>s+v.Scored,0)
    return n?Math.round(items.reduce((s,v)=>s+v.Scored*v.Average,0)/n):null
  }
  return {route,score:mean(values),plays:sum('Plays'),bad:sum('Bad'),completed:sum('Completed'),replays:sum('Replays'),
    buckets:periods.map((_,i)=>mean(values.filter(v=>v.Bucket===3-i)))}
}))
</script>
<template>
  <section class="trends" aria-label="近 24 小时线路质量">
    <div class="trend" v-for="r in rows" :key="r.route">
      <div class="heading"><b :class="mediaRoute(r.route).tone">{{mediaRoute(r.route).label}}</b>近 24 小时 · {{r.plays}} 次</div>
      <div class="metric">
        <strong>{{r.score??'—'}}<small> 平均分</small></strong>
        <div class="bars" aria-label="每六小时均分，左侧最早">
          <span v-for="(v,i) in r.buckets" :key="i" :title="periods[i]+' 小时前 · '+(v??'无样本')" :style="{'--value':(v??0)+'%'}">{{v??'–'}}</span>
        </div>
      </div>
      <small>完播 {{r.completed}} · 异常 {{r.bad}} · 快速重播 {{r.replays}}</small>
    </div>
    <div class="trend" v-if="load">
      <div class="heading"><b>VPS 上行</b>全站 · {{load.streams}} 个媒体请求</div>
      <div class="metric"><strong>{{load.mbps.toFixed(1)}} <small>Mbps</small></strong></div>
      <small>近 10 秒均值 · {{load.capacity?'容量 '+load.capacity+' Mbps':'未设置容量'}}</small>
    </div>
  </section>
  <details class="effects">
    <summary>
      <span>近 24 小时 · 分流有效率 <b>{{effects.rate}}</b></span>
      <span>有效 {{effects.helped}} / 已验证 {{effects.n}}</span>
      <span>待确认或证据不足 {{effects.waiting}}</span>
      <span>疑似片源异常 {{effects.isolated}} 次</span>
      <span class="more">计算规则</span>
    </summary>
    <p>只比较同一设备、同集、同网络、同片源与码率档的直连转 VPS 播放。VPS 提升至少 10 分且达标或完播，才算有效。停止后 60 秒内再次重播会撤销改善结论。</p>
    <p>样本不足和疑似片源异常不计入有效率。没有可比较的记录时显示「—」。</p>
  </details>
  <p class="hint">趋势从左至右每 6 小时一组，均分排除参考分。异常含失败、降级和疑似卡顿。</p>
</template>
<style scoped>
.effects {margin:4px 0 10px;border-bottom:1px solid var(--line);padding-bottom:12px}
.effects summary {display:flex;gap:8px 20px;flex-wrap:wrap;align-items:center;color:var(--muted);font-size:13px}
.effects summary::-webkit-details-marker {display:none}
.effects summary span:first-child {color:var(--ink)}
.effects b {color:var(--green);font-size:17px;padding-left:5px}
.effects .more {margin-left:auto;color:var(--gold)}
.effects p {font-size:13px;margin-top:8px;line-height:1.65}
.trends {display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:12px;margin:18px 0 8px}
.trend {background:var(--subtle);border:1px solid var(--line);border-radius:14px;padding:14px 16px;font-variant-numeric:tabular-nums}
.heading,.metric {display:flex;align-items:center;justify-content:space-between;gap:6px;flex-wrap:wrap}
.heading,small,.hint {font-size:12px;color:var(--muted);font-weight:400}
.heading b {font-size:15px}
.metric {margin:9px 0}
strong {font-size:24px;color:var(--ink)}
.bars {display:flex;gap:4px}
.bars span {width:27px;text-align:center;line-height:27px;font-size:12px;border-radius:5px;background:linear-gradient(to top,#8ed8bf28 var(--value),var(--field) var(--value))}
@media(max-width:1050px){.trends{grid-template-columns:1fr 1fr}.trend:last-child{grid-column:1/-1;display:flex;align-items:center;gap:12px;flex-wrap:wrap}}
@media(max-width:620px){.trends{grid-template-columns:1fr;gap:8px}.trend{padding:10px 12px}.metric{margin:3px 0}.trend:last-child{gap:6px 14px}.heading{flex:1;white-space:nowrap}}
</style>
