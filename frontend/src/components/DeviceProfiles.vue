<script setup>
import {formatViewTime as date} from '../viewZone'
import {ref,computed,onMounted} from 'vue'
import PanelSelect from './PanelSelect.vue'
import RouteModes from './RouteModes.vue'
import PeriodChart from './PeriodChart.vue'
import Icon from './Icon.vue'
import {band,modes,scopeLabel} from '../decisions'
const props=defineProps({api:Function,nodes:Array})
const emit=defineEmits(['simulate'])
const filter=ref(0),page=ref(0),more=ref(false),rows=ref([]),pending=ref(false),error=ref(''),notice=ref('')
const names=computed(()=>new Map(props.nodes.map(n=>[n.id,n.name])))
const short=s=>s?.slice(0,6)||'未知'
const label=g=>[g.NetworkAlias||(g.Network?'网络 '+short(g.Network):''),band[g.Band],g.Source?'源 '+short(g.Source):''].filter(Boolean).join(' · ')||'暂无分组信息'
const score=v=>v.Count?Number(v.Average.toFixed(2))+' 分 / '+v.Count+' 次':'—'
const summary=p=>p.Groups[p.index]||{}
const confirm=ref(null),target=ref(null)
async function load(next=page.value) {
  pending.value=true
  error.value=''
  try{
    const data=await props.api('/api/routing/devices?node='+filter.value+'&page='+next)
    if(!data.items.length && next>0)return await load(next-1)
    page.value=next
    more.value=data.more
    rows.value=data.items.filter(p=>p.Groups?.length).map(p=>({...p,index:0,name:p.Alias,mode:p.Mode}))
  }catch(e){error.value=e.message;rows.value=[]}
  finally{pending.value=false}
}
async function save(p){
  pending.value=true
  error.value=notice.value=''
  const body={node:p.Node,device:p.Device,mode:p.mode,alias:p.name.trim()}
  try{
    await props.api('/api/routing/devices','PUT',body,{'X-Panel-Action':'device-policy'})
    p.Mode=body.mode
    p.Alias=p.name=body.alias
    notice.value='已保存，新播放使用此设置'
  }catch(e){error.value=e.message}
  finally{pending.value=false}
}
async function reset(){
 const p=target.value
 confirm.value.close()
 pending.value=true
 notice.value=''
 try{
  await props.api('/api/routing','POST',{node:p.Node,device:p.Device},{'X-Panel-Action':'reset-learning'})
  await load()
 }catch(e){error.value=e.message}
 finally{pending.value=false}
}
onMounted(()=>load())
</script>
<template>
  <section class="card diag-card profiles">
    <div class="diag-head">
      <h2><Icon name="user"/>设备画像</h2>
      <div class="filters">
        <PanelSelect v-if="nodes.length>1" label="筛选智能节点" v-model="filter" :disabled="pending"
          :options="[{value:0,label:'全部智能节点'},...nodes.map(n=>({value:n.id,label:n.name}))]" @change="notice='';load(0)"/>
        <button class="icon" aria-label="刷新设备画像" :disabled="pending" @click="notice='';load()"><Icon name="refresh" :class="{spin:pending}"/></button>
      </div>
    </div>
    <p v-if="error" role="alert">{{error}}</p>
    <p v-else-if="notice" role="status" class="online">{{notice}}</p>
    <div v-if="!pending && !rows.length && !error" class="diag-center">暂无设备学习记录</div>
    <div v-if="rows.length" class="device-line headers"><span v-for="s in ['设备','节点','客户端','达标线','线路策略','最近播放']" :key="s">{{s}}</span></div>
    <details v-for="p in rows" :key="p.Node+'-'+p.Device">
      <summary class="device-line">
        <b>{{p.Alias||short(p.Device)}}</b>
        <span>{{names.get(p.Node)}}</span>
        <span>{{summary(p).Client||'未知'}}</span>
        <span class="online">{{summary(p).Threshold}} 分</span>
        <span>{{modes[p.Mode]}}</span>
        <span>{{date(p.Last)}}</span>
        <Icon name="down"/>
      </summary>
      <div class="device-body">
        <div class="line">
          <b>设备 {{short(p.Device)}}</b>
          <PanelSelect v-if="p.Groups.length>1" label="网络与码率" v-model="p.index" :options="p.Groups.map((g,i)=>({value:i,label:label(g)}))"/>
          <span v-else class="context">{{label(summary(p))}}</span>
        </div>
        <dl v-for="g in [summary(p)]" :key="g.Key">
          <template v-if="g.Shared?.ThresholdScope">
            <div><dt>共享达标线 · {{scopeLabel[g.Shared.ThresholdScope]}}</dt><dd>{{g.Shared.Base}} 分 · {{g.Shared.Devices}} 台设备</dd></div>
          </template>
          <div v-if="g.Shared?.RouteScope"><dt>同源线路统计</dt><dd>{{scopeLabel[g.Shared.RouteScope]}} · 直连 {{g.Shared.DirectDevices}} 台 / VPS {{g.Shared.RelayDevices}} 台</dd></div>
          <div><dt>直连均分 / 24 小时</dt><dd>{{score(g.Direct)}}</dd></div>
          <div><dt>VPS 均分 / 24 小时</dt><dd>{{score(g.Relay)}}</dd></div>
          <div><dt>{{g.Shared?.ThresholdScope?'同源参考完播':g.Tolerance.Inherited?'跨网参考完播':'直连完播'}}</dt><dd>{{g.Completed}} 集</dd></div>
          <div><dt>长时间观看</dt><dd>{{g.Tolerance.Long}} 次</dd></div>
          <div><dt>切换有效 / 已验证</dt><dd>{{g.Helped}} / {{g.Verified}}</dd></div>
          <div><dt>首段推进中位数</dt><dd>{{g.Tolerance.Startup?g.Tolerance.Startup+' 秒':'—'}}</dd></div>
          <div><dt>每小时卡顿中位数</dt><dd>{{g.Tolerance.Long||g.Tolerance.Finished?g.Tolerance.StallsPerHour+' 次':'—'}}</dd></div>
          <div><dt>目标码率</dt><dd>{{g.Target?g.Target.toFixed(1)+' Mbps':'—'}}</dd></div>
        </dl>
        <PeriodChart :api="api" :node="p.Node" :group="summary(p)" @simulate="emit('simulate',{node:p.Node,group:summary(p),name:p.Alias||short(p.Device),hour:$event})"/>
        <form @submit.prevent="save(p)">
          <label>设备备注<input :disabled="pending" v-model="p.name" maxlength="32" :placeholder="short(p.Device)"></label>
          <RouteModes v-model="p.mode" :disabled="pending"/>
          <button class="primary" :disabled="pending||p.mode===p.Mode && p.name.trim()===p.Alias">保存设置</button>
        </form>
        <div class="line">
          <button class="link" @click="emit('simulate',{node:p.Node,group:summary(p),name:p.Alias||short(p.Device)})">带入模拟器 <Icon name="arrow"/></button>
          <button class="danger" @click="target=p;confirm.showModal()">清除记录</button>
        </div>
      </div>
    </details>
    <div class="actions" v-if="page||more">
      <button :disabled="pending||!page" @click="load(page-1)">上一页</button>
      <span>第 {{page+1}} 页</span>
      <button :disabled="pending||!more" @click="load(page+1)">下一页</button>
    </div>
    <dialog ref="confirm" class="delete" aria-labelledby="device-clear">
      <div class="dialog-inner">
        <h2 id="device-clear">清除设备记录？</h2>
        <p>将移除「{{names.get(target?.Node)}}」下设备 {{target?.Alias||short(target?.Device)}} 的播放评分、学习记录、备注与线路策略，无法恢复。</p>
        <div class="actions"><button class="soft" autofocus @click="confirm.close()">取消</button><button class="destructive" @click="reset">确认清除</button></div>
      </div>
    </dialog>
  </section>
