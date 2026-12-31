<script setup>
import {viewZone} from '../viewZone'
import {ref,computed,onMounted} from 'vue'
import PanelSelect from './PanelSelect.vue'
import RouteModes from './RouteModes.vue'
import Icon from './Icon.vue'
const props=defineProps({api:Function,nodes:Array})
const rows=ref([]),filter=ref(0),pending=ref(false),error=ref(''),notice=ref(''),page=ref(0),more=ref(false)
const names=computed(()=>new Map(props.nodes.map(n=>[n.id,n.name])))
const date=t=>new Date(t*1000).toLocaleString('zh-CN',{hour12:false,timeZone:viewZone.value})
const labels={auto:'自动分流',direct:'固定直连',vps:'固定 VPS'}
async function load(next=page.value){
 pending.value=true
 error.value=notice.value=''
 try{
  const data=await props.api('/api/routing/networks?node='+filter.value+'&page='+next)
  if(!data.items.length&&next>0)return await load(0)
  rows.value=data.items.map(p=>({...p,name:p.Alias,mode:p.Mode}))
  page.value=next
  more.value=data.more
 }catch(e){error.value=e.message;rows.value=[]}
 finally{pending.value=false}
}
async function save(p){
 pending.value=true
 error.value=notice.value=''
 const body={node:p.Node,network:p.Network,alias:p.name.trim(),mode:p.mode}
 try{
  await props.api('/api/routing/networks','PUT',body,{'X-Panel-Action':'network'})
  p.Alias=p.name=body.alias
  p.Mode=body.mode
  notice.value='已保存，新播放使用此设置'
 }catch(e){error.value=e.message}
 finally{pending.value=false}
}
onMounted(()=>load())
</script>
<template>
  <section class="card diag-card environments">
    <div class="diag-head">
      <h2><Icon name="server"/>网络环境</h2>
      <div class="filters">
        <PanelSelect v-if="nodes.length>1" label="筛选智能节点" v-model="filter" :disabled="pending"
          :options="[{value:0,label:'全部智能节点'},...nodes.map(n=>({value:n.id,label:n.name}))]" @change="load(0)"/>
        <button class="icon" aria-label="刷新网络" :disabled="pending" @click="load()"><Icon name="refresh" :class="{spin:pending}"/></button>
      </div>
    </div>
    <p v-if="error" role="alert">{{error}}</p>
    <p v-if="notice" role="status" class="online">{{notice}}</p>
    <div v-if="!rows.length&&pending" class="diag-loading"/>
    <div v-else-if="!rows.length&&!error" class="diag-center">暂无已识别的网络环境</div>
    <template v-else-if="rows.length">
      <div class="env-row headers"><span v-for="s in ['网络','节点','设备数','学习分组','线路策略','最近播放']" :key="s">{{s}}</span></div>
      <details v-for="p in rows" :key="p.Node+'-'+p.Network">
        <summary class="env-row">
          <b>{{p.Alias||p.Network.slice(0,8)}}</b>
          <span>{{names.get(p.Node)}}</span><span>{{p.Devices}} 台设备</span><span>{{p.Groups}} 个分组</span>
          <span>{{labels[p.Mode]}}</span><span>{{date(p.Last)}}</span><Icon name="down"/>
        </summary>
        <form @submit.prevent="save(p)">
          <label>网络备注 · {{p.Network.slice(0,8)}}<input :disabled="pending" v-model="p.name" maxlength="32" placeholder="例如 家庭宽带"></label>
          <RouteModes v-model="p.mode" :disabled="pending"/>
          <button class="primary" :disabled="pending||p.mode===p.Mode&&p.name.trim()===p.Alias">保存设置</button>
        </form>
      </details>
      <div class="actions" v-if="page||more">
        <button :disabled="pending||!page" @click="load(page-1)">上一页</button>
        <span>第 {{page+1}} 页</span>
        <button :disabled="pending||!more" @click="load(page+1)">下一页</button>
      </div>
      <details class="help"><summary>识别与优先级</summary>
        <p>按客户端 IPv4 /24 或 IPv6 /56 网段匿名分组。一个网段可能包含多台设备。固定设备策略优先，其次为该节点的网络策略，最后按自动规则选路。</p>
      </details>
    </template>
  </section>
</template>
<style scoped>
.filters{display:flex;align-items:center;gap:10px;min-width:0}
.diag-head{flex-wrap:wrap;margin-bottom:18px}
.env-row{display:grid;align-items:center;grid-template-columns:1fr 1fr .75fr .8fr .85fr 166px 18px;gap:12px;padding:18px 12px;overflow-wrap:anywhere}
.headers{color:var(--muted);background:var(--subtle);padding-block:12px;font-size:14px}
details{border-bottom:1px solid var(--line)}
summary::-webkit-details-marker{display:none}
summary:hover b{color:var(--gold)}
details[open] summary svg{transform:rotate(180deg)}
form{display:grid;grid-template-columns:minmax(0,1fr) minmax(270px,1.1fr) auto;align-items:end;gap:16px;background:var(--subtle);padding:18px;border-radius:14px;margin-bottom:12px}
.help{margin-top:20px;border:none;color:var(--muted)}
p{margin-top:12px}
@media(max-width:860px){
 .headers{display:none}
 .env-row:not(.headers){grid-template-columns:1fr 1fr 18px;gap:10px;padding-inline:0}
 summary svg{grid-column:3;grid-row:1/4}
 form{grid-template-columns:minmax(0,1fr);padding:12px}
}
</style>