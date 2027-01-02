<script setup>
import {computed,nextTick,onUnmounted,ref,useId,watch} from 'vue'
import Icon from './Icon.vue'
const props=defineProps({modelValue:[Number,String],options:Array,label:String,disabled:Boolean,teleportTarget:Object})
const emit=defineEmits(['update:modelValue','change'])
const button=ref(),menu=ref(),open=ref(false),active=ref(0),box=ref({}),id=useId()
const index=computed(()=>props.options.findIndex(o=>o.value===props.modelValue))
const current=computed(()=>props.options[index.value]?.label||'请选择')
function position(){
 if(!open.value||!button.value)return
 const rect=button.value.getBoundingClientRect()
 const width=Math.min(Math.max(220,rect.width),innerWidth-24)
 const above=rect.top-16,below=innerHeight-rect.bottom-16
 const up=below<Math.min(320,props.options.length*46+16)&&above>below
 box.value={width:width+'px',left:Math.max(12,Math.min(rect.left,innerWidth-width-12))+'px',
   maxHeight:Math.max(60,Math.min(320,up?above:below))+'px',
   [up?'bottom':'top']:(up?innerHeight-rect.top+6:rect.bottom+6)+'px'}
}
function close(){
 open.value=false
 document.removeEventListener('pointerdown',outside,true)
 window.removeEventListener('resize',position)
 window.removeEventListener('scroll',position,true)
}
function outside(e){if(!button.value?.contains(e.target)&&!menu.value?.contains(e.target))close()}
function move(i){
 active.value=(i+props.options.length)%props.options.length
 nextTick(()=>menu.value?.children[active.value]?.scrollIntoView({block:'nearest'}))
}
function show(){
 if(!props.options.length||props.disabled||open.value)return
 open.value=true
 position()
 move(Math.max(0,index.value))
 document.addEventListener('pointerdown',outside,true)
 window.addEventListener('resize',position)
 window.addEventListener('scroll',position,true)
}
function choose(i){
 const o=props.options[i]
 close()
 button.value.focus({preventScroll:true})
 if(o&&o.value!==props.modelValue){
  emit('update:modelValue',o.value)
  emit('change',o.value)
 }
}
function key(e){
 if(e.key==='Escape' && open.value){e.preventDefault();e.stopPropagation();close();return}
 if(e.key==='Tab'){close();return}
 if(!['ArrowDown','ArrowUp','Home','End','Enter',' '].includes(e.key))return
 e.preventDefault()
 if(!open.value)return show()
 if(e.key==='Enter'||e.key===' ')return choose(active.value)
 move(e.key==='Home'?0:e.key==='End'?props.options.length-1:active.value+(e.key==='ArrowDown'?1:-1))
}
watch(()=>props.disabled,close)
onUnmounted(close)
</script>
<template>
  <button type="button" class="panel-select" ref="button" role="combobox" aria-haspopup="listbox"
    :aria-label="label" :aria-controls="open?id:undefined" :aria-expanded="open" :aria-activedescendant="open?id+'-'+active:undefined"
    :disabled="disabled||!options.length" :title="current" @click="open?close():show()" @keydown="key">
    <span>{{current}}</span><Icon name="down"/>
  </button>
  <Teleport :to="teleportTarget||'body'">
    <div v-if="open" :id="id" ref="menu" role="listbox" :aria-label="label" :style="box" class="option-pop">
      <div v-for="(o,i) in options" :key="o.value" :id="id+'-'+i" role="option" :aria-selected="index===i"
        :class="{highlight:i===active}" @mouseenter="active=i" @mousedown.prevent @click="choose(i)">
        <span>{{o.label}}</span><Icon v-if="i===index" name="check"/>
      </div>
    </div>
  </Teleport>
</template>
<style scoped>
.panel-select{min-width:0;max-width:100%;flex-shrink:1;background:var(--field);color:var(--ink);border:1px solid var(--line);min-height:45px;justify-content:space-between;gap:12px}
.panel-select span{overflow:hidden;text-overflow:ellipsis}
.panel-select:hover,.panel-select[aria-expanded=true]{border-color:#eed5a970}
.panel-select[aria-expanded=true] svg{transform:rotate(180deg)}
.panel-select:disabled{cursor:default}
.option-pop{position:fixed;z-index:30;padding:5px;overflow:auto;overscroll-behavior:contain;scrollbar-width:thin;border-radius:15px;background:#1b212a;box-shadow:var(--shine),0 18px 38px #0007;border:1px solid #ffffff26;font-size:14px}
[role=option]{display:flex;gap:12px;align-items:center;justify-content:space-between;border-radius:10px;min-height:44px;padding:9px 11px;cursor:pointer;overflow-wrap:anywhere}
.highlight{background:var(--subtle)}
[aria-selected=true]{color:var(--gold);background:#eed5a916}
</style>