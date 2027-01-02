<script setup>
import {computed, onMounted, onUnmounted, ref, watch} from 'vue'

const props=defineProps(['api','nodes'])
const config=ref({sources:[],interval:0})
const report=ref(null)
const target=ref('')
const selected=ref('')
const busy=ref(false)
const running=ref(false)
const probeReady=ref(false)
const dnsReady=ref(false)
const loaded=ref(false)
const message=ref('')
const error=ref('')
const nodes=computed(()=>props.nodes.filter(n=>n.cfUrl))
const node=computed(()=>nodes.value.find(n=>String(n.id)===selected.value))
const networks=[{id:'telecom',name:'电信'},{id:'unicom',name:'联通'},{id:'mobile',name:'移动'}]
const sourcesByHost=computed(()=>new Map(config.value.sources.map(item=>[item.host,item.name])))
const testedAt=computed(()=>report.value?.results?.length?new Date(report.value.at).toLocaleString('zh-CN',{hour12:false}):'')
let requestID=0
let poll

async function refresh(updateConfig=false){
  const id=++requestID
  const current=selected.value
  try {
    const data=await props.api('/api/cf?node='+encodeURIComponent(current))
    if(id!==requestID)return
    if(updateConfig || !loaded.value)config.value=data.config
    loaded.value=true
    running.value=data.running
    probeReady.value=data.probeReady
    dnsReady.value=data.dnsReady
    report.value=data.report.domain===node.value?.cfDomain?data.report:null
    target.value=data.target
  }catch(e){
    if(id===requestID)error.value=e.message
  }
}

watch(nodes, values=>{
  if(!values.some(item=>String(item.id)===selected.value))selected.value=String(values[0]?.id||'')
},{immediate:true})
watch(selected,()=>{
  report.value=null
  target.value=''
  void refresh()
})
onMounted(()=>{
  void refresh(true)
  poll=setInterval(()=>{void refresh()},8000)
})
onUnmounted(()=>{clearInterval(poll);requestID++})

async function save(){
  if(busy.value)return
  busy.value=true
  error.value=''
  message.value=''
  try{
    config.value=await props.api('/api/cf','PUT',config.value)
    message.value='已保存'
    await refresh()
  }catch(e){error.value=e.message}
  finally{busy.value=false}
}

async function probe(){
  if(!node.value || running.value || busy.value)return
  busy.value=true
  error.value=''
  message.value=''
  try{
    await props.api('/api/cf','POST',{node:node.value.id})
    running.value=true
    message.value='检测已开始，结果会自动刷新'
  }catch(e){error.value=e.message}
  finally{busy.value=false}
}

function metrics(result,network){
  const m=result.networks?.[network]
  return m?.attempts?m:null
}
</script>

<template>
  <div class="cf-workspace">
    <section class="card cf-section" aria-labelledby="cf-probe-heading">
      <header class="cf-header">
        <div>
          <h2 id="cf-probe-heading">三网检测</h2>
          <p>从电信、联通、移动访问当前节点的 CF 播放入口。</p>
        </div>
        <button type="button" class="soft" @click="probe" :disabled="busy || running || !probeReady || !node?.enabled">{{running?'检测中…':'立即检测'}}</button>
      </header>

      <div class="cf-toolbar">
        <label>播放节点
          <select v-model="selected" :disabled="!nodes.length">
            <option v-if="!nodes.length" value="">暂无 CF 节点</option>
            <option v-for="item in nodes" :key="item.id" :value="String(item.id)">{{item.name}}</option>
          </select>
        </label>
        <label>检测间隔
          <select v-model.number="config.interval" :disabled="!loaded || busy">
            <option :value="0">关闭定时检测</option>
            <option v-for="minutes in [5,15,30,60]" :key="minutes" :value="minutes">每 {{minutes}} 分钟</option>
          </select>
        </label>
      </div>

      <label v-if="config.interval" class="cf-schedule-node">定时检测节点
        <select v-model.number="config.scheduledNode" :disabled="!loaded || busy">
          <option :value="0">选择节点</option>
          <option v-for="item in nodes.filter(item=>item.enabled)" :key="item.id" :value="item.id">{{item.name}}</option>
        </select>
      </label>
      <div class="cf-status" v-if="node">
        <span>配置目标 <strong>{{target||node.cfPreferredDomain}}</strong></span>
        <span v-if="report?.recommended">本轮推荐 <strong>{{sourcesByHost.get(report.recommended)||report.recommended}}</strong></span>
        <span v-if="testedAt">最近检测 <strong>{{testedAt}}</strong></span>
        <span v-if="report?.status">{{report.status}}</span>
      </div>
      <p v-if="loaded && !probeReady" class="cf-help">自动检测需要 17CE API 账号和令牌。</p>
      <p class="cf-help">公开拨测可在 ITDOG 的「指定解析」里填优选 CNAME。 <a href="https://www.itdog.cn/http/" target="_blank" rel="noopener noreferrer">打开 ITDOG</a></p>
      <code v-if="node" class="cf-test-url">{{node.cfUrl}}/emby/System/Info/Public</code>
      <p v-if="node?.cfSmart && !dnsReady" class="cf-help">当前为推荐模式。配置 DNS API 后可以自动应用推荐。</p>
      <div class="cf-table-wrap" v-if="report?.results?.length">
        <table>
          <thead><tr><th scope="col">优选来源</th><th v-for="network in networks" :key="network.id" scope="col">{{network.name}}</th></tr></thead>
          <tbody>
            <tr v-for="result in report.results" :key="result.host">
              <th scope="row">{{sourcesByHost.get(result.host)||result.host}} <small v-if="result.error">{{result.error}}</small></th>
              <td v-for="network in networks" :key="network.id">
                <template v-if="metrics(result,network.id)">
                  <strong>{{metrics(result,network.id).successes}} / {{metrics(result,network.id).attempts}}</strong>
                  <small v-if="metrics(result,network.id).successes">连接 {{metrics(result,network.id).connectMs}} ms <template v-if="metrics(result,network.id).firstByteSamples"> · 首字节 {{metrics(result,network.id).firstByteMs}} ms</template></small>
                </template>
                <span v-else>—</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-else-if="node && probeReady" class="cf-help">完成检测后，这里会显示三网的成功次数、连接耗时和首字节时间。</p>
    </section>

    <section class="card cf-section" aria-labelledby="cf-source-heading">
      <header class="cf-header">
        <div>
          <h2 id="cf-source-heading">优选来源</h2>
          <p>已启用的来源可在节点编辑里选择，也会参与三网检测。</p>
        </div>
        <button type="button" class="soft" @click="config.sources.push({name:'',host:'',note:'',enabled:true})" :disabled="!loaded || busy || config.sources.length>=16">添加来源</button>
      </header>
      <div class="cf-source-list">
        <fieldset class="cf-source" v-for="(source,index) in config.sources" :key="index" :disabled="busy">
          <label>名称<input v-model="source.name" maxlength="60"></label>
          <label>CNAME 目标<input v-model="source.host" maxlength="253" inputmode="url" autocapitalize="off" spellcheck="false"></label>
          <label>说明<input v-model="source.note" maxlength="160"></label>
          <label class="cf-enabled"><input type="checkbox" v-model="source.enabled">启用</label>
          <button type="button" class="link" @click="config.sources.splice(index,1)" :aria-label="'移除 '+(source.name||'来源')">移除</button>
        </fieldset>
      </div>
      <footer class="cf-footer">
        <button type="button" class="primary" @click="save" :disabled="busy || !loaded">保存设置</button>
        <span v-if="message" role="status">{{message}}</span>
        <span v-if="error" class="warning" role="alert">{{error}}</span>
      </footer>
    </section>
  </div>
