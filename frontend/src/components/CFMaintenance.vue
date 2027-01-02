<script setup>
import {computed, onMounted, onUnmounted, ref, watch} from 'vue'

import PanelSelect from './PanelSelect.vue'

const props=defineProps(['api','nodes','copy'])
const emit=defineEmits(['configure'])
const config=ref({sources:[],interval:0,scheduledNode:0})
const report=ref(null)
const target=ref('')
const selected=ref('')
const publicAddress=ref('')
const publicSection=ref(null)
const publicHost=ref('')
const editing=ref(-1)
const copyNotice=ref('')
const nodeOptions=computed(()=>nodes.value.map(item=>({label:item.name,value:String(item.id)})))
const scheduleOptions=computed(()=>[{label:'选择节点',value:0},...nodes.value.filter(item=>item.enabled).map(item=>({label:item.name,value:item.id}))])
const intervalOptions=computed(()=>[{label:'关闭定时检测',value:0},...(provider.value==='17CE'?[5,15,30,60]:[15,30,60]).map(value=>({label:'每 '+value+' 分钟',value}))])
const sourceOptions=computed(()=>config.value.sources.filter(item=>item.host.trim()).map(item=>({label:item.name.trim()||item.host,value:item.host})))
const effectivePublicHost=computed(()=>sourceOptions.value.some(item=>item.value===publicHost.value)?publicHost.value:'')
const configuredHost=computed(()=>target.value||node.value?.cfPreferredDomain||'')
const targetHasResults=computed(()=>report.value?.results?.some(result=>result.host===configuredHost.value && !result.error && networks.every(network=>result.networks?.[network.id]?.samples)))
const tcpTarget=computed(()=>effectivePublicHost.value?effectivePublicHost.value+':443':'')

const busy=ref(false)
const running=ref(false)
const probeReady=ref(false)
const provider=ref('')
const dnsReady=ref(false)
const loaded=ref(false)
const savedInterval=ref(0)
const message=ref('')
const error=ref('')
const nodes=computed(()=>props.nodes.filter(n=>n.cfUrl))
const node=computed(()=>nodes.value.find(n=>String(n.id)===selected.value))
const networks=[{id:'telecom',name:'电信'},{id:'unicom',name:'联通'},{id:'mobile',name:'移动'}]
const sourcesByHost=computed(()=>new Map(config.value.sources.map(item=>[item.host,item.name])))
const resultsByHost=computed(()=>new Map((report.value?.results||[]).map(result=>[result.host,result])))
const networkLeaders=computed(()=>{
  const leaders={}
  for(const {id} of networks){
    const candidates=config.value.sources.filter(source=>source.enabled).map(source=>({
      host:source.host,measurement:metrics(resultsByHost.value.get(source.host),id),
    })).filter(({measurement})=>measurement?.samples && measurement.successes)
    if(candidates.length<2)continue
    candidates.sort(compareSuccessRates)
    const highestRate=candidates.filter(candidate=>compareSuccessRates(candidate,candidates[0])===0)
    if(highestRate.length===1){
      leaders[id]={host:highestRate[0].host,basis:'成功率最高'}
      continue
    }
    const useFirstByte=highestRate.every(({measurement})=>measurement.firstByteSamples)
    if(!useFirstByte && !highestRate.every(({measurement})=>measurement.connectMs>0))continue
    const timeKey=useFirstByte?'firstByteMs':'connectMs'
    highestRate.sort((a,b)=>a.measurement[timeKey]-b.measurement[timeKey])
    if(highestRate[0].measurement[timeKey]<highestRate[1].measurement[timeKey]){
      leaders[id]={host:highestRate[0].host,basis:useFirstByte?'成功率相同，首字节更快':'成功率相同，连接更快'}
    }
  }
  return leaders
})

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
    savedInterval.value=data.config.interval
    loaded.value=true
    running.value=data.running
    probeReady.value=data.probeReady
    provider.value=data.provider
    dnsReady.value=data.dnsReady
    report.value=data.report.verifiedCf && data.report.domain===node.value?.cfDomain?data.report:null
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
  copyNotice.value=''
  if(node.value)publicAddress.value=node.value.cfUrl+'/emby/System/Info/Public'
  void refresh()
})
onMounted(()=>{
  if(node.value)publicAddress.value=node.value.cfUrl+'/emby/System/Info/Public'
  void refresh(true)
  poll=setInterval(()=>{void refresh()},8000)
})
onUnmounted(()=>{clearInterval(poll);requestID++})

