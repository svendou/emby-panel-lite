<script setup>
import {computed,ref,watch} from 'vue'
import DecisionView from './DecisionView.vue'
import PanelSelect from './PanelSelect.vue'
import Icon from './Icon.vue'
const props=defineProps({api:Function,nodes:Array,preset:Object})
defineEmits(['manage'])
const initial=props.preset
const sources=[...(initial?.decision?[{value:'history',label:'历史决策条件'}]:[]),...(initial?.group?[{value:'device',label:'设备画像 · '+initial.name}]:[]),{value:'manual',label:'自定义参数'}]
const times=Array.from({length:12},(_,i)=>({value:2*i,label:2*i+' 至 '+(2*i+2)+' 时'}))
const source=ref(initial?.group?'device':initial?.decision?'history':'manual')
const nowSlot=()=>Math.floor(new Date(Date.now()+8*3600000).getUTCHours()/2)*2
function values(seed){
  const f=seed?.decision?.Facts
  const stats=(s,avg)=>({average:s?.Average??avg,count:s?.Count??5,bad:s?.Bad??0})
  return {customCost:false,used:80,quota:100,networkMode:'auto',node:seed?.node||props.nodes[0]?.id,hour:seed?.hour??nowSlot(),threshold:f?.Threshold??seed?.group?.Threshold??85,
    target:f?.Target??seed?.group?.Target??35,direct:stats(f?.Direct??seed?.group?.Direct,75),relay:stats(f?.Relay??seed?.group?.Relay,92),
    replay:!!f?.Replay,retry:!!f?.Retry,risk:!!f?.Risk,blocked:!!f?.Blocked,both:!!f?.Both,isolated:!!f?.Isolated}
}
const model=ref(values(initial))
const pending=ref(false),result=ref(null),error=ref('')
const device=computed(()=>source.value==='device')
const options={replay:'60 秒内同集重播',retry:'符合故障重试',risk:'高风险时段',blocked:'直连冷却',both:'双线路异常',isolated:'疑似片源异常'}
const band=computed(()=>!model.value.target?'码率未知':model.value.target<20?'低码率':model.value.target<=50?'中码率':model.value.target<=80?'高码率':'超高码率')
watch([model,source],()=>{result.value=null;error.value=''}, {deep:true})
function reset(){
 source.value='manual'
 model.value=values()
}
async function run(){
 const v=model.value
 if(device.value && v.node!==initial.node)return
 pending.value=true
 error.value=''
 try{
  const body={node:v.node,hour:v.hour,target:v.target,replay:v.replay,retry:v.retry}
  if(device.value)body.key=initial.group.Key
  else {
   if(source.value==='history')body.snapshot=initial.decision.Facts
   else{
    body.networkMode=v.networkMode
    if(v.customCost)body.budget={Enabled:true,Used:v.used,Quota:v.quota}
   }
   for(const way of ['direct','relay']){
    const s=v[way]
    if(s.bad>s.count)throw Error('异常次数不能超过样本数')
    body[way]=s.count?s:{count:0,bad:0,average:0}
   }
   for(const k of ['risk','blocked','both','isolated','threshold'])body[k]=v[k]
  }
  result.value=await props.api('/api/routing/simulate','POST',body,{'X-Panel-Action':'simulate'})
 }catch(e){error.value=e.message}
 finally{pending.value=false}
}
</script>
<template>
  <section class="card diag-card simulator">
    <div class="diag-head">
      <h2><Icon name="play"/>分流模拟器</h2>
      <button v-if="nodes.length" class="link" :disabled="pending" @click="reset">重置参数</button>
    </div>
    <div v-if="!nodes.length" class="diag-center">
      <h3>还没有智能节点</h3>
      <button class="link" @click="$emit('manage')">管理节点 <Icon name="arrow"/></button>
    </div>
    <div v-else class="layout">
      <form @submit.prevent="run">
        <fieldset :disabled="pending">
          <div v-if="initial?.group||initial?.decision" class="field-title">模拟依据
            <PanelSelect label="模拟依据" v-model="source" :options="sources" @change="model=values(initial)"/>
          </div>
          <div class="pair">
            <div class="field-title">智能节点
              <PanelSelect label="智能节点" v-model="model.node" :disabled="source!=='manual'" :options="nodes.map(n=>({value:n.id,label:n.name}))"/>
            </div>
            <div v-if="device" class="field-title">北京时间
              <PanelSelect label="北京时间" v-model="model.hour" :options="times"/>
            </div>
            <label v-else>个人达标线<input type="number" required min="60" max="92" v-model.number="model.threshold"></label>
          </div>
          <label>视频码率 · Mbps · {{band}}<input type="number" required min="0" max="100000" step="any" v-model.number="model.target" :readonly="device"></label>
          <template v-if="!device">
            <div class="score-table">
              <span></span><span>历史均分</span><span>样本数</span><span>异常次数</span>
              <template v-for="(name,way) in {direct:'直连',relay:'VPS'}" :key="way">
                <b>{{name}}</b>
                <input :aria-label="name+'历史均分'" type="number" required min="0" max="100" step="any" v-model.number="model[way].average">
                <input :aria-label="name+'样本数'" type="number" required min="0" max="10000" v-model.number="model[way].count">
                <input :aria-label="name+'异常次数'" type="number" required min="0" :max="model[way].count" v-model.number="model[way].bad">
              </template>
            </div>
          </template>
          <div class="flags">
            <template v-for="(label,key) in options" :key="key">
              <label v-if="!device||key==='replay'||key==='retry'"><input type="checkbox" v-model="model[key]">{{label}}</label>
            </template>
          </div>
          <template v-if="source==='manual'">
            <div class="pair">
              <div class="field-title">网络策略
                <PanelSelect label="网络策略" v-model="model.networkMode" :options="[{value:'auto',label:'自动分流'},{value:'direct',label:'固定直连'},{value:'vps',label:'固定 VPS'}]"/>
              </div>
              <label class="custom"><input type="checkbox" v-model="model.customCost">模拟月度额度</label>
            </div>
            <div class="pair" v-if="model.customCost">
              <label>已用流量（GB）<input type="number" min="0" required step="any" v-model.number="model.used"></label>
              <label>月度额度（GB）<input type="number" min="0.01" max="1000000000" required step="any" v-model.number="model.quota"></label>
            </div>
          </template>
          <button class="primary"><Icon name="play"/>{{pending?'模拟中…':'运行模拟'}}</button>
        </fieldset>
      </form>
      <aside aria-live="polite">
        <p v-if="error" role="alert">{{error}}</p>
        <DecisionView v-if="result" :decision="result"/>
        <div v-else class="waiting"><Icon name="route"/><b>{{pending?'正在计算':'等待模拟'}}</b></div>
      </aside>
    </div>
  </section>