</template>
<style scoped>
.filters,.device-body .line {display:flex;align-items:center;gap:10px}
.filters {min-width:0}
.context{font-size:14px;overflow-wrap:anywhere;color:var(--muted)}
.device-line {display:grid;align-items:center;grid-template-columns:1fr 1fr 1fr .7fr .8fr 166px 18px;gap:14px;padding:18px 12px;font-size:14px;overflow-wrap:anywhere}
.headers {color:var(--muted);margin-top:20px;background:var(--subtle);padding-block:12px}
details {border-bottom:1px solid var(--line)}
summary::-webkit-details-marker {display:none}
summary:hover b {color:var(--gold)}
details[open] summary svg {transform:rotate(180deg)}
.device-body {padding:18px;border-radius:14px;background:var(--subtle);display:grid;gap:18px;margin-bottom:16px}
.device-body .line {flex-wrap:wrap}
dl {display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:16px}
dl div {display:grid;gap:5px;border:0;padding:0}
form {display:grid;grid-template-columns:minmax(0,1fr) minmax(270px,1.1fr) auto;gap:14px;align-items:end}
form button {min-height:44px}
@media(max-width:850px){
 .headers {display:none}
 .device-line:not(.headers) {grid-template-columns:1fr 1fr auto 18px;gap:10px;padding-inline:0}
 summary svg {grid-column:4;grid-row:1/3}
 dl {grid-template-columns:1fr 1fr}
}
@media(max-width:740px){
 .diag-head {flex-wrap:wrap}
 .device-line:not(.headers) {grid-template-columns:1fr 1fr 18px}
 summary svg {grid-column:3;grid-row:1/4}
 form {grid-template-columns:minmax(0,1fr)}
 .device-body {padding:12px;grid-template-columns:minmax(0,1fr)}
}
</style>
