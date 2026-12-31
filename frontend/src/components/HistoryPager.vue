<script setup>
import {computed} from 'vue'
import Icon from './Icon.vue'
const props=defineProps({pages:Array,next:Number,pending:Boolean})
const emit=defineEmits(['turn'])
// The API exposes one forward cursor at a time. Only offer reachable pages.
const current=computed(()=>props.pages.length)
const numbers=computed(()=>{
  const last=current.value+(props.next?1:0)
  const count=Math.min(5,last)
  return Array.from({length:count},(_,i)=>last-count+i+1)
})
function turn(event,page){
  if(props.pending||page===current.value)return
  const stack=page>current.value?[...props.pages,props.next]:props.pages.slice(0,page)
  event.currentTarget.closest('section')?.scrollIntoView({block:'start'})
  emit('turn',stack)
}
</script>
<template>
  <div class="history-pager">
    <div class="summary">
      <span aria-live="polite">第 {{current}} 页 · 每页 20 条</span>
      <button v-if="current>1" class="link" :disabled="pending" @click="turn($event,1)">回到最新</button>
    </div>
    <div class="controls" role="group" aria-label="记录分页">
      <button class="soft previous" aria-label="上一页" :disabled="pending||current===1" @click="turn($event,current-1)"><Icon name="down"/><span>上一页</span></button>
      <button v-for="n in numbers" :key="n" class="soft number" :class="{distant:n<current-1}"
        :aria-label="'第 '+n+' 页'" :aria-current="n===current?'page':undefined" :disabled="pending||n===current"
        @click="turn($event,n)">{{n}}</button>
      <button class="soft next" aria-label="下一页" :disabled="pending||!next" @click="turn($event,current+1)"><Icon name="down"/><span>下一页</span></button>
    </div>
  </div>
</template>
<style scoped>
.history-pager,.summary,.controls{display:flex;align-items:center;gap:8px}
.history-pager{container-type:inline-size;padding-top:17px;border-top:1px solid var(--line);color:var(--muted);font-size:14px;justify-content:space-between;flex-wrap:wrap}
.history-pager button{min-height:38px;padding:6px 11px}
.controls svg{display:none}
.number{min-width:38px;font-variant-numeric:tabular-nums}
.history-pager button:disabled{cursor:default;opacity:.46}
.history-pager [aria-current=page]:disabled{color:var(--gold);background:#eed5a914;border-color:#eed5a94a;opacity:1}
@container (max-width:640px){
 .summary,.controls{width:100%;justify-content:center}
 .controls{gap:5px}
 .controls button{padding-inline:6px;min-height:40px}
 .number.distant{display:none}
}
@container (max-width:320px){
 .controls span{display:none}
 .controls svg{display:block;transform:rotate(-90deg)}
 .previous svg{transform:rotate(90deg)}
 .controls button{min-width:36px;padding-inline:3px}
}
</style>
