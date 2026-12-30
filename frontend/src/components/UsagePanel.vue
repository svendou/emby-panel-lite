<script setup>
import {ref,onMounted} from 'vue'
import Icon from './Icon.vue'
import HistoryPager from './HistoryPager.vue'
import {playback} from '../playback'
const props=defineProps({api:Function,nodes:Array})
const pages=ref([0]),filter=ref(0),data=ref(null),pending=ref(false),error=ref('')
const state={playing:'已上报播放',paused:'已暂停',stopped:'已停止',failed:'播放失败',request:'媒体请求',idle:'上报中断'}
const date=seconds=>new Date(seconds*1000).toLocaleString('zh-CN',{hour12:false,timeZone:'Asia/Shanghai',month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit'})
async function load(stack=pages.value,node=filter.value){
  if(pending.value)return
  pending.value=true
  try{
    data.value=await props.api('/api/usage?node='+node+'&before='+stack.at(-1))
    filter.value=node
    pages.value=stack
    error.value=''
  }catch(e){error.value=e.message;data.value=null}
  finally{pending.value=false}
}
onMounted(()=>load())
</script>
<template>
  <section class="card usage-log">
    <div class="usage-head">
      <div><h2>播放明细</h2><p>最近 24 小时 · 北京时间</p></div>
      <div class="usage-tools">
        <select :value="filter" :disabled="pending" aria-label="筛选播放节点" @change="load([0],Number($event.target.value))">
          <option value="0">全部节点</option>
          <option v-for="n in nodes" :key="n.id" :value="n.id">{{n.name}}</option>
        </select>
        <button class="soft" :disabled="pending" @click="load()"><Icon name="refresh" :class="{spin:pending}"/>刷新</button>
      </div>
    </div>
    <p v-if="error||data?.failure" role="alert">{{error||'记录写入异常，请检查存储空间。'}}</p>
    <div v-if="!data && pending" class="diag-loading" role="status" aria-label="读取使用记录"></div>
    <template v-if="data">
      <div class="usage-line usage-labels"><span v-for="s in ['首次记录','节点','客户端','播放方式','媒体线路','状态','最近活动']" :key="s">{{s}}</span></div>
      <div v-if="!data.items.length" class="diag-center">
        <Icon name="activity"/><h3>{{pages.length>1?'本页记录已过期':'暂无播放记录'}}</h3>
        <p>播放器通过面板发起可关联的播放请求后，记录会显示在这里。</p>
      </div>
      <article v-for="r in data.items" :key="r.ID" class="usage-line">
        <span data-label="首次记录">{{date(r.At)}}</span>
        <b data-label="节点">{{r.Name}}</b>
        <span data-label="客户端">{{r.Client||'未知'}}</span>
        <span data-label="播放方式">{{playback[r.Mode]?.[0]}}</span>
        <span data-label="媒体线路" :class="{online:r.Route==='direct',warning:r.Route==='vps'}">{{r.Route==='direct'?'直连':r.Route==='vps'?'VPS':'未确认'}}</span>
        <span data-label="状态" :class="{offline:r.State==='failed'}">{{state[r.State]}}</span>
        <span data-label="最近活动">{{date(r.Last)}}</span>
      </article>
      <HistoryPager :pages="pages" :next="data.nextBefore" :pending="pending" @turn="load"/>
    </template>
  </section>
</template>
<style scoped>
.usage-log {padding:clamp(16px,2vw,26px);font-size:14px;display:flex;flex-direction:column;min-height:356px}
.usage-head,.usage-tools {display:flex;align-items:center;gap:12px}
.usage-head {justify-content:space-between;margin-bottom:18px;flex-wrap:wrap}
.usage-head p {margin-top:4px}
.usage-tools {min-width:0}
select {font:inherit;min-width:0;max-width:230px;height:44px;border:1px solid var(--line);border-radius:11px;background:var(--field);color:var(--ink);padding:0 12px}
.usage-line {display:grid;grid-template-columns:1.3fr 1.3fr 1fr 1fr .8fr 1fr 1.3fr;align-items:center;gap:12px;padding:17px 0;border-top:1px solid var(--line);overflow-wrap:anywhere}
.usage-line>:last-child {text-align:right}
.usage-labels {color:var(--muted);padding-block:12px}
.usage-line:not(.usage-labels):hover {background:var(--subtle)}
@media(max-width:970px){
  .usage-labels {display:none}
  .usage-line {grid-template-columns:minmax(0,1fr) minmax(0,1fr);gap:12px 16px}
  .usage-line>:last-child {text-align:left}
  .usage-line>b {order:-1;grid-column:1/-1;font-size:16px}
  .usage-line span:before {display:block;content:attr(data-label);font-size:13px;color:var(--muted)}
  .usage-tools {flex:1 0 min(100%,260px);justify-content:end}
  select {flex:1;max-width:100%}
}
</style>
