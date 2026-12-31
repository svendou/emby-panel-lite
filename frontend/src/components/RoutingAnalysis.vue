<script setup>
import {viewZone,zoneLabel} from '../viewZone'
import {computed,onMounted,ref} from 'vue'
import PanelSelect from './PanelSelect.vue'
import DecisionView from './DecisionView.vue'
import Icon from './Icon.vue'
import {band,grade,reason} from '../decisions'

const props=defineProps({api:Function,nodes:Array})
const dayPicker=ref(null)
const data=ref(null),pending=ref(false),error=ref(''),node=ref(0),page=ref(0)
const search=ref(''),tier=ref(''),dateIndex=ref(6),expanded=ref(0),history=ref(null),detailError=ref('')
const names=computed(()=>new Map(props.nodes.map(n=>[n.id,n.name])))
const tiers=[{value:'',label:'全部码率'},...Object.entries(band).map(([value,label])=>({value,label}))]
const causes={retry:'故障重试',replay:'快速重播',blocked:'异常保护',peak:'时段风险',better:'均分优势',network:'网络指定',manual:'设备指定',cold:'相似播放',regional:'区域异常',proven:'历史改善'}
const reasons=computed(()=>Object.entries(data.value.Reasons).sort((a,b)=>b[1]-a[1]))
const relay=computed(()=>data.value.Relay)
const unpaired=r=>Math.max(0,r.Plays-r.Verified-r.Insufficient-r.Pending-r.Isolated)
const total=computed(()=>data.value.Direct.Plays+relay.value.Plays)
const percent=(n,d)=>d?Number((100*n/d).toFixed(1))+'%':'—'
const average=r=>r.Scored?(r.Score/r.Scored).toFixed(1):'—'
const gain=r=>r.Pairs?(r.Gain>0?'+':'')+(r.Gain/r.Pairs).toFixed(1):'—'
function size(n){
 const i=n>=2**40?4:n>=2**30?3:n>=2**20?2:n>=1024?1:0
 return Number((n/1024**i).toFixed(1))+' '+['B','KB','MB','GB','TB'][i]
}
const date=t=>new Date(t*1000).toLocaleString('zh-CN',{timeZone:viewZone.value,month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',hour12:false})
const daily=computed(()=>data.value.Days[dateIndex.value])
const series=computed(()=>['Direct','Relay'].map((key,i)=>{
 const points=data.value.Days.map((d,j)=>d[key].Scored?{x:100*j/6,y:100-d[key].Score/d[key].Scored}:null)
 return {key,label:i?'VPS':'直连',tone:i?'warning':'online',points,
   path:points.map((p,j)=>p?((points[j-1]?'L':'M')+p.x+' '+p.y):'').join(' ')}
}))
function selectDate(e){
 const i=dateIndex.value
 const next={ArrowLeft:Math.max(0,i-1),ArrowRight:Math.min(6,i+1),Home:0,End:6}[e.key]
 if(next===undefined)return
 e.preventDefault()
 dateIndex.value=next
 dayPicker.value.children[next].focus({preventScroll:true})
}
async function load(next=0){
 if(pending.value)return
 pending.value=true
 error.value=''
 expanded.value=0
 const query=new URLSearchParams({node:node.value,page:next,search:search.value.trim(),band:tier.value})
 try{
  const result=await props.api('/api/routing/analysis?'+query)
  if(next&&!result.Groups.length){pending.value=false;return await load()}
  data.value=result
  page.value=next
  dateIndex.value=6
 }catch(e){error.value=e.message;data.value=null}
 finally{pending.value=false}
}
async function toggle(id){
 if(expanded.value===id){expanded.value=0;return}
 expanded.value=id
 history.value=null
 detailError.value=''
 try{
  const list=await props.api('/api/routing/analysis?group='+id)
  if(expanded.value===id)history.value=list
 }catch(e){if(expanded.value===id)detailError.value=e.message}
}
onMounted(()=>load())
</script>
<template>
  <section class="card diag-card analysis reveal-item" :aria-busy="pending">
    <div class="diag-head">
      <h2><Icon name="trend"/>近七日分流效果</h2>
      <div class="tools-row">
        <PanelSelect v-if="nodes.length>1" label="筛选智能节点" v-model="node" :disabled="pending"
          :options="[{value:0,label:'全部智能节点'},...nodes.map(n=>({value:n.id,label:n.name}))]" @change="load()"/>
        <button class="icon" aria-label="刷新效果分析" :disabled="pending" @click="load(page)"><Icon name="refresh" :class="{spin:pending}"/></button>
      </div>
    </div>
    <p v-if="error" role="alert">{{error}}</p>
    <div v-else-if="!data" class="diag-loading analysis-loading"/>
    <div v-else-if="!total" class="diag-center">近七日暂无可分析的播放</div>
    <template v-else>
      <dl class="metrics">
        <div><dt>播放次数</dt><dd>{{total.toLocaleString('zh-CN')}}</dd></div>
        <div><dt>直连占比</dt><dd>{{percent(data.Direct.Plays,total)}}</dd></div>
        <div><dt>VPS 占比</dt><dd>{{percent(relay.Plays,total)}}</dd></div>
        <div><dt>切换改善率</dt><dd class="online">{{percent(relay.Helped,relay.Verified)}}</dd></div>
        <div><dt>配对分差</dt><dd :class="{online:relay.Gain>0,danger:relay.Gain<0}">{{gain(relay)}}</dd></div>
        <div><dt>中转流量</dt><dd>{{size(relay.Bytes)}}</dd></div>
      </dl>
      <div class="visuals">
        <section class="scores">
          <div class="split">
            <h3>每日均分</h3>
            <div class="legend"><span v-for="s in series" :key="s.key" :class="s.tone">{{s.label}} {{average(data[s.key])}}</span></div>
          </div>
          <div class="plot">
            <div v-for="v in [100,75,50,25,0]" :key="v" class="rule" :style="{top:(100-v)+'%'}"><span>{{v}}</span></div>
            <div class="lines">
              <div class="cursor" :style="{left:100*dateIndex/6+'%'}"/>
              <template v-for="s in series" :key="s.key">
                <svg aria-hidden="true" viewBox="0 0 100 100" preserveAspectRatio="none" :class="s.tone"><path :d="s.path" stroke="currentColor" stroke-width="2.4" vector-effect="non-scaling-stroke" fill="none"/></svg>
                <template v-for="(p,i) in s.points" :key="i">
                  <i v-if="p" :class="[s.tone,{selected:i===dateIndex}]" :style="{top:p.y+'%',left:p.x+'%'}"/>
                </template>
              </template>
            </div>
            <div class="days" ref="dayPicker" role="group" aria-label="选择日期" @keydown="selectDate">
              <button v-for="(d,i) in data.Days" :key="d.Date" :tabindex="i===dateIndex?0:-1" :aria-pressed="i===dateIndex"
                :aria-label="d.Date+' 直连 '+average(d.Direct)+' VPS '+average(d.Relay)" @mouseenter="dateIndex=i" @focus="dateIndex=i" @click="dateIndex=i">
                <span class="month">{{d.Date.slice(5,7)}}/</span>{{d.Date.slice(8)}}
              </button>
            </div>
          </div>
          <div class="readout" aria-live="polite"><span>{{daily.Date.slice(5).replace('-','/')}}</span>
            <span v-for="s in series" :key="s.key">{{s.label}} {{daily[s.key].Plays}} 次 <b>{{daily[s.key].Scored?average(daily[s.key])+' 分':'未评分'}}</b></span>
          </div>
        </section>
        <section class="causes">
          <div class="split"><h3>中转触发原因</h3><span>{{relay.Plays}} 次</span></div>
          <div v-if="!relay.Plays" class="diag-center">暂无中转</div>
          <div v-for="[key,n] in reasons" :key="key" class="cause" :title="reason[key]">
            <span>{{causes[key]||'其他'}}</span>
            <div class="track"><i :style="{width:percent(n,relay.Plays)}"/></div>
            <span>{{percent(n,relay.Plays)}}</span>
          </div>
        </section>
      </div>
      <div class="totals outcomes">
        <span>已验证 <b>{{relay.Verified}}</b></span><span>有效改善 <b class="online">{{relay.Helped}}</b></span>
        <span>未明显改善 <b class="warning">{{relay.Verified-relay.Helped}}</b></span>
        <span>其中再次重播 <b>{{relay.Reopened}}</b></span><span>证据不足 <b>{{relay.Insufficient}}</b></span>
        <span>待确认 <b>{{relay.Pending}}</b></span><span>疑似片源异常 <b>{{relay.Isolated}}</b></span><span>无直连配对 <b>{{unpaired(relay)}}</b></span>
      </div>
      <div class="split group-tools">
        <h3>中转分组</h3>
        <form @submit.prevent="load()">
          <input type="search" aria-label="搜索设备、网络或片源" placeholder="设备、网络或片源" v-model="search" maxlength="32" :disabled="pending" @input="!$event.target.value&&load()">
          <PanelSelect label="筛选码率" :options="tiers" v-model="tier" :disabled="pending" @change="load()"/>
          <button class="soft" :disabled="pending">筛选</button>
        </form>
      </div>
      <p v-if="!data.Groups.length" class="empty">暂无匹配的中转分组</p>
      <template v-else>
        <div class="group-row column-names"><span v-for="s in ['节点','设备','网络','片源','码率','中转流量','改善 / 已验证','未明显改善','证据不足']" :key="s">{{s}}</span></div>
        <div v-for="g in data.Groups" :key="g.ID" class="group">
          <button type="button" class="group-row" :aria-expanded="expanded===g.ID" @click="toggle(g.ID)">
            <span :title="names.get(g.Node)">{{names.get(g.Node)}}</span>
            <span :title="g.DeviceAlias||g.Device">{{g.DeviceAlias||g.Device.slice(0,8)}}</span>
            <span :title="g.NetworkAlias||g.Network">{{g.NetworkAlias||g.Network.slice(0,8)||'未知'}}</span>
            <span><em>片源 </em>{{g.Source.slice(0,8)||'未知'}}</span>
            <span>{{band[g.Band]||'未知'}}</span>
            <span><em>流量 </em>{{size(g.Bytes)}}</span>
            <span><em>改善 / 已验证 </em>{{g.Helped}} / {{g.Verified}}</span>
            <span :class="{warning:g.Verified>g.Helped}"><em>未明显改善 </em>{{g.Verified-g.Helped}}</span>
            <span><em>证据不足 </em>{{g.Insufficient}}</span>
            <Icon name="down"/>
          </button>
          <div v-if="expanded===g.ID" class="detail">
            <dl class="identity">
              <div><dt>节点</dt><dd>{{names.get(g.Node)}}</dd></div>
              <div><dt>设备</dt><dd>{{g.DeviceAlias}} {{g.Device.slice(0,8)}}</dd></div>
              <div><dt>网络</dt><dd>{{g.NetworkAlias}} {{g.Network.slice(0,8)||'未知'}}</dd></div>
            </dl>
            <div class="totals"><span>中转 {{g.Plays}} 次</span><span>无直连配对 {{unpaired(g)}}</span><span>再次重播 {{g.Reopened}}</span><span>待确认 {{g.Pending}}</span><span>疑似片源异常 {{g.Isolated}}</span><span>配对分差 {{gain(g)}}</span></div>
            <p v-if="detailError" role="alert">{{detailError}}</p>
            <p v-else-if="!history">正在读取决策快照…</p>
            <p v-else-if="!history.length">近 24 小时没有可查看的中转决策</p>
            <details v-for="(item,i) in history" :key="i">
              <summary>{{date(item.At)}} · {{causes[item.Decision.Reason]||'中转'}} · {{item.Isolated?'疑似片源异常':grade[item.Effect?.Grade]||'无配对'}}</summary>
              <DecisionView :decision="item.Decision"/>
            </details>
          </div>
        </div>
      </template>
      <div class="pager" v-if="page||data.More">
        <button :disabled="pending||!page" @click="load(page-1)">上一页</button>
        <span>第 {{page+1}} 页</span>
        <button :disabled="pending||!data.More" @click="load(page+1)">下一页</button>
      </div>
      <details class="help"><summary>统计口径</summary>
        <p>按{{zoneLabel}}统计近七个自然日已归档的智能分流播放。仅记录的短播不计入次数，临时评分不计入均分。中转流量只含归档前可关联到这些会话的媒体字节。</p>
        <p>改善率只比较相同条件下直连转 VPS 的已验证配对。提高至少 10 分并达标或完播算改善。60 秒内再次重播会撤销改善，计入未明显改善，不参与平均分差。证据不足、待确认和疑似片源异常不参与改善率。</p>
        <p>分组按未明显改善次数排序，可展开查看近 24 小时最近 10 条中转决策。搜索支持设备及网络备注、匿名编号和片源编号，仅筛选下方分组。</p>
      </details>
    </template>
  </section>
</template>
<style scoped>
.analysis{font-size:14px}
.analysis-loading{height:clamp(420px,50vh,600px);background:linear-gradient(var(--subtle) 94px,transparent 94px 116px,var(--subtle) 116px 370px,transparent 370px 392px,var(--subtle) 392px)}
.readout b{white-space:nowrap;font-weight:500;color:var(--ink);margin-left:4px}
@media(prefers-reduced-motion:no-preference){
 @supports (animation-timeline:view()){
  .visuals{animation:chart-in linear backwards;animation-timeline:view();animation-range:entry 0% entry 60%}
 }
}
.diag-head,.split,.totals,.group-tools form,.pager,.readout,.tools-row,.legend{display:flex;align-items:center;gap:12px;flex-wrap:wrap}
.split{justify-content:space-between}
.tools-row{max-width:100%;flex-wrap:nowrap}
.metrics{display:grid;grid-template-columns:repeat(6,minmax(0,1fr));gap:18px 8px;padding:23px 0;margin:17px 0 23px;border-block:1px solid var(--line)}
.metrics div{display:grid;justify-content:stretch;gap:5px;border:none;align-content:start}
.metrics div+div{border-left:1px solid var(--line);padding-left:clamp(10px,2vw,30px)}
dt,.totals,.readout,.column-names,.causes .split span,.help{color:var(--muted)}
dd{font-size:clamp(21px,2vw,29px);line-height:1.3;text-align:left;letter-spacing:-.025em}
.visuals{display:grid;grid-template-columns:1.95fr 1fr;gap:clamp(20px,3vw,44px)}
.causes{border-left:1px solid var(--line);padding-left:clamp(20px,3vw,44px)}
.legend span{display:flex;align-items:center;gap:8px}
.legend span:before{content:"";width:16px;height:3px;background:currentColor;border-radius:2px}
.cause{display:grid;align-items:center;gap:16px;grid-template-columns:4em 1fr 4em;margin-top:19px}
.cause span:last-child{text-align:right}
.track,.track i{display:block;height:7px;border-radius:5px}
.track{background:var(--subtle)}
.track i{background:var(--gold)}
.plot{position:relative;height:160px;margin:28px 0 48px 31px;color:var(--muted)}
.rule,.lines,.days,.lines svg,.cursor{position:absolute;inset:0}
.rule{border-top:1px dashed var(--line);bottom:auto}
.rule span{position:absolute;right:calc(100% + 8px);transform:translateY(-50%);font-size:13px}
.lines{inset-inline:calc(100% / 14)}
.lines svg{width:100%;height:100%;overflow:visible}
.lines i{position:absolute;transform:translate(-50%,-50%);width:9px;height:9px;border-radius:50%;border:2px solid currentColor;background:var(--surface)}
.lines i.selected{background:currentColor;box-shadow:0 0 0 4px color-mix(in srgb,currentColor 15%,transparent)}
.cursor{border-left:1px solid #ffffff3b}
.days{display:grid;grid-template-columns:repeat(7,minmax(0,1fr));bottom:-41px}
.days button{display:flex;align-items:flex-end;gap:0;padding:0 0 6px}
.days button:hover{background:none}
.days [aria-pressed=true]{color:var(--ink);font-weight:600}
.readout{justify-content:center;gap:6px 18px}
.outcomes{display:grid;grid-template-columns:repeat(4,minmax(0,1fr))}
.totals{padding:18px 0;gap:12px 26px;border-block:1px solid var(--line);margin-top:22px}
.totals b{font-size:16px;margin-left:4px}
.group-tools{margin:20px 0 14px}
.group-tools form{gap:8px;display:grid;grid-template-columns:minmax(0,220px) 130px auto}
.group-tools .soft{height:45px}
.analysis :deep(.panel-select){width:100%}
.tools-row{display:grid;grid-template-columns:minmax(0,auto) 44px;gap:8px}
.tools-row .icon{width:44px;height:44px}
.tools-row:has(>button:only-child){display:flex}
.group-tools input[type=search]{margin:0;min-width:0;height:45px;font-size:14px;border-color:var(--line)}
.group-tools input[type=search]:focus{border-color:var(--gold)}
.group-row{display:grid;align-items:center;width:100%;grid-template-columns:1.15fr 1.1fr 1fr 1fr 1fr 1fr 1.1fr 1fr .9fr 18px;padding:14px 8px;gap:10px;text-align:left;color:var(--ink)}
.column-names{color:var(--muted);padding-block:10px}
.group{border-top:1px solid var(--line)}
.group-row span{overflow:hidden;text-overflow:ellipsis}
.group-row em{display:none}
.group-row svg{color:var(--muted);transition:transform .18s}
.group-row[aria-expanded=true] svg{transform:rotate(180deg);color:var(--gold)}
.group-row[aria-expanded=true]{background:var(--subtle)}
.group-row[aria-expanded=true]+.detail{padding-top:14px}
.identity{display:flex;gap:10px 24px;flex-wrap:wrap}
.identity div{min-height:0;gap:10px;border:none;align-items:baseline;justify-content:start}
.identity dd{font-size:14px;line-height:1.5;letter-spacing:normal}
.detail .totals{font-variant-numeric:tabular-nums}
.detail summary,.help summary{min-height:44px;line-height:1.8;padding-block:9px}
@media(prefers-reduced-motion:no-preference) and (hover:hover){
 .group:hover{box-shadow:inset 2px 0 var(--gold)}
 .cursor{transition:left .14s ease-out}
 .lines i{transition:box-shadow .16s ease-out}
}
.group-row span:nth-child(n+6){text-align:right}
.detail{padding:0 10px 16px}
.detail .totals{margin:0;padding:10px 0 14px;border:none}
.detail summary{padding:8px 0;color:var(--gold)}
.help{padding-top:16px;border-top:1px solid var(--line)}
.help p{margin-top:8px;line-height:1.75}
.pager{justify-content:center;margin-bottom:16px}
.empty{padding:20px 0}
@media(max-width:1070px){
 .metrics{grid-template-columns:repeat(3,minmax(0,1fr))}
 .metrics div:nth-child(4){border:none;padding-left:0}
 .group-row{grid-template-columns:repeat(3,minmax(0,1fr)) 18px;gap:9px}
 .group-row svg{grid-column:4;grid-row:1/4}
 .column-names{display:none}
 .group-row em{display:inline;color:var(--muted);font-style:normal}
 .outcomes{gap:10px 16px}
 .group-row span:nth-child(n+6){text-align:left}
 .group-row span:nth-child(n+7) em{display:block}
}
@media(max-width:840px){
 .visuals{grid-template-columns:minmax(0,1fr)}
 .causes{border:none;padding:0}
 .cause{margin-top:12px}
}
@media(max-width:710px){
 .outcomes{grid-template-columns:repeat(2,minmax(0,1fr))}
 .outcomes span{display:grid;gap:2px}
 .outcomes b{margin-left:0}
 .group-tools form{width:100%;grid-template-columns:minmax(0,1fr) 130px auto}
}
@media(max-width:580px){
 .tools-row,.group-tools form{width:100%}
 .tools-row{grid-template-columns:minmax(0,1fr) 44px}
 .group-tools form{grid-template-columns:minmax(0,1fr) auto}
 .tools-row:has(>button:only-child){width:auto}
 .metrics{grid-template-columns:repeat(2,minmax(0,1fr));padding-block:16px;margin-bottom:16px}
 .metrics div:nth-child(odd){border:none;padding-left:0}
 .metrics div:nth-child(even){border-left:1px solid var(--line);padding-left:12px}
 .group-tools input[type=search]{width:100%;grid-column:span 2;font-size:16px}
 .plot{margin-left:20px;height:130px}
 .rule span{font-size:12px;right:calc(100% + 3px)}
 .days button{font-size:14px}
 .days .month{display:none}
 .totals,.legend,.readout{gap:10px 12px}
 .readout{display:grid;grid-template-columns:1fr 1fr;text-align:center}
 .readout span:first-child{grid-column:span 2;color:var(--ink)}
 .readout b{display:block;margin-left:0}
 .group-row{grid-template-columns:repeat(2,minmax(0,1fr)) 18px;padding-inline:8px}
 .group-row svg{grid-column:3;grid-row:1/6}
 .group-row span:nth-child(n+7){display:grid;gap:1px;white-space:normal}
 .group-row span:nth-child(7){grid-column:span 2;display:flex;gap:12px}
 .identity{display:grid;gap:6px}
 .detail .totals{display:grid;grid-template-columns:1fr 1fr;gap:8px}
 .group-row span:nth-child(-n+2){font-weight:600}
 .group-row span:nth-child(n+3):nth-child(-n+6){color:var(--muted)}
 .detail{padding-inline:0}
}
@media(max-width:380px){
 .plot{margin-left:23px}
 .group-row span:nth-child(6){white-space:normal}
 .group-row span:nth-child(6) em{display:block}
 .days button{font-size:14px}
 .metrics dd{font-size:20px}
}
</style>
