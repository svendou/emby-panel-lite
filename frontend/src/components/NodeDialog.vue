<script setup>
import {endpoints,isRelayOnly,playback} from '../playback'
import {computed, onMounted, onUnmounted, ref} from 'vue'
import Icon from './Icon.vue'
import PanelSelect from './PanelSelect.vue'

const props = defineProps(['kind','node','nodes','settings','api','copy','insecure'])
const emit = defineEmits(['close','saved'])
const dialog = ref()
const n = props.node
const viaDomain=props.settings.accessMode && props.settings.accessMode!=='direct'
const primary=viaDomain?n?.nodeDomain:n?.ingress==='port'?n.publicPort:''
const secondary=viaDomain?n?.relayDomain:n?.relayPort
const relayOnly=isRelayOnly(n)
const cfSources=ref([])
const savedCFSource=n?.cfPreferredDomain||''
const cfSource=ref(n?.cfSmart?'smart':savedCFSource?'custom':'')
const customCFSource=ref(savedCFSource)
const cfTarget=computed(()=>cfSource.value==='smart'?(form.value.cf.trim().toLowerCase()===n?.cfDomain?savedCFSource:''):
  cfSource.value==='custom'?customCFSource.value.trim().toLowerCase().replace(/\.$/,''):cfSource.value)
const cfOptions=computed(()=>[
  {value:'',label:'暂不选择'},
  {value:'smart',label:'智能选择 · 按三网检测结果推荐'},
  ...cfSources.value.map(item=>({value:item.host,label:item.name+' · '+item.host})),
  {value:'custom',label:'手动输入域名'},
])
const cfDetail=computed(()=>cfSources.value.find(item=>item.host===cfSource.value)?.note)
const form=ref({name:n?.name||'',targetUrl:n?.targetUrl||'',
  direct:String(relayOnly?'':primary||''),vps:String((relayOnly?primary:secondary)||''),cf:n?.cfDomain||''})
