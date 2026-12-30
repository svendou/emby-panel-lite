<script setup>
import {ref,onMounted,onUnmounted,computed,nextTick} from 'vue'
import Icon from './Icon.vue'

const props=defineProps({nodes:Array,selected:Number,pending:Boolean})
const emit=defineEmits(['select','clear'])
const current=computed(()=>props.nodes.find(n=>n.id===props.selected))
const menu=ref(''),bar=ref(null),picker=ref(null),options=ref(null),actions=ref(null)
function outside(event){
  if(!bar.value.contains(event.target))menu.value=''
}
function dismiss(){
  const trigger=menu.value==='nodes'?picker.value:actions.value
  menu.value=''
  trigger?.focus()
}
async function toggle(key){
  if(menu.value===key)return dismiss()
  menu.value=key
  await nextTick()
  const panel=options.value
  if(panel)(panel.querySelector('[aria-pressed=true]')||panel.querySelector('button'))?.focus()
}
function move(step){
  const buttons=[...options.value.querySelectorAll('button')]
  buttons[(buttons.indexOf(document.activeElement)+step+buttons.length)%buttons.length]?.focus()
}
function choose(id){
  dismiss()
  if(id!==props.selected)emit('select',id)
}
onMounted(()=>{
  document.addEventListener('pointerdown',outside)
  document.addEventListener('focusin',outside)
})
onUnmounted(()=>{
  document.removeEventListener('pointerdown',outside)
  document.removeEventListener('focusin',outside)
})
</script>
<template>
  <div class="route-picker" ref="bar" @keydown.esc="dismiss">
    <button v-if="nodes.length>1" ref="picker" class="soft" :disabled="pending"
      :aria-expanded="menu==='nodes'" @click="toggle('nodes')" @keydown.down.prevent="toggle('nodes')">
      <Icon name="server"/><span>{{current?.name||'全部智能节点'}}</span><Icon name="down"/>
    </button>
    <strong v-else><Icon name="server"/><span>{{current?.name}}</span></strong>
    <button v-if="current" ref="actions" class="icon" title="管理学习记录" aria-label="管理学习记录"
      :aria-expanded="menu==='actions'" :disabled="pending" @click="toggle('actions')"><Icon name="more"/></button>
    <div v-if="menu" ref="options" class="route-menu" @keydown.down.prevent="move(1)" @keydown.up.prevent="move(-1)">
      <template v-if="menu==='nodes'">
        <button v-for="n in [{id:0,name:'全部智能节点'},...nodes]" :key="n.id"
          :aria-pressed="selected===n.id" :disabled="pending" @click="choose(n.id)">
          <span>{{n.name}}</span><Icon v-if="selected===n.id" name="check"/>
        </button>
      </template>
      <button v-else-if="current" class="danger" :disabled="pending" @click="dismiss();emit('clear',current.id)">清除本节点学习记录</button>
    </div>
  </div>
</template>

<style scoped>
.route-picker {position:relative;min-width:0;display:flex;align-items:center;gap:4px}
.route-picker :is(.soft,strong) {min-width:0;flex:0 1 auto;display:flex;align-items:center;gap:9px;padding:8px 11px;color:var(--ink)}
.route-picker strong {padding-left:0}
.route-picker strong svg {color:var(--gold)}
.route-picker span {overflow:hidden;white-space:nowrap;text-overflow:ellipsis}
.icon svg {stroke-width:3.8}
.route-menu {position:absolute;top:calc(100% + 6px);left:0;z-index:2;width:min(276px,72vw);max-height:min(320px,48vh);overflow:auto;padding:6px;border-radius:15px;border:1px solid #ffffff26;background:#1b212a;box-shadow:var(--shine),0 18px 38px #0007}
.route-menu button {width:100%;justify-content:space-between;text-align:left}
.route-menu button span {white-space:normal;overflow-wrap:anywhere}
.route-menu [aria-pressed=true] {background:#eed5a916;color:var(--gold)}
.route-menu button:focus-visible {outline-offset:-2px}
</style>
