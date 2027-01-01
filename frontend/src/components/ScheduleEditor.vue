<script setup>
import {nextTick,ref} from 'vue'
import {zoneLabel} from '../viewZone'
import {weekdays} from '../schedule'
import Icon from './Icon.vue'

const rules=defineModel({type:Array,required:true})
const list=ref()
function add(){
  rules.value.push({start:'',end:'',days:[1,2,3,4,5,6,7]})
  nextTick(()=>list.value.lastElementChild.querySelector('input').focus())
}
function toggle(r,d){
  r.days=r.days.includes(d)?r.days.filter(n=>n!==d):[...r.days,d].sort()
}
</script>
<template>
  <section class="schedule-editor" aria-label="VPS 时段">
    <div class="line"><h3>VPS 时段</h3><span>{{zoneLabel}}</span></div>
    <p>{{rules.length?'其余时间直连，跨天按开始日计算。':'未设置时段，全天直连。'}}</p>
    <div ref="list">
      <fieldset v-for="(r,i) in rules" :key="i" :aria-label="'时段 '+(i+1)">
        <div class="line">
          <b>时段 {{i+1}}</b>
          <button type="button" class="link" @click="r.days=r.days.length===7?[]:[1,2,3,4,5,6,7]">{{r.days.length===7?'清空星期':'每天'}}</button>
          <button type="button" class="icon" :aria-label="'删除时段 '+(i+1)" @click="rules.splice(i,1)"><Icon name="close"/></button>
        </div>
        <div class="week">
          <button v-for="(name,j) in weekdays" :key="j" type="button" :aria-label="'周'+name" :aria-pressed="r.days.includes(j+1)" @click="toggle(r,j+1)">{{name}}</button>
        </div>
        <div class="times">
          <label>开始时间<input type="time" v-model="r.start" required></label>
          <label>结束时间 <em v-if="r.start&&r.end&&r.end<r.start">次日</em><input type="time" v-model="r.end" required></label>
        </div>
      </fieldset>
    </div>
    <button type="button" class="soft add-rule" @click="add"><Icon name="add"/>添加时段</button>
  </section>
</template>
<style scoped>
.schedule-editor {min-width:0}
.schedule-editor .line span {font-size:14px;color:var(--muted);overflow-wrap:anywhere}
.schedule-editor p {margin:6px 0}
fieldset {min-inline-size:0;background:linear-gradient(132deg,#e6c88709,transparent),var(--subtle);border:1px solid var(--line);border-radius:15px;margin-top:12px;padding:6px 14px 14px;box-shadow:var(--shine)}
b {flex:1;font-size:14px}
.week,.times {display:grid;gap:6px}
.week {grid-template-columns:repeat(7,minmax(0,1fr));margin:5px 0 14px}
.week button {padding:0;border:1px solid var(--line);border-radius:9px}
.week [aria-pressed=true] {color:var(--gold);background:#eac88716;border-color:#eac88750}
.times {grid-template-columns:repeat(2,minmax(0,1fr));gap:12px}
.times input[type=time] {box-sizing:border-box;padding-inline:8px}
em {font-style:normal;color:var(--gold)}
.add-rule {width:100%;margin-top:12px}
@media(max-width:400px){fieldset{padding:6px 8px 12px}.week{gap:3px}.times{gap:6px}.times input[type=time]{padding-inline:4px}}
</style>
