<script setup>
import RoutingPanel from "./components/RoutingPanel.vue"
import {computed, nextTick, onMounted, onUnmounted, ref, watch} from 'vue'
import NodeDialog from './components/NodeDialog.vue'
import CertificatePanel from './components/CertificatePanel.vue'
import AccessPanel from './components/AccessPanel.vue'
import SecurityPanel from './components/SecurityPanel.vue'
import PlaybackDiagnostics from './components/PlaybackDiagnostics.vue'
import Icon from './components/Icon.vue'

const nav = {overview:'总览',nodes:'节点',traffic:'流量',diagnostics:'诊断',account:'账号管理',settings:'设置'}
const headings = {overview:'服务总览',nodes:'线路节点',traffic:'流量统计',diagnostics:'播放诊断',account:'账号管理',settings:'运行设置'}
const view = ref('overview')
const auth = ref(null)
const login = ref({username:'',password:''})
const needCode=ref(false)
const account = ref({username:'',password:'',confirm:''})
const username = ref('')
const message = ref('')
const notice = ref('')
const working = ref(false)
const refreshing = ref(false)
const error = ref('')
const nodes = ref([])
const traffic = ref({})
const settings = ref({})
const health = ref({})
const host = ref('')
const hostLocked = ref(false)
const last = ref('')
const modal = ref(null)
const passwordDialog = ref(null)
const showPasswordReminder = ref(false)
const passwordError = ref('')
function clearPasswordForm(){
  showPasswordReminder.value=false
  passwordError.value=''
  account.value={username:username.value,password:'',confirm:''}
}
function accountError(text){
  if(passwordDialog.value?.open)passwordError.value=text
  else flash(text)
}
const insecure = !window.isSecureContext
const enabled = computed(() => nodes.value.filter(n=>n.enabled))
const online = computed(() => enabled.value.filter(n=>n.status==='online').length)
const visible = computed(() => view.value==='overview' ? nodes.value.slice(0,5) : nodes.value)
const maxDay = computed(() => Math.max(0,...(traffic.value.daily || []).map(day=>day.gb)))
const percent = computed(()=> traffic.value.quota ? Math.round(traffic.value.month/traffic.value.quota*100) : 0)
const status = n=> !n.enabled ? 'paused' : n.status
const labels = {online:'在线',offline:'离线',checking:'检测中',paused:'已暂停'}
function size(gb){
  if (gb == null) return '—'
  if (!gb) return '0 GB'
  if (gb < 1/1024) return Math.max(1,Math.round(gb*1024*1024))+' KB'
  if (gb < 1) return (gb*1024).toFixed(1)+' MB'
  return gb.toLocaleString('zh-CN',{maximumFractionDigits:2})+' GB'
}
let toastTimer, pollTimer, generation=0, attempts=0
function flash(text) {
  notice.value=text
  clearTimeout(toastTimer)
  toastTimer=setTimeout(()=>notice.value='',3000)
}
function reset() {
  generation++
  clearTimeout(pollTimer)
  modal.value=null
  showPasswordReminder.value=false
  passwordError.value=''
  auth.value=false
  needCode.value=false
  login.value.code=''
  login.value.password=''
  account.value={username:'',password:'',confirm:''}
  nodes.value=[]
  settings.value={}
  traffic.value={}
  health.value={}
  last.value=''
  view.value='overview'
  error.value=notice.value=''
}
async function api(path,method='GET',body,headers={}) {
  const controller = new AbortController()
  const nodeWrite = /^\/api\/nodes(?:\/\d+)?$/.test(path) && method!=='GET'
  const timer=setTimeout(()=>controller.abort(),nodeWrite?780000:path.endsWith('refresh')||path==='/api/access'?90000:15000)
  try {
    const res=await fetch(path,{method,cache:'no-store',credentials:'same-origin',signal:controller.signal,
      headers:{'Content-Type':'application/json',...headers},body:JSON.stringify(body)})
    if(res.status===426 && location.protocol==='http:'){
      location.replace('https://'+location.host+'/')
      throw Error('HTTPS 已启用，正在切换…')
    }
    if(res.status===428 && path==='/api/login')needCode.value=true
    if (res.status===401) {
      if (path==='/api/login') throw Error('账号或密码错误')
      reset()
      message.value=path==='/api/auth/me'?'':'登录已过期，请重新登录'
      throw Error(message.value)
    }
    if (!res.ok) throw Error((await res.text()).trim() || '请求失败')
    return await res.json()
  } catch(e) {
    if (e.name==='AbortError') throw Error('请求超时，请稍后重试')
    if (e instanceof TypeError) throw Error('无法连接面板，请检查网络')
    throw e
  } finally { clearTimeout(timer) }
}
function schedule(){
  clearTimeout(pollTimer)
  if (!auth.value || !['overview','nodes','traffic'].includes(view.value)) return
  const pending=nodes.value.some(n=>n.enabled && n.status==='checking')
  const fast=pending && attempts<9
  if (!pending) attempts=0
  pollTimer=setTimeout(()=>{
    if (document.hidden || working.value || refreshing.value) return schedule()
    if (fast) attempts++
    refresh(false)
  },fast?1500:60000)
}
async function refresh(probe=false,initial=false){
  if (refreshing.value && !initial) return
  const token=++generation
  refreshing.value=true
  clearTimeout(pollTimer)
  try{
    const [list,t,s,h]=await Promise.all([api(probe?'/api/nodes/refresh':'/api/nodes',probe?'POST':'GET'),
      api('/api/traffic'),api('/api/settings'),api('/api/health')])
    if (token!==generation) return
    nodes.value=list.items
    traffic.value=t
    settings.value=s
    health.value=h
    if (initial || view.value!=='settings') host.value=s.publicHost
    last.value=new Date().toLocaleTimeString('zh-CN',{hour12:false})
    error.value=''
    if (probe) flash('节点状态已刷新')
  } catch(e) { if(token===generation) error.value=e.message }
  finally {
    if(token===generation){ refreshing.value=false; schedule() }
  }
}
async function enter(user) {
  needCode.value=false
  login.value.code=''
  username.value=account.value.username=user
  login.value.password=''
  await refresh(false,true)
  if (message.value) return
  auth.value=true
  if(location.hash==='#confirm-access')view.value='settings'
  schedule()
}
async function signIn() {
  message.value=''
  working.value=true
  try {
    const result=await api('/api/login','POST',login.value)
    await enter(result.username)
    if(auth.value && result.promptPasswordChange){
      working.value=false
      showPasswordReminder.value=true
      await nextTick()
      passwordDialog.value?.showModal()
    }
  }
  catch(e){ message.value=e.message }
  finally{working.value=false}
}
async function logout(){
  try { await api('/api/logout','POST'); reset() } catch(e){ flash(e.message) }
}
async function saveAccount(){
  const a=account.value
  passwordError.value=''
  if (!a.username.trim() || [...a.password].length<8) return accountError('请输入账号和至少 8 位的新密码')
  if (a.password!==a.confirm) return accountError('两次输入的密码不一致')
  working.value=true
  try {
    const saved=await api('/api/account','PUT',{username:a.username,password:a.password})
    login.value.username=saved.username
    reset()
    message.value='已保存，请使用新密码登录'
  }catch(e){ accountError(e.message) }
  finally{working.value=false}
}
async function saveHost() {
  const value=host.value.trim()
  if (!/^[a-z0-9.-]+$/i.test(value)) return flash('请填写 IPv4 地址或域名，不带协议和端口')
  working.value=true
  try {
    await api('/api/settings','PUT',{publicHost:value})
    await refresh(false,true)
    if(!error.value) flash('公网地址已更新')
  }catch(e){flash(e.message)}
  finally{working.value=false}
}
function backup(){
  const blob=new Blob([JSON.stringify({exportedAt:new Date(),settings:settings.value,nodes:nodes.value},null,2)],{type:'application/json'})
  const a=document.createElement('a')
  a.href=URL.createObjectURL(blob)
  a.download='emby-panel-lite-'+new Date().toISOString().slice(0,10)+'.json'
  a.click()
  setTimeout(()=>URL.revokeObjectURL(a.href),1000)
}
async function copy(value,label='地址'){
  try {
    await navigator.clipboard.writeText(value)
  }catch{
    const input=document.createElement('textarea')
    const original=document.activeElement
    input.value=value
    input.style.cssText='position:fixed;top:0;left:0;opacity:0'
    ;(document.querySelector('dialog[open]') || document.body).append(input)
    input.select()
    try { if (!document.execCommand('copy')) throw Error() }
    catch {return '复制失败，请长按或选中文字复制'}
    finally { input.remove();original?.focus({preventScroll:true}) }
  }
  return label+'已复制'
}
function open(kind,node=null){modal.value={kind,node}}
function saved(n){
  const old=modal.value.node
  modal.value=null
  if(old) nodes.value=nodes.value.filter(item=>item.id!==old.id)
  if(n) nodes.value=[n,...nodes.value].sort((a,b)=>b.id-a.id)
  attempts=0
  flash(!n?'节点已删除':old?'已保存修改':'节点已添加')
  refresh(false,true)
}
async function toggle(n){
  working.value=true
  try{
    const result=await api('/api/nodes/'+n.id+'/toggle','POST')
    Object.assign(n,result)
    attempts=0
    flash(result.enabled?'已启用，正在检测':'节点已暂停')
    await refresh(false,true)
  }catch(e){flash(e.message)}
  finally{working.value=false}
}
watch(view,()=>{
  window.scrollTo(0,0)
  account.value={username:username.value,password:'',confirm:''}
  host.value=settings.value.publicHost
  schedule()
})
function resume(){if(!document.hidden && auth.value && !modal.value && !working.value && ['nodes','overview','traffic'].includes(view.value)) refresh()}
onMounted(async()=>{
  document.addEventListener('visibilitychange',resume)
  try{await enter((await api('/api/auth/me')).username)}
  catch(e){auth.value=false;message.value=e.message}
})
onUnmounted(()=>{
  clearTimeout(toastTimer)
  clearTimeout(pollTimer)
  document.removeEventListener('visibilitychange',resume)
})
</script>

