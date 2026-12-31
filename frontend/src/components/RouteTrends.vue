<script setup>
import {computed} from 'vue'
const props=defineProps({trends:Array})
const effects=computed(()=>{
  const total=field=>(props.trends||[]).reduce((sum,row)=>sum+(row[field]||0),0)
  const n=total('Verified'), helped=total('Helped')
  return {n,helped,rate:n?Math.round(helped/n*100)+'%':'—',waiting:total('Uncertain'),isolated:total('Isolated')}
})
</script>
<template>
  <details class="effects">
    <summary>
      <span>近 24 小时 · 分流有效率 <b>{{effects.rate}}</b></span>
      <span>有效 {{effects.helped}} / 已验证 {{effects.n}}</span>
      <span>待确认或证据不足 {{effects.waiting}}</span>
      <span>疑似片源异常 {{effects.isolated}} 次</span>
      <span class="more">计算规则</span>
    </summary>
    <p>只比较同一设备、同集、同网络、同片源与码率档的直连转 VPS 播放。快速重播经验证后按直连有效分比较。VPS 提升至少 10 分且达标或完播，才算有效。停止后 60 秒内再次重播会撤销改善结论。</p>
    <p>样本不足和疑似片源异常不计入有效率。没有可比较的记录时显示「—」。</p>
  </details>
</template>
<style scoped>
.effects {margin:4px 0 10px;border-bottom:1px solid var(--line);padding-bottom:12px}
.effects summary {display:flex;gap:8px 20px;flex-wrap:wrap;align-items:center;color:var(--muted);font-size:13px}
.effects summary::-webkit-details-marker {display:none}
.effects summary span:first-child {color:var(--ink)}
.effects b {color:var(--green);font-size:17px;padding-left:5px}
.effects .more {margin-left:auto;color:var(--gold)}
.effects p {font-size:13px;margin-top:8px;line-height:1.65}
</style>