const fields=viaDomain?['direct','vps','cf']:['direct','vps']
const entryExample={direct:'direct.example.com',vps:'vps.example.com',cf:'cf-emby.example.com'}
function validDomain(value){
  const parts=value.split('.')
  return value.length<=253 && parts.length>=2 && parts.at(-1).length>=2 && !/^\d+$/.test(parts.at(-1)) &&
    parts.every(part=>/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(part))
}
const values=computed(()=>fields.map(mode=>form.value[mode].trim().toLowerCase()))
const hasEntry=computed(()=>values.value.some(Boolean))
const conflict=computed(()=>{
  if(props.kind!=='edit')return ''
  const [a,b,cf]=values.value
  const others=props.nodes.filter(item=>item.id!==n?.id)
  if(a && b && (viaDomain?a===b:Number(a)===Number(b)))return '直连与 VPS 的'+(viaDomain?'域名':'端口')+'不能相同'
  if(cf && [a,b].includes(cf))return 'CF 中转必须使用独立的播放域名'
  if(cf && (cfTarget.value || cfSource.value==='custom') && (!validDomain(cfTarget.value)||cfTarget.value===cf))return '请填写有效的优选域名，且不能与播放域名相同'
  for(const value of values.value.filter(Boolean)){
    if(!viaDomain){
      const port=Number(value)
      if(!/^\d{1,5}$/.test(value)||port<1||port>65535)return '请输入 1 到 65535 之间的整数'
      if(port===Number(props.settings.panelPort))return '端口 '+port+' 已用于管理面板'
      if(port===Number(props.settings.proxyPort))return '端口 '+port+' 已用于网关'
      const taken=others.find(item=>item.ingress==='port' && [item.publicPort,item.relayPort].includes(port))
      if(taken)return '端口 '+port+' 已分配给「'+taken.name+'」'
      continue
    }
    if(!validDomain(value))
      return '请输入完整域名，不含协议、端口或路径'
    if(props.settings.panelURL && new URL(props.settings.panelURL).hostname===value)return '此域名已用于管理面板'
    const taken=others.find(item=>[item.nodeDomain,item.relayDomain,item.cfDomain].includes(value))
    if(taken)return value+' 已分配给「'+taken.name+'」'
  }
  return ''
})
const choices=endpoints(n)
const selected=ref(choices[0]?.url)
const title = props.kind === 'client' ? '客户端配置' : props.kind === 'delete' ? '删除节点' : n ? '编辑节点' : '添加节点'
const endpoint = n ? '/api/nodes/' + n.id : '/api/nodes'
const entry = computed(() => {
  try {
    const u = new URL(selected.value)
    const tls = u.protocol === 'https:'
    return {'主机':u.hostname, '路径':u.pathname==='/'?'留空':u.pathname, '端口':u.port || (tls ? '443' : '80'), HTTPS:tls ? '开启' : '关闭'}
  } catch { return null }
})
const busy = ref(false)
const stage=ref(''), elapsed=ref(0)
let clock, poll, activeTask
function stopProgress(){
  clearInterval(clock)
  clearTimeout(poll)
  activeTask=null
  stage.value=''
}
function trackProgress(){
  const task=Array.from(crypto.getRandomValues(new Uint32Array(4))).join('-')
  activeTask=task
  const headers={'X-Node-Task':task}
  const start=Date.now()
  elapsed.value=0
  stage.value='正在提交入口配置'
  clock=setInterval(()=>{elapsed.value=Math.floor((Date.now()-start)/1000)},1000)
  async function update(){
    try{
      const result=await props.api('/api/nodes/domain-progress','GET',undefined,headers)
      if(activeTask===task && result.stage)stage.value=result.stage
    }catch{
      if(activeTask===task)stage.value='暂时无法获取进度，仍在等待保存结果'
    }
    if(activeTask===task)poll=setTimeout(update,2000)
  }
  poll=setTimeout(update,650)
  return headers
}
const error = ref('')
const notice = ref('')
const shown = ref(false)
const checking=ref(false),result=ref(''),passed=ref(false)
async function checkEntry(){
  if(checking.value)return
  checking.value=true
  result.value=''
  passed.value=false
  try{
    if(location.protocol==='https:' && selected.value.startsWith('http:'))throw Error('浏览器限制 HTTPS 页面检测 HTTP 入口，请先配置入口证书。')
    const res=await fetch(selected.value+'/emby/System/Info/Public',{credentials:'omit',cache:'no-store',redirect:'error',referrerPolicy:'no-referrer',signal:AbortSignal.timeout(9000)})
    if(!res.ok)throw Error('入口返回 HTTP '+res.status)
    const info=await res.json()
    if(!info.ServerName&&!info.Id)throw Error('入口没有返回 Emby 服务信息，请检查路径和反代。')
    const addresses=[info.WanAddress,info.LocalAddress,...(info.LocalAddresses||[]),...(info.RemoteAddresses||[])].filter(Boolean)
    if(addresses.some(url=>url.replace(/\/$/,'')!==selected.value))throw Error('入口可达，但服务返回了其他地址，客户端可能会绕过反代。')
    result.value='当前浏览器可达 · '+(info.ServerName||'Emby')+'。此检测不含登录和播放。'
    passed.value=true
  }catch(e){result.value=e instanceof TypeError || e.name==='TimeoutError'?'浏览器未能验证入口，请检查网络、证书、端口及跨域限制。':e.message}
  finally{checking.value=false}
}
const secret = ref({username:'',password:''})
const replace = ref(!n?.hasCredentials)
const remove = ref(false)
let timer
onMounted(async () => {
  dialog.value.showModal()
  if(!viaDomain || props.kind!=='edit')return
  const initial=cfSource.value
  try{
    const result=await props.api('/api/cf')
    cfSources.value=result.config.sources.filter(item=>item.enabled)
    if(initial==='custom' && cfSource.value===initial && customCFSource.value===savedCFSource &&
      cfSources.value.some(item=>item.host===savedCFSource))cfSource.value=savedCFSource
  }catch(e){error.value=e.message}
})
onUnmounted(() => {stopProgress();clearTimeout(timer); secret.value = {}})
function close() {
  if (!busy.value) dialog.value.close()
}
function hideSecret() {
  clearTimeout(timer)
  secret.value = {username:'',password:''}
  shown.value = false
}
async function reveal() {
  error.value = ''
  busy.value = true
  try {
    secret.value = await props.api(endpoint + '/credentials','POST',{}, {'X-Panel-Action':'reveal'})
    shown.value = true
    timer = setTimeout(hideSecret, 30000)
  } catch (e) { error.value = e.message }
  finally { busy.value = false }
}
async function copyValue(value,label) {
  notice.value = await props.copy(value,label)
}
async function submit() {
  if (busy.value) return
  error.value = ''
  busy.value = true
  try {
    if (props.kind === 'delete') {
      await props.api(endpoint,'DELETE')
      emit('saved', null)
      return
    }
    if(conflict.value)return
    if(!hasEntry.value)throw Error('至少填写一个播放入口')
    const {name,targetUrl}=form.value
    const ingress=viaDomain ? 'root' : 'port'
    if (!name.trim()) throw Error('请填写节点名称')
    let url
    try { url = new URL(targetUrl.trim()) } catch { throw Error('请输入完整的 HTTPS 上游地址') }
    if (url.protocol !== 'https:' || url.username || url.password || url.hash || url.search)
      throw Error('上游须使用 HTTPS，地址中不能包含账号或查询参数')
    const [direct,vps,cf]=values.value
    const strategy=direct && vps?'dual':vps?'vps':'direct'
    const data={name:name.trim(),targetUrl:targetUrl.trim(),ingress,strategy,enabled:n?.enabled??true}
    if(viaDomain){
      data.nodeDomain=direct||vps
      data.relayDomain=direct?vps:''
      data.cfDomain=cf
      if(cfSource.value!=='smart' || cf!==n?.cfDomain)data.cfPreferredDomain=cf?cfTarget.value:''
      data.cfSmart=!!cf && cfSource.value==='smart'
    }else{
      data.publicPort=Number(direct||vps)
      data.relayPort=direct?Number(vps):0
    }
    if (remove.value) data.credentials = {username:'',password:''}
    else if (replace.value && (secret.value.username || secret.value.password)) data.credentials = secret.value
    const changingDomain=viaDomain && (data.nodeDomain!==(n?.nodeDomain||'')||data.relayDomain!==(n?.relayDomain||'')||data.cfDomain!==(n?.cfDomain||''))
    const result = await props.api(endpoint,n ? 'PUT' : 'POST',data,changingDomain?trackProgress():{})
    emit('saved',result.node)
  } catch(e) {
    error.value = e.message
    requestAnimationFrame(()=>dialog.value?.querySelector('[role="alert"]')?.scrollIntoView({block:'nearest'}))
  }
  finally { stopProgress(); busy.value = false }
}
</script>