<template>
  <div class="ambient-mesh" aria-hidden="true"></div>
  <main v-if="auth===null" class="center loading" role="status">正在连接管理面板…</main>
  <main v-else-if="!auth" class="center">
    <form class="card login reveal-item" @submit.prevent="signIn">
      <div class="brand"><i class="mark" aria-hidden="true"><i></i><i></i><i></i></i>Emby Panel Lite</div>
      <h1>登录管理面板</h1>
      <label>账号<input v-model="login.username" autocomplete="username" required autofocus placeholder="输入管理账号"></label>
      <label>密码<input v-model="login.password" type="password" autocomplete="current-password" required placeholder="输入管理密码"></label>
      <label v-if="needCode">验证器动态码<input v-model="login.code" autocomplete="one-time-code" inputmode="numeric" maxlength="6" required placeholder="输入 6 位动态码"></label>
      <p v-if="message" :role="message.startsWith('已保存')?'status':'alert'">{{ message }}</p>
      <button class="primary" :disabled="working">{{ working?'登录中…':'登录' }}<Icon name="arrow"/></button>
    </form>
  </main>
  <template v-else>
    <header class="site-nav">
      <button class="brand" @click="view='overview'"><i class="mark" aria-hidden="true"><i></i><i></i><i></i></i>Emby Panel Lite</button>
      <nav aria-label="主导航">
        <button v-for="(title,key) in nav" :key="key" :aria-current="view===key?'page':null" @click="view=key">{{title}}</button>
      </nav>
      <div class="session">
        <span class="connection"><i :class="['dot',error?'offline':'online']"></i>{{ error?'同步失败':health.version }}</span>
        <button aria-label="退出登录" title="退出登录" @click="logout"><Icon name="exit"/>退出</button>
      </div>
    </header>
    <main :key="view" class="workspace reveal-item">
      <div class="page-head">
        <div>
          <h1>{{ headings[view] }}</h1>
          <div v-if="['nodes','overview','traffic'].includes(view)" class="meta">
            <template v-if="view!=='traffic'">{{ nodes.length }} 个节点 <span>·</span> {{ online }} 个在线 <span>·</span></template>
            <span role="status">{{ refreshing?'刷新中…':last?'更新于 '+last:'尚未同步' }}</span>
          </div>
        </div>
        <div v-if="['nodes','overview','traffic'].includes(view)" class="tools">
          <button class="soft" :disabled="refreshing||working" @click="refresh(view!=='traffic' && enabled.length>0)">
            <Icon name="refresh" :class="{spin:refreshing}"/>{{ view==='traffic'?'刷新流量':'刷新状态' }}
          </button>
          <button class="primary" v-if="view!=='traffic'" :disabled="!settings.proxyPort" @click="open('edit')"><Icon name="add"/>添加节点</button>
        </div>
      </div>
      <div v-if="error" role="alert" class="line">{{error}}<button class="soft" @click="refresh(false,true)">重新加载</button></div>
      <template v-if="last">
        <RoutingPanel v-if="view==='diagnostics'" :api="api" :nodes="nodes"/>
        <PlaybackDiagnostics v-if="view==='diagnostics'" :api="api" :nodes="nodes" />
        <div v-if="view==='overview' && settings.certificateWarning" class="line" role="alert">
          <span>{{settings.certificateWarning}}</span>
          <button class="soft" @click="view='settings'">检查证书</button>
        </div>
        <section class="metrics" v-if="view==='overview' || view==='traffic'">
          <article class="card accent"><h2><Icon name="activity"/>{{ view==='overview'?'在线节点':'今日流量' }}</h2>
            <strong v-if="view==='overview'">{{ online }} <span>/ {{ enabled.length }} 已启用</span></strong>
            <strong v-else>{{size(traffic.today)}}</strong>
          </article>
          <article class="card"><h2><Icon name="traffic"/>本月流量</h2><strong>{{ size(traffic.month) }}</strong></article>
          <article class="card"><h2><Icon name="server"/>今日请求</h2><strong>{{ traffic.requests?.toLocaleString('zh-CN') }}</strong></article>
        </section>
        <section v-if="view==='nodes'||view==='overview'" class="card ledger" :class="{compact:view==='overview'}">
          <div v-if="view==='overview'" class="line panel-title"><h2>节点状态</h2><button class="link" @click="view='nodes'">管理节点<Icon name="arrow"/></button></div>
          <div class="row columns" v-if="visible.length" aria-hidden="true">
            <span>节点 / 播放方式</span><span>客户端地址 / 上游</span><span>累计流量</span><span>上游状态</span><span>操作</span>
          </div>
          <article class="row" v-for="node in visible" :key="node.id">
            <div class="identity">
              <button class="name" :title="'编辑 '+node.name" @click="open('edit',node)">{{node.name}}</button>
              <span>{{({smart:'智能分流',suggest:'仅建议',vps:'全程代理',direct:'普通代理'})[node.strategy]}}</span>
            </div>
            <div class="urls" v-if="node.publicUrl">
              <div class="copy-line">
                <code>{{node.publicUrl}}</code>
                <button class="icon" title="复制地址" :aria-label="'复制地址 '+node.name" @click="copy(node.publicUrl).then(flash)"><Icon name="copy"/></button>
              </div>
              <span>上游 <code>{{ node.targetUrl }}</code></span>
            </div>
            <button class="link" v-else @click="open('edit',node)">待配置入口</button>
            <div class="usage"><span>累计流量</span>{{size(node.traffic)}}</div>
            <div class="state">
              <span :class="['badge',status(node)]"><i class="dot"></i>{{labels[status(node)]}}</span>
              <span v-if="status(node)==='online'">{{node.latency}} ms</span>
            </div>
            <div class="row-actions">
              <button class="link" :disabled="!node.publicUrl" @click="open('client',node)">客户端配置</button>
              <button @click="open('edit',node)">编辑</button>
              <template v-if="view==='nodes'">
                <button :disabled="working" @click="toggle(node)">{{node.enabled?'暂停':'启用'}}</button>
                <button class="danger" :disabled="working" @click="open('delete',node)">删除</button>
              </template>
            </div>
          </article>
          <div v-if="!visible.length" class="empty">
            <Icon name="server"/><h2>暂无节点</h2><button class="link" @click="open('edit')">添加第一个节点 <Icon name="add"/></button>
          </div>
        </section>
        <section v-if="view==='overview'||view==='traffic'" class="card chart">
          <div class="line"><h2>近七日流量</h2><button class="link" v-if="view==='overview'" @click="view='traffic'">流量详情<Icon name="arrow"/></button><span v-else>UTC</span></div>
          <div v-if="traffic.daily?.length" class="plot">
            <div v-for="day in traffic.daily" :key="day.date">
              <span>{{ size(day.gb) }}</span>
              <div class="track"><i :style="{height:maxDay?day.gb/maxDay*100+'%':'0'}"></i></div>
              <span>{{day.date.slice(5).replace('-','/')}}</span>
            </div>
          </div>
          <p v-else>暂无流量记录</p>
          <div class="line quota" v-if="view==='traffic'"><span>月度参考额度 {{ size(traffic.quota) }}</span><b>已使用 {{percent}}%</b></div>
        </section>
        <section v-if="view==='traffic' && nodes.length" class="card chart media-usage">
          <h2>节点播放流量</h2>
          <div v-for="node in nodes" :key="node.id" class="line">
            <span>{{node.name}}</span><b>{{size(node.mediaBytes / 1073741824)}}</b>
          </div>
          <p>自升级后累计，包含经 VPS 转发的视频、音频、字幕和播放列表，已计入总流量。请求结束后更新。</p>
        </section>
        <section v-if="view==='account'" class="settings">
        <form class="card profile" @submit.prevent="saveAccount">
          <h2><Icon name="user"/>当前账号 · {{ username }}</h2>
          <label>管理账号<input v-model="account.username" autocomplete="username" required></label>
          <div class="pair">
            <label>新密码<input v-model="account.password" type="password" autocomplete="new-password" placeholder="至少 8 位" required></label>
            <label>确认新密码<input v-model="account.confirm" type="password" autocomplete="new-password" placeholder="再输入一次" required></label>
          </div>
          <button class="primary" :disabled="working">保存并重新登录</button>
        </form>
        <SecurityPanel :api="api"/>
        </section>
        <section v-if="view==='settings'" class="settings network">
          <AccessPanel :settings="settings" :api="api">
          <form class="card profile" @submit.prevent="saveHost">
            <h2><Icon name="link"/>代理入口</h2>
            <label>公网 IP 或域名<input v-model="host" :readonly="hostLocked" required placeholder="填写主机，不含协议和端口"></label>
            <dl><div><dt>面板端口</dt><dd>{{settings.panelPort}}</dd></div><div><dt>网关端口</dt><dd>{{settings.proxyPort}}</dd></div>
              </dl>
            <p v-if="hostLocked">更换公网地址前，请先停用自动 HTTPS。</p>
            <button v-else class="primary" :disabled="working">保存公网地址</button>
          </form>
          <CertificatePanel :key="settings.publicHost" :api="api" :host="host" @lock="hostLocked=$event" @changed="refresh(false,true)" />
          </AccessPanel>
          <article class="card profile storage">
            <h2><Icon name="database"/>数据存储</h2>
            <dl>
              <div><dt>数据库</dt><dd>SQLite</dd></div>
              <div><dt>面板版本</dt><dd>{{health.version}}</dd></div>
              <div><dt>节点数量</dt><dd>{{nodes.length}}</dd></div>
            </dl>
            <RoutingPanel storage :api="api"/>
            <p>导出节点和面板设置为 JSON，不含账号密码。完整迁移请使用脚本备份数据库，并单独保存凭据密钥。</p>
            <button class="soft" @click="backup"><Icon name="download"/>导出配置</button>
          </article>
        </section>
      </template>
    </main>
    <dialog v-if="showPasswordReminder" ref="passwordDialog" aria-labelledby="password-title" aria-describedby="password-notice"
            @close="clearPasswordForm" @cancel="working && $event.preventDefault()">
      <div class="dialog-inner">
        <h2 id="password-title">请修改默认密码</h2>
        <p class="warning" id="password-notice">当前密码公开，其他人可能登录你的面板。选择稍后再说，下次登录时会再次提醒。</p>
        <form @submit.prevent="saveAccount" novalidate>
          <label>管理账号<input v-model="account.username" autocomplete="username" required :disabled="working"></label>
          <label>新密码<input v-model="account.password" type="password" autocomplete="new-password" placeholder="至少 8 位" required :disabled="working" autofocus></label>
          <label>确认新密码<input v-model="account.confirm" type="password" autocomplete="new-password" placeholder="再次输入新密码" required :disabled="working"></label>
          <p v-if="passwordError" role="alert">{{passwordError}}</p>
          <div class="actions">
            <button type="button" class="soft" :disabled="working" @click="passwordDialog.close()">稍后再说</button>
            <button class="primary" :disabled="working">{{ working ? '保存中…' : '保存并重新登录' }}</button>
          </div>
        </form>
      </div>
    </dialog>
    <NodeDialog v-if="modal" v-bind="modal" :nodes="nodes" :settings="settings" :api="api" :copy="copy" :insecure="insecure" @close="modal=null" @saved="saved"/>
    <div v-if="notice" class="toast" role="status">{{notice}}</div>
  </template>
</template>