async function copyField(value,label){
  copyNotice.value=await props.copy(value,label)
}

async function copyRecommendation(){
  message.value=await props.copy(report.value.recommended,'推荐 CNAME')
}

function addSource(){
  config.value.sources.push({name:'',host:'',note:'',enabled:true})
  editing.value=config.value.sources.length-1
}

function removeSource(index){
  config.value.sources.splice(index,1)
  editing.value=-1
}

async function save(){
  if(busy.value)return
  busy.value=true
  error.value=''
  message.value=''
  try{
    config.value=await props.api('/api/cf','PUT',config.value)
    message.value='已保存'
    editing.value=-1
    await refresh()
    return true
  }catch(e){error.value=e.message;return false}
  finally{busy.value=false}
}

async function enableAndProbe(){
  if(busy.value || running.value || !node.value?.enabled)return
  for(const source of config.value.sources)source.enabled=true
  if(await save())await probe()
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

function testSource(source){
  publicHost.value=source.host
  publicSection.value?.scrollIntoView({block:'start'})
  publicSection.value?.querySelector('a')?.focus({preventScroll:true})
}

function compareSuccessRates(a,b){
  const x=a.measurement
  const y=b.measurement
  return y.successes*x.attempts-x.successes*y.attempts
}

function networkSummary(source,network){
  const result=resultsByHost.value.get(source.host)
  const measurement=metrics(result,network)
  if(result?.error)return {value:'探测异常',detail:result.error}
  if(!measurement)return {value:'未实测',detail:''}
  if(!measurement.samples)return {value:'无响应',detail:measurement.attempts+' 个探针'}
  if(!measurement.successes)return {value:'未通过',detail:'0 / '+measurement.attempts+' 成功'}
  const timing=measurement.firstByteSamples?'首字节':'连接'
  const latency=measurement.firstByteSamples?measurement.firstByteMs:measurement.connectMs
  return {value:latency+' ms',detail:timing+' · '+measurement.successes+'/'+measurement.attempts+' 成功'}
}

function metrics(result,network){
  const m=result?.networks?.[network]
  return m?.attempts?m:null
}
</script>

<template>
  <div class="cf-workspace">
    <section ref="publicSection" class="card cf-section cf-public" aria-labelledby="cf-public-heading">
      <header class="cf-header">
        <div>
          <h2 id="cf-public-heading">公开三网测试</h2>
          <p>用 ITDOG 从大陆电信、联通、移动发起检测。</p>
        </div>
        <a class="cf-primary-link" href="https://www.itdog.cn/http/" target="_blank" rel="noopener noreferrer">打开 ITDOG 网站测速</a>
      </header>

      <div class="cf-form-row">
        <div class="cf-field">
          <label for="cf-public-url">播放测试 URL</label>
          <div class="cf-copy">
            <input id="cf-public-url" v-model="publicAddress" type="url" placeholder="https://cf.example.com/emby/System/Info/Public" spellcheck="false">
            <button type="button" class="soft" :disabled="!publicAddress.trim()" @click="copyField(publicAddress.trim(),'测试 URL')">复制</button>
          </div>
        </div>
        <div class="cf-field">
          <span>优选来源</span>
          <PanelSelect :model-value="effectivePublicHost" :options="sourceOptions" label="优选来源" @update:model-value="publicHost=$event"/>
        </div>
      </div>
      <div v-if="effectivePublicHost" class="cf-target">
        <span>指定解析</span>
        <code>{{effectivePublicHost}}</code>
        <button type="button" class="soft" @click="copyField(effectivePublicHost,'CNAME')">复制 CNAME</button>
      </div>
      <p class="cf-help">在 ITDOG 粘贴测试 URL，再到「高级选项 → 指定解析」粘贴 CNAME。</p>
      <div v-if="!nodes.length" class="cf-empty">
        <div><strong>尚未配置 CF 播放入口</strong><p>可以手动填已有的播放 URL，或先测所选 CNAME 的 443 连通性。</p></div>
        <button type="button" class="soft" @click="emit('configure')">去节点配置</button>
      </div>
      <div class="cf-public-tools">
        <a v-if="tcpTarget" :href="'https://www.itdog.cn/tcping/'+encodeURIComponent(tcpTarget)" target="_blank" rel="noopener noreferrer">测候选 443 连通性</a>
        <a v-else href="https://www.itdog.cn/tcping/" target="_blank" rel="noopener noreferrer">打开 TCPing</a>
        <span v-if="copyNotice" role="status">{{copyNotice}}</span>
      </div>
    </section>

    <section class="card cf-section" aria-labelledby="cf-probe-heading">
      <header class="cf-header">
        <div>
          <h2 id="cf-probe-heading">面板自动检测</h2>
          <p>{{provider==='17CE'?'使用 17CE 大陆三网探针。':'使用 Globalping 大陆三网公开探针，无需账号或 Token。'}}</p>
        </div>
        <button v-if="probeReady && node?.enabled" type="button" class="primary" @click="probe" :disabled="busy || running">{{running?'检测中…':'立即检测'}}</button>
      </header>
      <div v-if="probeReady && !node?.enabled" class="cf-empty">
        <div><strong>需要启用 CF 节点</strong><p>启用节点并设置 CF 播放域名后，即可发起面板检测。</p></div>
        <button type="button" class="soft" @click="emit('configure')">去节点配置</button>
      </div>
      <div v-if="nodes.length || config.interval || savedInterval" class="cf-form-row">
        <div v-if="nodes.length" class="cf-field">
          <span>播放节点</span>
          <PanelSelect v-model="selected" :options="nodeOptions" label="播放节点" />
        </div>
        <div v-if="(probeReady && nodes.length) || config.interval || savedInterval" class="cf-field">
          <span>检测间隔</span>
          <PanelSelect v-model="config.interval" :options="intervalOptions" :disabled="!loaded || busy" label="检测间隔"/>
        </div>
        <div v-if="config.interval" class="cf-field">
          <span>定时检测节点</span>
          <PanelSelect v-model="config.scheduledNode" :options="scheduleOptions" :disabled="!loaded || busy" label="定时检测节点"/>
        </div>
      </div>
      <div class="cf-status" v-if="node">
        <span>已保存的目标 <strong>{{configuredHost||'尚未选择'}}</strong></span>
        <span v-if="!targetHasResults" class="cf-pending">未有该目标的三网实测结果</span>
        <span v-if="report?.recommended">本轮推荐 <strong>{{sourcesByHost.get(report.recommended)||report.recommended}}</strong></span>
        <button v-if="report?.recommended" type="button" class="soft" @click="copyRecommendation">复制推荐 CNAME</button>
        <span v-else-if="report?.results?.length && !report.status">本轮没有符合三网条件的来源</span>
        <span v-if="testedAt">最近检测 <strong>{{testedAt}}</strong><template v-if="report.provider"> · {{report.provider}}</template></span>
        <span v-if="report?.status">{{report.status}}</span>
      </div>
      <p v-if="node?.cfSmart && !dnsReady" class="cf-help">当前为推荐模式。配置 DNS API 后可以自动应用推荐。</p>
      <div class="cf-table-wrap" v-if="report?.results?.length">
        <table>
          <thead><tr><th scope="col">优选来源</th><th v-for="network in networks" :key="network.id" scope="col">{{network.name}}</th></tr></thead>
          <tbody>
            <tr v-for="result in report.results" :key="result.host">
              <th scope="row">{{sourcesByHost.get(result.host)||result.host}} <small v-if="result.ip">{{result.error?'指定探测 IP':'实测 IP'}} {{result.ip}}</small> <small v-if="result.error">{{result.error}}</small></th>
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
      <div v-if="(probeReady && nodes.length) || config.interval || savedInterval" class="cf-footer">
        <button type="button" class="soft" @click="save" :disabled="busy || !loaded">保存检测设置</button>
      </div>
      <span v-if="message" role="status">{{message}}</span>
      <span v-if="error" class="warning" role="alert">{{error}}</span>
    </section>

    <section class="card cf-section" aria-labelledby="cf-source-heading">
      <header class="cf-header">
        <div>
          <h2 id="cf-source-heading">优选来源</h2>
          <p>对比同一播放节点下各来源的最近一轮三网结果。</p>
        </div>
        <div class="cf-public-tools">
          <button v-if="node?.enabled && config.sources.length" type="button" class="soft" @click="enableAndProbe" :disabled="busy || running || !loaded">全部启用并检测</button>
          <button type="button" class="soft" @click="addSource" :disabled="!loaded || busy || config.sources.length>=16">添加来源</button>
          <button type="button" class="primary" @click="save" :disabled="busy || !loaded">保存来源</button>
        </div>
      </header>
      <div class="cf-source-context">
        <div v-if="nodes.length" class="cf-comparison-node">
          <span>对比节点</span>
          <PanelSelect v-model="selected" :options="nodeOptions" label="对比节点"/>
        </div>
        <span v-else>暂无 CF 播放节点</span>
        <span v-if="testedAt">检测时间 {{testedAt}}</span>
        <span v-else>暂无面板检测结果 · 可从任一来源打开公开测试</span>
      </div>
      <div class="cf-source-list">
        <div v-for="(source,index) in config.sources" :key="index" class="cf-source">
          <div class="cf-source-row">
            <div class="cf-source-info">
              <div class="cf-source-title">
                <strong>{{source.name||'新来源'}}</strong>
                <span>{{source.enabled?'已启用':'已停用'}}</span>
                <span v-if="source.host && source.host===configuredHost">已保存目标</span>
                <span v-if="source.host && source.host===report?.recommended" class="cf-recommended">本轮推荐</span>
              </div>
              <div class="cf-source-address"><code>{{source.host}}</code><p v-if="source.note">{{source.note}}</p></div>
            </div>
            <dl class="cf-network-scores" :aria-label="(source.name||'新来源')+' 三网结果'">
              <div v-for="network in networks" :key="network.id" :class="{'cf-network-leader':networkLeaders[network.id]?.host===source.host}">
                <dt>{{network.name}} <span v-if="networkLeaders[network.id]?.host===source.host":title="networkLeaders[network.id].basis">本轮领先</span></dt>
                <dd v-for="summary in [networkSummary(source,network.id)]" :key="network.id">
                  <strong>{{summary.value}}</strong>
                  <small v-if="summary.detail" :title="summary.detail">{{summary.detail}}</small>
                </dd>
              </div>
            </dl>
            <div class="cf-source-actions">
              <button v-if="source.host.trim()" type="button" class="soft" :aria-label="'公开测试 '+(source.name||source.host)" @click="testSource(source)">公开测</button>
              <button type="button" class="soft" :aria-expanded="editing===index" @click="editing=editing===index?-1:index">{{editing===index?'收起':'编辑'}}</button>
            </div>
          </div>
          <fieldset v-if="editing===index" class="cf-edit" :disabled="busy">
            <label>名称<input v-model="source.name" maxlength="60"></label>
            <label>CNAME 目标<input v-model="source.host" maxlength="253" inputmode="url" autocapitalize="off" spellcheck="false"></label>
            <label>说明<input v-model="source.note" maxlength="160"></label>
            <label class="cf-enabled"><input type="checkbox" v-model="source.enabled">启用</label>
            <button type="button" class="link" @click="removeSource(index)" :aria-label="'移除 '+(source.name||'来源')">移除</button>
          </fieldset>
        </div>
      </div>
      <p v-if="loaded && !config.sources.length" class="cf-help">尚无优选来源。</p>
    </section>
  </div>
</template>

<style scoped>
.cf-workspace{display:grid;gap:18px;min-width:0}
.cf-section{display:grid;gap:14px;padding:clamp(14px,2.6vw,24px);min-width:0}
.cf-header,.cf-footer,.cf-status,.cf-public-tools{display:flex;align-items:center;gap:10px 14px;flex-wrap:wrap}
.cf-header{justify-content:space-between}
.cf-header h2,.cf-header p,.cf-empty p,.cf-source-address p{margin:0}
.cf-header p,.cf-empty p{margin-top:4px}
.cf-primary-link{display:inline-flex;align-items:center;justify-content:center;min-height:44px;padding:8px 14px;border-radius:10px;background:var(--gold);color:#17130d;font-weight:650;text-decoration:none}
.cf-form-row{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(100%,220px),1fr));gap:12px}
.cf-field,.cf-edit label{display:grid;gap:5px;min-width:0;color:var(--muted);font-size:.875rem}
.cf-copy{display:grid;grid-template-columns:minmax(0,1fr) auto;gap:6px}
.cf-copy input,.cf-edit input{width:100%;min-width:0}
.cf-empty,.cf-status,.cf-target,.cf-source{padding:12px;border:1px solid var(--line);border-radius:12px;background:linear-gradient(140deg,#ffffff09,#ffffff02);box-shadow:inset 0 1px #ffffff12}
.cf-empty{display:flex;align-items:center;justify-content:space-between;gap:8px 16px;flex-wrap:wrap}
.cf-target{display:grid;grid-template-columns:auto minmax(0,1fr) auto;align-items:center;gap:8px}
.cf-target code,.cf-source code,.cf-status strong,.cf-empty code{overflow-wrap:anywhere}
.cf-pending,.cf-status,.cf-source-title span,.cf-help{color:var(--muted);font-size:.875rem}
.cf-status strong,.cf-table-wrap strong{color:var(--ink);font-variant-numeric:tabular-nums}
.cf-help{margin:0}
.cf-empty a,.cf-public-tools a{color:var(--gold)}
.cf-source-list{display:grid;gap:7px}
.cf-source-title{display:flex;align-items:baseline;gap:8px;flex-wrap:wrap;min-width:120px}
.cf-source-row{display:grid;grid-template-columns:minmax(170px,1fr) minmax(290px,1.4fr) auto;align-items:center;gap:12px}
.cf-source-info,.cf-source-address{min-width:0}
.cf-source-context,.cf-source-actions,.cf-comparison-node{display:flex;align-items:center;gap:8px;flex-wrap:wrap}
.cf-source-context{color:var(--muted);font-size:.875rem}
.cf-public{scroll-margin-top:92px}
.cf-source-row .cf-network-scores{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:6px;margin:0}
.cf-network-scores>div{min-width:0;padding:6px 8px;border:1px solid var(--line);border-radius:8px;box-shadow:inset 0 1px #ffffff0e}
.cf-network-scores dt{display:flex;align-items:baseline;gap:4px;flex-wrap:wrap;font-size:.8rem;color:var(--muted)}
.cf-network-scores dd{display:grid;gap:2px;margin:0;font-variant-numeric:tabular-nums;overflow-wrap:anywhere}
.cf-network-scores small{color:var(--muted);line-height:1.25}
.cf-network-scores .cf-network-leader{border-color:#8acdb66b;background:#8acdb611}
.cf-network-leader dt span,.cf-source-title .cf-recommended{color:#b1d8cc}
@media(max-width:1000px){.cf-source-row{grid-template-columns:minmax(0,1fr) auto}.cf-network-scores{grid-column:1/-1;grid-row:2}}
@media(max-width:520px){.cf-source-row{grid-template-columns:minmax(0,1fr)}.cf-network-scores{grid-row:auto}.cf-source-actions{justify-content:flex-end}}
.cf-source-address p{font-size:.875rem}
.cf-edit{margin:10px 0 0;padding:10px 0 0;border-top:1px solid var(--line);display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1.65fr) minmax(0,1.5fr) auto auto;align-items:end;gap:8px}
.cf-edit .cf-enabled{display:flex;gap:5px;align-items:center;min-height:40px}
.cf-edit .cf-enabled input{width:auto;min-height:0}
.cf-table-wrap{overflow:auto}
.cf-table-wrap table{width:100%;min-width:540px;border-collapse:collapse;text-align:left}
.cf-table-wrap th,.cf-table-wrap td{padding:9px;border-bottom:1px solid var(--line)}
.cf-table-wrap small{display:block;color:var(--muted);white-space:normal}
.cf-workspace :is(a,input,button):focus-visible{outline:2px solid var(--gold);outline-offset:2px}
@media(max-width:680px){.cf-edit{grid-template-columns:1fr 1fr}.cf-edit label:nth-child(2),.cf-edit label:nth-child(3){grid-column:1/-1}.cf-target{grid-template-columns:minmax(0,1fr) auto}.cf-target>span{grid-column:1/-1}}
@media(prefers-reduced-motion: reduce){.cf-workspace :is(a,input,button){transition:none}}
</style>