</template>

<style scoped>
.cf-workspace{display:grid;gap:18px;min-width:0}
.cf-section{display:grid;gap:15px;padding:clamp(14px,2.6vw,24px);min-width:0}
.cf-header,.cf-footer,.cf-status{display:flex;align-items:center;gap:12px;flex-wrap:wrap}
.cf-header{justify-content:space-between}
.cf-header h2,.cf-header p{margin:0}
.cf-header p{margin-top:5px}
.cf-toolbar{display:grid;grid-template-columns:minmax(0,2fr) minmax(0,1fr);gap:12px}
.cf-toolbar label,.cf-schedule-node,.cf-source label{display:grid;gap:5px;min-width:0;color:var(--muted);font-size:.875rem}
.cf-toolbar select,.cf-schedule-node select{width:100%;min-height:42px;padding:8px;border:1px solid var(--line);border-radius:8px;color:var(--ink);background:var(--field);color-scheme:dark;font:inherit}
.cf-status,.cf-source{padding:12px;border:1px solid var(--line);border-radius:12px;background:linear-gradient(140deg,#ffffff09,#ffffff02);box-shadow:inset 0 1px #ffffff12}
.cf-status{color:var(--muted);font-size:.875rem;overflow-wrap:anywhere}
.cf-status strong,.cf-table-wrap strong{color:var(--ink);font-variant-numeric:tabular-nums}
.cf-help{margin:0}
.cf-test-url{overflow-wrap:anywhere;user-select:all}
.cf-help a{color:var(--gold);text-decoration:none}
.cf-source-list{display:grid;gap:8px}
.cf-source{margin:0;min-width:0;display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1.65fr) minmax(0,1.5fr) auto auto;align-items:end;gap:8px}
.cf-source input{width:100%;min-width:0}
.cf-source .cf-enabled{display:flex;gap:5px;align-items:center;min-height:40px}
.cf-source .cf-enabled input{width:auto;min-height:0}
.cf-table-wrap{overflow:auto}
.cf-table-wrap table{width:100%;min-width:540px;border-collapse:collapse;text-align:left}
.cf-table-wrap th,.cf-table-wrap td{padding:9px;border-bottom:1px solid var(--line)}
.cf-table-wrap small{display:block;color:var(--muted);white-space:normal}
.cf-workspace :is(select,input,button):focus-visible{outline:2px solid var(--gold);outline-offset:2px}
@media(max-width:680px){.cf-toolbar{grid-template-columns:1fr}.cf-source{grid-template-columns:1fr 1fr}.cf-source label:nth-child(2),.cf-source label:nth-child(3){grid-column:1/-1}}
@media(prefers-reduced-motion: reduce){.cf-workspace :is(select,input,button){transition:none}}
</style>