</template>
<style scoped>
.layout {display:grid;grid-template-columns:minmax(0,1fr) minmax(0,.9fr);gap:30px;margin-top:22px}
fieldset {display:grid;gap:16px}
.score-table {display:grid;grid-template-columns:auto repeat(3,minmax(0,1fr));align-items:center;gap:9px 12px;font-size:14px}
.score-table span {color:var(--muted)}
.flags {display:grid;grid-template-columns:1fr 1fr;gap:10px}
.flags label {display:flex;align-items:center;gap:9px;cursor:pointer}
.custom {display:flex;align-items:center;gap:8px;align-self:end;min-height:45px}
.custom input,.flags input {accent-color:var(--gold);width:17px;height:17px;margin:0;flex:none}
.waiting {min-height:230px;display:grid;place-items:center;align-content:center;gap:12px;border-radius:16px;background:var(--subtle);color:var(--muted)}
.waiting svg {width:34px;height:34px;color:var(--gold)}
aside :deep(dl) {grid-template-columns:1fr 1fr}
aside :deep(ol) {display:grid}
@media(max-width:840px){.layout{grid-template-columns:minmax(0,1fr);gap:18px}.waiting{min-height:100px}}
@media(max-width:520px){.pair,.flags{grid-template-columns:minmax(0,1fr)}.score-table{gap:8px}.score-table input{padding:8px}}
</style>
