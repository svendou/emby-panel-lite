<script setup>
import {ref,onMounted} from 'vue'
import {formatViewTime} from '../viewZone'
const props=defineProps({api:Function})
const data=ref(),error=ref('')
const mb=n=>(n/1048576).toFixed(1)+' MB'
const time=n=>n?formatViewTime(n):'等待首次清理'
onMounted(async()=>{
  try{data.value=await props.api('/api/storage')}catch(e){error.value=e.message}
})
</script>
<template>
  <p v-if="error" role="alert">{{error}}</p>
  <p v-if="data?.pressure" role="alert">SQLite 已用空间达到 256 MiB，请检查存储余量。</p>
  <p v-if="data?.failure" role="alert">统计写入或清理异常，请检查 SQLite 和可用空间。</p>
  <dl v-if="data">
    <div><dt>数据页 / 库文件</dt><dd>{{mb(data.used)}} / {{mb(data.size)}}</dd></div>
    <div><dt>流量明细</dt><dd>{{data.events.toLocaleString()}} / 200,000</dd></div>
    <div><dt>上次清理</dt><dd>{{time(data.last)}}</dd></div>
    <div><dt>下次清理</dt><dd>{{time(data.next)}}</dd></div>
  </dl>
</template>