<template>
  <dialog ref="dialog" aria-labelledby="dialog-title" @close="emit('close')" @cancel="busy && $event.preventDefault()"
          @click.self="close" :class="kind">
    <div class="dialog-inner">
      <div class="line">
        <h2 id="dialog-title">{{ title }}</h2>
        <button class="icon" aria-label="关闭" :disabled="busy" @click="close"><Icon name="close"/></button>
      </div>
      <template v-if="kind === 'client'">
        <h3 class="node-title">{{ n.name }}</h3>
        <div v-if="choices.length>1" class="segments" role="group" aria-label="播放入口">
          <label v-for="item in choices" :key="item.mode">
            <input type="radio" name="entry" :value="item.url" v-model="selected" :disabled="checking" @change="result='';notice=''">
            <span :class="item.mode"><Icon v-if="selected===item.url" name="check"/>{{playback[item.mode]}}</span>
          </label>
        </div>
        <div class="copy-line"><code>{{ selected }}</code><button class="soft" @click="copyValue(selected,'地址')"><Icon name="copy"/>复制地址</button></div>
        <div v-if="selected===n.cfUrl && n.cfPreferredDomain" class="cf-preferred">
          <span>CNAME 目标</span>
          <div class="copy-line"><code>{{n.cfPreferredDomain}}</code><button class="soft" @click="copyValue(n.cfPreferredDomain,'CNAME 目标')">复制</button></div>
        </div>
        <dl v-if="entry">
          <div v-for="(value,key) in entry" :key="key"><dt>{{ key }}</dt><dd>{{ value }}
            <button v-if="key !== 'HTTPS' && value !== '留空'" class="icon" :aria-label="'复制'+key" @click="copyValue(value,key)"><Icon name="copy"/></button></dd></div>
        </dl>
        <p v-if="entry?.HTTPS === '关闭'" class="warning">该入口使用 HTTP，公网登录会明文传输凭据。</p>
        <div class="line"><h3>{{playback[choices.find(item=>item.url===selected)?.mode]}}入口</h3><button class="soft" :disabled="checking||!n.enabled" @click="checkEntry">{{checking?'检测中…':'检测入口'}}</button></div>
        <p v-if="result" role="status" :class="passed?'online':'warning'">{{result}}</p>
        <div class="line"><h3>Emby 账号</h3>
          <button v-if="n.hasCredentials" class="soft" :disabled="busy" @click="shown ? hideSecret() : reveal()">{{ shown ? '隐藏' : '查看账号密码' }}</button>
          <span v-else>未保存</span>
        </div>
        <p v-if="n.hasCredentials && insecure && !shown" class="warning">面板连接未加密，建议先使用 HTTPS 或 SSH 隧道。</p>
        <dl v-if="shown">
          <div v-for="(label,key) in {username:'账号',password:'密码'}" :key="key"><dt>{{ label }}</dt>
            <dd><code>{{ secret[key] || '未填写' }}</code><button v-if="secret[key]" class="icon" :aria-label="'复制'+label" @click="copyValue(secret[key],label)"><Icon name="copy"/></button></dd>
          </div>
        </dl>
        <p v-if="notice" role="status" class="success">{{ notice }}</p>
        <p v-if="error" role="alert">{{ error }}</p>
      </template>
      <form v-else @submit.prevent="submit" novalidate autocomplete="off">
        <p v-if="kind === 'delete'">确定删除「{{ n.name }}」？该节点的入口、账号密码和流量记录将一起删除，无法恢复。</p>
        <fieldset v-else class="node-fields" :disabled="busy">
          <label>节点名称<input v-model="form.name" autofocus maxlength="100" placeholder="例如：星河影院" required></label>
          <label>上游 Emby 地址<input type="url" v-model="form.targetUrl" placeholder="https://media.example.com:443" required autocapitalize="off" spellcheck="false"></label>
          <fieldset class="entry-fields">
            <legend>播放{{viaDomain?'域名':'端口'}} <span>至少填写一个</span></legend>
            <label v-for="mode in fields" :key="mode">
              <span :class="mode">{{playback[mode]}}</span>
              <input v-model="form[mode]" :inputmode="viaDomain?'url':'numeric'" type="text" :maxlength="viaDomain?253:5"
                :placeholder="viaDomain?entryExample[mode]:(mode==='direct'?'58444':'58445')"
                autocapitalize="off" spellcheck="false" :aria-invalid="!!conflict" :aria-describedby="conflict?'entry-error':undefined">
            </label>
          </fieldset>
          <fieldset v-if="viaDomain && form.cf.trim()" class="cf-preferred">
            <legend>CF 优选来源</legend>
            <label>公共 CNAME
              <PanelSelect v-model="cfSource" :options="cfOptions" :teleport-target="dialog" :disabled="busy" label="CF 优选来源"/>
            </label>
            <label v-if="cfSource==='custom'">自定义 CNAME 目标
              <input v-model="customCFSource" maxlength="253" inputmode="url" placeholder="bestcf.example.com" autocapitalize="off" spellcheck="false">
            </label>
            <p v-if="cfSource==='smart'">完成三网检测后才会推荐目标。<template v-if="cfTarget">已保存的目标是 {{cfTarget}}。</template></p>
            <p v-else-if="!cfSource">可以先到「CF 维护」比较候选来源。</p>
            <p v-else-if="cfDetail">{{cfDetail}}</p>
            <p>将 CF 播放域名接入 Cloudflare for SaaS，再把它的 DNS CNAME 指向所选目标。</p>
          </fieldset>
          <p v-if="conflict" id="entry-error" role="alert">{{conflict}}</p>
          <div class="credentials">
            <div class="line"><h3>Emby 账号 <span>选填</span></h3>
              <template v-if="n?.hasCredentials">
                <button type="button" class="link" @click="replace=!replace;remove=false;hideSecret()">{{ replace ? '取消替换' : '替换凭据' }}</button>
                <button type="button" class="link danger" @click="remove=!remove;replace=false;hideSecret()">{{ remove ? '撤销清除' : '清除' }}</button>
              </template>
            </div>
            <div v-if="replace" class="pair">
              <label>账号<input v-model="secret.username" autocomplete="off" placeholder="上游账号" autocapitalize="off"></label>
              <label>密码<input v-model="secret.password" type="password" autocomplete="new-password" placeholder="上游密码"></label>
            </div>
            <p v-else-if="remove" class="warning">保存后将清除已存账号和密码</p>
            <p class="warning" v-if="replace && insecure">面板使用 HTTP，请通过 HTTPS 或 SSH 隧道保存凭据。</p>
          </div>
        </fieldset>
        <p v-if="error && !conflict" role="alert">{{ error }}</p>
        <div class="actions" :class="{'has-progress':stage}">
          <div v-if="stage" class="domain-progress"><span role="status">{{stage}}</span><span>{{elapsed}} 秒</span></div>
          <button type="button" class="soft" @click="close" :disabled="busy">取消</button>
          <button :class="kind==='delete'?'destructive':'primary'" :disabled="busy || (kind!=='delete' && (!hasEntry || !!conflict))">{{ busy ? (stage?'配置中…':'处理中…') : kind==='delete' ? '确认删除' : n ? '保存修改' : '保存节点' }}</button>
        </div>
      </form>
    </div>
  </dialog>
</template>

<style scoped>
.cf-preferred{display:grid;gap:9px;min-width:0;padding:12px;margin:0;border:1px solid var(--line);border-radius:12px;background:linear-gradient(145deg,#ffffff09,#ffffff02);box-shadow:inset 0 1px #ffffff12}
.cf-preferred p{margin:0;color:var(--muted);font-size:.875rem}
.cf-preferred :deep(.panel-select){width:100%}
.cf-preferred :deep(.panel-select:focus-visible){outline:2px solid #eed5a9;outline-offset:2px}
@media (prefers-reduced-motion: reduce){.cf-preferred :deep(.panel-select){transition:none}}
.segments .cf{color:#b1d8cc}
</style>
