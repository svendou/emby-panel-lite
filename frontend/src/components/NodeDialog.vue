<script setup>
import {computed, onMounted, onUnmounted, ref} from 'vue'
import Icon from './Icon.vue'

const props = defineProps(['kind','node','nodes','settings','api','copy','insecure'])
const emit = defineEmits(['close','saved'])
const dialog = ref()
const n = props.node
const form = ref({name:n?.name || '', targetUrl:n?.targetUrl || '', ingress:n?.ingress==='port' ? 'port' : 'root',
  fullProxy:n ? !!n.fullProxy : true, port:n?.ingress === 'port' ? String(n.publicPort) : ''})
const suffix = props.settings.accessMode==='managed' && props.settings.nodeSuffix
const modes = suffix ? {root:'短地址',domain:'独立子域名'} : {root:'短地址',port:'独立端口'}
const mode = ref(suffix ? (n?.nodeDomain || !n ? 'domain' : 'root') : form.value.ingress)
const label = ref(n?.nodeDomain?.split('.')[0] || '')
const prefix = computed(()=>label.value.trim().toLowerCase() || n?.shortId || '')
const domain = computed(()=> (prefix.value || '短ID')+'.'+suffix)
const conflict = computed(()=>{
  const port=Number(form.value.port)
  const others=props.nodes.filter(item=>item.id!==n?.id)
  if(mode.value==='port' && !viaDomain && form.value.port){
    if(!/^\d{1,5}$/.test(form.value.port) || port<1 || port>65535) return '请输入 1 到 65535 之间的整数'
    if(port===Number(props.settings.panelPort))return '端口 '+port+' 已用于管理面板'
    if(port===Number(props.settings.proxyPort))return '端口 '+port+' 已用于公共代理'
    const taken=others.find(item=>item.ingress==='port' && item.publicPort===port)
    if(taken)return '端口 '+port+' 已分配给「'+taken.name+'」，请更换端口'
  }
  if(mode.value==='domain'){
    if(prefix.value && !/^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(prefix.value))return '请使用英文字母、数字或中间的连字符'
    if([props.settings.publicBase,props.settings.panelURL].includes('https://'+domain.value))return '此域名已用于面板或公共代理'
    const taken=others.find(item=>item.nodeDomain===domain.value)
    if(taken)return '该域名已分配给「'+taken.name+'」'
  }
  return ''
})
const playback = [{full:true,label:'全程代理'},{full:false,label:'普通代理'}]
const preview = computed(() => (props.settings.publicBase || '') + '/' + (n?.shortId || '短ID'))
const viaDomain=props.settings.accessMode && props.settings.accessMode!=='direct'
const title = props.kind === 'client' ? '客户端配置' : props.kind === 'delete' ? '删除节点' : n ? '编辑节点' : '添加节点'
const endpoint = n ? '/api/nodes/' + n.id : '/api/nodes'
const entry = computed(() => {
  try {
    const u = new URL(n.publicUrl)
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
    if(location.protocol==='https:' && n.publicUrl.startsWith('http:'))throw Error('浏览器限制 HTTPS 页面检测 HTTP 入口，请先配置入口证书。')
    const res=await fetch(n.publicUrl+'/emby/System/Info/Public',{credentials:'omit',cache:'no-store',redirect:'error',referrerPolicy:'no-referrer',signal:AbortSignal.timeout(9000)})
    if(!res.ok)throw Error('入口返回 HTTP '+res.status)
    const info=await res.json()
    if(!info.ServerName&&!info.Id)throw Error('入口没有返回 Emby 服务信息，请检查路径和反代。')
    const addresses=[info.WanAddress,info.LocalAddress,...(info.LocalAddresses||[]),...(info.RemoteAddresses||[])].filter(Boolean)
    if(addresses.some(url=>url.replace(/\/$/,'')!==n.publicUrl))throw Error('入口可达，但服务返回了其他地址，客户端可能会绕过反代。')
    result.value='当前浏览器可达 · '+(info.ServerName||'Emby')+'。此检测不含登录和播放。'
    passed.value=true
  }catch(e){result.value=e instanceof TypeError || e.name==='TimeoutError'?'浏览器未能验证入口，请检查网络、证书、端口及跨域限制。':e.message}
  finally{checking.value=false}
}
const secret = ref({username:'',password:''})
const replace = ref(!n?.hasCredentials)
const remove = ref(false)
let timer
onMounted(() => dialog.value.showModal())
onUnmounted(() => {stopProgress();clearTimeout(timer); secret.value = {}})
function close() {
  if (!busy.value) dialog.value.close()
}
function hideSecret() {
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
    const {name,targetUrl,port} = form.value
    const ingress=viaDomain ? form.value.ingress : mode.value
    if (!name.trim()) throw Error('请填写节点名称')
    let url
    try { url = new URL(targetUrl.trim()) } catch { throw Error('请输入完整的 HTTPS 上游地址') }
    if (url.protocol !== 'https:' || url.username || url.password || url.hash || url.search)
      throw Error('上游须使用 HTTPS，地址中不能包含账号或查询参数')
    const shared = Number(props.settings.proxyPort)
    const publicPort = ingress === 'port' ? Number(port) : shared
    if (ingress === 'port') {
      if (!/^\d{1,5}$/.test(port) || publicPort < 1 || publicPort > 65535) throw Error('端口应为 1 到 65535 之间的整数')
      if ([shared,Number(props.settings.panelPort)].includes(publicPort)) throw Error('独立端口不能占用面板或公共代理端口')
    }
    const data = {name:name.trim(), targetUrl:targetUrl.trim(), ingress, publicPort, fullProxy:form.value.fullProxy, enabled:n?.enabled ?? true}
    if(suffix){
      data.useNodeDomain=mode.value==='domain'
      data.domainLabel=label.value.trim()
    }
    if (remove.value) data.credentials = {username:'',password:''}
    else if (replace.value && (secret.value.username || secret.value.password)) data.credentials = secret.value
    const changingDomain=suffix && (mode.value==='domain'?domain.value:'')!==(n?.nodeDomain || '')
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
        <div class="copy-line"><code>{{ n.publicUrl }}</code><button class="soft" @click="copyValue(n.publicUrl,'地址')"><Icon name="copy"/>复制地址</button></div>
        <dl v-if="entry">
          <div v-for="(value,key) in entry" :key="key"><dt>{{ key }}</dt><dd>{{ value }}
            <button v-if="key !== 'HTTPS' && value !== '留空'" class="icon" :aria-label="'复制'+key" @click="copyValue(value,key)"><Icon name="copy"/></button></dd></div>
        </dl>
        <p v-if="entry?.HTTPS === '关闭'" class="warning">该入口使用 HTTP，公网登录会明文传输凭据。</p>
        <div class="line"><h3>客户端入口</h3><button class="soft" :disabled="checking||!n.enabled" @click="checkEntry">{{checking?'检测中…':'检测入口'}}</button></div>
        <p role="status" :class="result?(passed?'online':'warning'):''">{{result||'从当前浏览器检查 Emby 公共接口，不发送登录凭据。'}}</p>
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
          <label>节点名称<input v-model="form.name" autofocus maxlength="100" placeholder="例如：墨云阁" required></label>
          <label>上游 Emby 地址<input type="url" v-model="form.targetUrl" placeholder="https://media.example.com:443" required autocapitalize="off" spellcheck="false"></label>
          <fieldset v-if="!viaDomain || suffix"><legend>入口地址格式</legend>
            <div class="segments">
              <label v-for="(label,key) in modes" :key="key">
                <input type="radio" v-model="mode" name="mode" :value="key">
                <span><Icon v-if="mode===key" name="check"/>{{ label }}</span>
              </label>
            </div>
          </fieldset>
          <template v-if="mode==='domain'">
            <label>子域名 <span class="optional">选填</span>
              <input v-model="label" type="text" maxlength="63" :placeholder="n?.shortId || '留空使用节点短 ID'" autocapitalize="off" spellcheck="false" :aria-invalid="!!conflict" aria-describedby="entry-help">
            </label>
            <p class="mode-hint" id="entry-help"><code>https://{{domain}}</code> · 443 · 路径留空<br>请将 {{prefix?domain:'*.'+suffix}} 的 A 记录指向 VPS。保存时自动配置 Nginx 并申请证书。</p>
          </template>
          <template v-else-if="!viaDomain && mode==='port'">
            <label>独立端口<input v-model="form.port" inputmode="numeric" type="text" maxlength="5" placeholder="例如 58444" :aria-invalid="!!conflict" aria-describedby="entry-help"></label>
            <p class="mode-hint" id="entry-help">每个节点使用不同的 TCP 端口，请在防火墙放行。客户端路径留空。</p>
          </template>
          <p v-else class="mode-hint">地址预览 <code>{{ preview }}</code>{{form.ingress==='port' && viaDomain?'（独立端口仅在恢复直连后启用）':''}}</p>
          <p v-if="conflict" role="alert">{{conflict}}</p>
          <fieldset><legend>播放方式</legend>
            <div class="segments">
              <label v-for="option in playback" :key="option.label">
                <input type="radio" v-model="form.fullProxy" name="playback" :value="option.full">
                <span><Icon v-if="form.fullProxy===option.full" name="check"/>{{option.label}}</span>
              </label>
            </div>
          </fieldset>
          <p class="mode-hint">{{form.fullProxy?'由 VPS 跟随视频跳转并转发分片，消耗 VPS 流量。':'允许播放器直连第三方视频源，部分线路可能无法播放。'}}</p>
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
            <p v-else>{{ remove ? '保存后将清除已存账号和密码' : '已加密保存，未替换时保留原凭据' }}</p>
            <p class="warning" v-if="replace && insecure">面板使用 HTTP，请通过 HTTPS 或 SSH 隧道保存凭据。</p>
          </div>
        </fieldset>
        <p v-if="error && !conflict" role="alert">{{ error }}</p>
        <div class="actions" :class="{'has-progress':stage}">
          <div v-if="stage" class="domain-progress"><span role="status">{{stage}}</span><span>{{elapsed}} 秒</span></div>
          <button type="button" class="soft" @click="close" :disabled="busy">取消</button>
          <button :class="kind==='delete'?'destructive':'primary'" :disabled="busy || (kind!=='delete' && !!conflict)">{{ busy ? (stage?'配置中…':'处理中…') : kind==='delete' ? '确认删除' : n ? '保存修改' : '保存节点' }}</button>
        </div>
      </form>
    </div>
  </dialog>
</template>
