<script setup>
defineProps({pages:Array,next:Number,pending:Boolean})
const emit=defineEmits(['turn'])
function turn(event,stack){
  event.currentTarget.closest('section')?.scrollIntoView({block:'start'})
  emit('turn',stack)
}
</script>
<template>
  <div class="history-pager">
    <span aria-live="polite">第 {{pages.length}} 页 · 每页 20 条</span>
    <div>
      <button v-if="pages.length>1" class="link" :disabled="pending" @click="turn($event,[0])">回到最新</button>
      <button class="soft" :disabled="pending||pages.length===1" @click="turn($event,pages.slice(0,-1))">上一页</button>
      <button class="soft" :disabled="pending||!next" @click="turn($event,[...pages,next])">下一页</button>
    </div>
  </div>
</template>
<style scoped>
.history-pager,.history-pager div {display:flex;align-items:center;gap:8px;flex-wrap:wrap}
.history-pager {padding-top:17px;border-top:1px solid var(--line);color:var(--muted);font-size:14px;justify-content:space-between}
.history-pager button {min-height:38px;padding:6px 11px}
.history-pager button:disabled {cursor:default;opacity:.46}
@media(max-width:560px){.history-pager div {width:100%}.history-pager button {padding-inline:6px;flex:1}}
</style>
