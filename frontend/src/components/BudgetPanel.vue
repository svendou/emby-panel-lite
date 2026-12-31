<script setup>
import {computed,ref,onMounted} from 'vue'
import Icon from './Icon.vue'
const props=defineProps({api:Function})
const emit=defineEmits(['saved'])
const data=ref(),draft=ref({}),pending=ref(false),error=ref(''),saved=ref(false)
const percent=computed(()=>data.value.Quota?data.value.Used/data.value.Quota*100:0)
const state=computed(()=>!data.value.Enabled?'仅统计':percent.value>=100?'已达额度':percent.value>=80?'节省流量':'正常分流')
const format=v=>v.toLocaleString('zh-CN',{maximumFractionDigits:2})
async function load(save=false){
 pending.value=true
 error.value=''
 saved.value=false
 try{
  const url='/api/routing/budget'
  const b=save?await props.api(url,'PUT',draft.value,{'X-Panel-Action':'budget'}):await props.api(url)
  data.value=b
  draft.value={Quota:b.Quota,Price:b.Price,Enabled:b.Enabled}
  saved.value=save
  if(save)emit('saved')
 }catch(e){error.value=e.message}
 finally{pending.value=false}
}
onMounted(()=>load())
</script>
<template>
  <section class="card diag-card budget">
    <div class="diag-head"><h2><Icon name="traffic"/>流量成本控制</h2>
      <button class="icon" aria-label="刷新成本" :disabled="pending" @click="load()"><Icon name="refresh" :class="{spin:pending}"/></button>
    </div>
    <p role="alert" v-if="error">{{error}}</p>
    <div v-if="!data&&pending" class="diag-loading"/>
    <div v-if="data" class="budget-grid">
      <div class="meter" :class="{caution:percent>=80}">
        <div class="line">本月已计量 · UTC <b>{{state}}</b></div>
        <div class="reading"><strong>{{format(data.Used)}} GB</strong> {{data.Quota?'/ '+format(data.Quota)+' GB':'未设额度'}}</div>
        <div class="cost-track"><div :style="{width:Math.min(100,percent)+'%'}"></div></div>
        <div class="line"><span>{{data.Quota?'已使用 '+format(percent)+'%':'按量统计'}}</span><span>预估费用 {{data.Price?'¥'+(data.Used*data.Price).toFixed(2):'—'}}</span></div>
      </div>
      <form @submit.prevent="load(true)">
        <fieldset :disabled="pending">
          <label>月度额度（GB）<input type="number" v-model.number="draft.Quota" required :min="draft.Enabled?0.01:0" max="1000000000" step="0.01"></label>
          <label>单价（元 / GB）<input type="number" v-model.number="draft.Price" required min="0" max="1000000" step="any"></label>
          <label class="switch"><input type="checkbox" v-model="draft.Enabled">自动节省流量</label>
          <button class="primary">{{pending?'处理中…':'保存额度'}}</button>
        </fieldset>
        <p v-if="saved" role="status" class="online">额度已保存</p>
      </form>
    </div>
    <details>
      <summary>计费与分流规则</summary>
      <p>按 UTC 自然月累计全站已结算的响应流量，每 GB 按 1024³ 字节计算。单价仅用于估算费用。</p>
      <p>开启后，用量达到 80% 时减少因均分优势或相似记录触发的中转。达到 100% 时，自动分流优先直连。快速重播、故障重试和手动指定线路仍可使用 VPS。</p>
    </details>
  </section>
</template>
<style scoped>
.budget{min-height:0;gap:18px}
.budget-grid{display:grid;grid-template-columns:1.08fr 1fr;gap:clamp(18px,3vw,44px);align-items:center}
.meter{display:grid;gap:14px;min-width:0;--tone:var(--green);border-radius:17px;padding:20px;background:linear-gradient(132deg,#7ddcbb12,transparent),var(--subtle);border:1px solid var(--line);box-shadow:var(--shine);font-size:14px;color:var(--muted)}
.caution{--tone:var(--gold);background:linear-gradient(132deg,#eed5a914,transparent),var(--subtle)}
.line{flex-wrap:wrap;gap:8px}
.line b{color:var(--tone)}
.reading{overflow-wrap:anywhere}
strong{font-size:clamp(23px,2vw,30px);color:var(--ink);margin-right:4px;letter-spacing:-.03em}
.cost-track{height:8px;background:var(--field);border-radius:10px}
.cost-track div{height:100%;border-radius:inherit;background:var(--tone);transition:width .3s}
fieldset{display:grid;gap:20px 12px;grid-template-columns:minmax(0,1fr) minmax(0,1fr)}
.switch{display:flex;align-items:center;gap:6px}
.switch input{width:18px;height:18px;accent-color:var(--gold);margin:0}
.primary{justify-self:end}
details{border-top:1px solid var(--line);padding-top:16px;font-size:14px;color:var(--muted)}
p{margin-top:10px;line-height:1.75}
@media(max-width:850px){.budget-grid{grid-template-columns:minmax(0,1fr)}}
@media(max-width:470px){fieldset{grid-template-columns:minmax(0,1fr);gap:14px}.primary{justify-self:stretch}.meter{padding:14px}}
</style>