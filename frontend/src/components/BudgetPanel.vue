<script setup>
import {size} from '../trafficUnits'
import {computed,ref,watch} from 'vue'
import Icon from './Icon.vue'
const props=defineProps({data:Object,partial:Boolean,save:Function,refreshing:Boolean})
defineEmits(['refresh'])
const preset=ref(0),custom=ref(''),pending=ref(false),error=ref(''),saved=ref(false)
const presets=[0,500,1000,1500,2000]
const quota=computed(()=>custom.value===''?preset.value:custom.value)
const percent=computed(()=>props.data.Quota?props.data.Used/props.data.Quota*100:0)
const format=v=>v>0&&v<.01?'<0.01':v.toLocaleString('zh-CN',{maximumFractionDigits:2})
const quotaText=v=>v<.01?String(v):v.toLocaleString('zh-CN',{maximumFractionDigits:10})
function choose(value){
 preset.value=presets.includes(value)?value:0
 custom.value=presets.includes(value)?'':value
 saved.value=false
}
watch(()=>props.data,(next,previous)=>{
 if(!next||pending.value)return
 // Preserve an unsaved preset or custom amount while refreshing totals.
 if(!previous || (quota.value===previous.Quota && next.Quota!==previous.Quota))choose(next.Quota)
},{immediate:true})
async function submit(){
 if(pending.value)return
 pending.value=true
 error.value=''
 saved.value=false
 try{
  const result=await props.save(quota.value)
  choose(result.Quota)
  saved.value=true
 }catch(e){error.value=e.message}
 finally{pending.value=false}
}
</script>
<template>
  <section class="card budget" aria-label="月度流量额度">
    <div class="meter">
      <header>
        <h2><Icon name="traffic"/>月度流量额度</h2>
        <button class="icon" aria-label="刷新额度" title="刷新额度" :disabled="pending||refreshing" @click="$emit('refresh')">
          <Icon name="refresh" :class="{spin:refreshing}"/>
        </button>
      </header>
      <div v-if="data" class="reading">
        <strong>{{size(data.Used,partial)}}</strong><span class="slash">/</span>
        <span v-if="data.Quota">{{quotaText(data.Quota)}} GiB</span>
        <span v-else class="infinity" aria-label="不限流量">∞</span>
      </div>
      <div v-else class="reading">—</div>
      <div v-if="data?.Quota" class="usage-progress">
        <div class="cost-track"><div :style="{width:Math.min(100,percent)+'%'}"></div></div>
        <span>{{partial?'≥ '+(Math.floor(percent*100)/100):format(percent)}}%</span>
      </div>
    </div>
    <form @submit.prevent="submit">
      <fieldset :disabled="pending||!data">
        <div class="presets" role="group" aria-label="月度额度">
          <button v-for="q in presets" :key="q" type="button" :aria-label="q?q+' GiB':'不限'" :aria-pressed="custom===''&&preset===q" @click="choose(q)">
            {{q||'不限'}}<span v-if="q">GiB</span>
          </button>
        </div>
        <label class="custom" :class="{chosen:custom!==''}">
          <input type="number" v-model.number="custom" aria-label="自定义额度（GiB）" min="0" step="any" inputmode="decimal"
            placeholder="自定义" @input="preset=0;saved=false">
          <span>GiB</span>
        </label>
        <button :class="saved?'success':'primary'" :disabled="saved" :aria-label="saved?'额度已保存':'保存额度'">
          <Icon v-if="saved" name="check"/>{{pending&&data?'保存中':saved?'已保存':'保存额度'}}
        </button>
      </fieldset>
      <p role="alert" v-if="error">{{error}}</p>
    </form>
  </section>
</template>
<style scoped>
.budget{
  display:grid;grid-template-columns:minmax(215px,.86fr) minmax(0,2.14fr);
  align-items:center;gap:clamp(20px,2.4vw,34px);padding:var(--inset,24px);
  background:linear-gradient(112deg,#7ddcbb0c,transparent 35%),var(--surface);
}
.meter{min-width:0;overflow-wrap:anywhere;border-right:1px solid var(--line);padding-right:clamp(20px,2.4vw,34px)}
header,h2,.reading,.custom,.usage-progress{display:flex;align-items:center}
header,h2{gap:9px}
h2{font-size:17px;font-weight:550}
h2 svg{color:var(--gold);width:19px;height:19px}
.icon{width:31px;height:31px;min-height:31px;border-radius:50%;color:var(--muted)}
.icon svg{width:16px;height:16px}
.reading{gap:10px;flex-wrap:wrap;margin-top:7px;min-height:40px;color:var(--muted);font-size:16px}
strong{font-size:clamp(26px,2.2vw,32px);line-height:1.25;color:var(--ink);letter-spacing:-.035em}
.slash{color:var(--muted);opacity:.65;font-size:20px;font-weight:400}
.infinity{color:var(--green);font-size:32px;line-height:1}
.usage-progress{gap:12px;margin-top:6px;font-size:13px;color:var(--muted)}
.cost-track{height:6px;flex:1;background:var(--field);border-radius:10px}
.cost-track div{height:100%;border-radius:inherit;background:var(--green);transition:width .3s}
fieldset{display:grid;grid-template-columns:minmax(0,1fr) minmax(130px,.32fr) 110px;gap:12px}
.presets,.custom{background:var(--field);border:1px solid var(--line);border-radius:13px;box-shadow:inset 0 1px 3px #0002}
.presets{display:grid;grid-template-columns:.8fr repeat(4,minmax(0,1fr));padding:4px;gap:2px}
.presets button{padding:0;min-height:40px;gap:4px;border-radius:9px}
.presets button span{font-size:12px}
.presets [aria-pressed=true],.custom.chosen{color:var(--gold);border-color:#eed5a94d;background:#eed5a916;box-shadow:var(--shine)}
.custom{padding:0 13px;gap:5px;min-height:48px;color:var(--muted);cursor:text}
.custom:focus-within{border-color:var(--gold);box-shadow:0 0 0 3px #eed5a91c}
.custom input[type=number],.custom input[type=number]:focus{background:none;border:none;box-shadow:none;height:44px;margin:0;padding:0;appearance:textfield}
.custom input::placeholder{color:var(--muted)}
.custom input::-webkit-inner-spin-button,.custom input::-webkit-outer-spin-button{appearance:none}
.success:disabled{color:var(--green);background:#7ddcbb0e;border:1px solid #7ddcbb44;opacity:1;cursor:default}
[role=alert]{margin-top:12px}
@media(max-width:1100px){
 .budget{grid-template-columns:minmax(0,1fr);gap:18px}
 .meter{border:none;padding:0;display:grid;grid-template-columns:auto minmax(0,1fr);align-items:center;gap:10px}
 .reading{justify-content:end;margin:0}
 .usage-progress{grid-column:1/-1;margin:0}
}
@media(max-width:810px){
 fieldset{grid-template-columns:minmax(0,1fr) 116px;gap:10px}
 .presets{grid-column:1/-1}
}
@media(max-width:640px){
 .budget{padding:16px;gap:16px}
 .meter{grid-template-columns:minmax(0,1fr);gap:6px}
 header{justify-content:space-between}
 .reading{justify-content:start}
 .presets button span{display:none}
 .presets button{min-height:38px}
 .custom input[type=number]{font-size:16px}
}
@media(max-width:380px){.presets button{font-size:13px}.presets{gap:0}fieldset{grid-template-columns:minmax(0,1fr) 100px;gap:8px}}
</style>
