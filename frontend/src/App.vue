<script setup>
import {size} from './trafficUnits'
import {endpoints,playback} from './playback'
import TrafficChart from './components/TrafficChart.vue'
import BudgetPanel from './components/BudgetPanel.vue'
import {useDashboard} from './dashboard'
import {useApi} from './api'
import StorageSummary from './components/StorageSummary.vue'
import {computed, nextTick, onMounted, onUnmounted, ref, watch} from 'vue'
import NodeDialog from './components/NodeDialog.vue'
import CertificatePanel from './components/CertificatePanel.vue'
import AccessPanel from './components/AccessPanel.vue'
import SecurityPanel from './components/SecurityPanel.vue'
import UsagePanel from './components/UsagePanel.vue'
import DiagnosticsWorkspace from './components/DiagnosticsWorkspace.vue'
import Icon from './components/Icon.vue'
import CFMaintenance from './components/CFMaintenance.vue'

const nav = {overview:'总览',nodes:'节点',cf:'CF 维护',traffic:'流量',usage:'使用记录',diagnostics:'实时诊断',account:'账号管理',settings:'设置'}
const headings = {overview:'服务总览',nodes:'线路节点',cf:'CF 维护',traffic:'流量统计',usage:'使用记录',diagnostics:'实时诊断',account:'账号管理',settings:'运行设置'}
const view = ref('overview')
const auth = ref(null)
const login = ref({username:'',password:''})
const needCode=ref(false)
const account = ref({username:'',password:'',confirm:''})
const username = ref('')
const message = ref('')
const notice = ref('')
const working = ref(false)
const hostLocked = ref(false)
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
const api=useApi({needCode,reset,message})
const {schedule,refresh,saveBudget,cancelRefresh,clearDashboard,resetAttempts,nodes,refreshing,traffic,settings,health,host,last,error}=useDashboard({api,auth,view,working,flash})
const insecure = !window.isSecureContext
const enabled = computed(() => nodes.value.filter(n=>n.enabled))
const online = computed(() => enabled.value.filter(n=>n.status==='online').length)
const visible = computed(() => view.value==='overview' ? nodes.value.slice(0,5) : nodes.value)
const status = n=> !n.enabled ? 'paused' : n.status
const labels = {online:'在线',offline:'离线',checking:'检测中',paused:'已暂停'}
const periods={today:'今日流量',month:'本月流量',total:'累计流量'}
const totalsFor=node=>traffic.value.byNode?.[node.id]??{}
function nodeUsage(node,key){
  const entry=totalsFor(node)
  const incomplete=key==='month' && entry.partialMonth || key==='today' && entry.partialToday
  return size(entry[key],incomplete)
}
let toastTimer
function flash(text) {
  notice.value=text
  clearTimeout(toastTimer)
  toastTimer=setTimeout(()=>notice.value='',3000)
}
function reset() {
  clearDashboard()
  modal.value=null
  showPasswordReminder.value=false
  passwordError.value=''
  auth.value=false
  needCode.value=false
  login.value.code=''
  login.value.password=''
  account.value={username:'',password:'',confirm:''}
  view.value='overview'
  notice.value=''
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
  resetAttempts()
  flash(!n?'节点已删除':old?'已保存修改':'节点已添加')
  refresh(false,true)
}
async function toggle(n){
  working.value=true
  try{
    const result=await api('/api/nodes/'+n.id+'/toggle','POST')
    Object.assign(n,result)
    resetAttempts()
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
  cancelRefresh()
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
        <UsagePanel v-if="view==='usage'" :api="api" :nodes="nodes"/>
        <DiagnosticsWorkspace v-if="view==='diagnostics'" :api="api" :nodes="nodes"/>
        <CFMaintenance v-if="view==='cf'" :api="api" :nodes="nodes" :copy="copy" @configure="view='nodes'"/>

        <div v-if="view==='overview' && settings.certificateWarning" class="line" role="alert">
          <span>{{settings.certificateWarning}}</span>
          <button class="soft" @click="view='settings'">检查证书</button>
        </div>
        <section class="metrics" v-if="view==='overview' || view==='traffic'">
          <article class="card accent"><h2><Icon name="activity"/>今日流量</h2>
            <strong>{{size(traffic.today,traffic.partialToday)}}</strong>
          </article>
          <article class="card"><h2><Icon name="traffic"/>本月流量</h2><strong>{{size(traffic.month,traffic.partialMonth)}}</strong></article>
          <article class="card"><h2><Icon name="trend"/>累计流量</h2><strong>{{size(traffic.total)}}</strong></article>
          <article class="card"><h2><Icon name="server"/>今日请求</h2><strong>{{traffic.partialRequests?'≥ ':''}}{{ traffic.requests?.toLocaleString('zh-CN') }}</strong></article>
        </section>
        <div v-if="['overview','traffic','nodes'].includes(view) && (traffic.otherMonth>0 || traffic.partialMonth)" class="billing-note">
          <p v-if="traffic.otherMonth>0">本月流量含 {{size(traffic.otherMonth)}} 已删除节点或无法归属的历史用量。累计流量只统计现有节点。</p>
          <p v-if="traffic.partialMonth">月初部分旧记录缺少明细，标记为 ≥ 的用量仅计入可确认的流量。</p>
        </div>
        <section v-if="view==='nodes'||view==='overview'" class="card ledger" :class="{compact:view==='overview'}">
          <div v-if="view==='overview'" class="line panel-title"><h2>节点状态</h2><button class="link" @click="view='nodes'">管理节点<Icon name="arrow"/></button></div>
          <div class="row columns" v-if="visible.length" aria-hidden="true">
            <span>节点</span><span>播放入口</span><div class="usage"><span v-for="label in periods" :key="label">{{label}}</span></div><span>上游状态</span><span>操作</span>
          </div>
          <article class="row" v-for="node in visible" :key="node.id">
            <div class="identity">
              <button class="name" :title="'编辑 '+node.name" @click="open('edit',node)">{{node.name}}</button>
            </div>
            <div class="urls" v-if="endpoints(node).length">
              <div class="endpoint" v-for="item in endpoints(node)" :key="item.mode">
                <span :class="item.mode">{{ playback[item.mode] }}</span>
                <code>{{item.url}}</code>
                <button class="icon" :title="'复制'+playback[item.mode]+'地址'" :aria-label="'复制'+node.name+playback[item.mode]+'地址'" @click="copy(item.url,playback[item.mode]+'地址').then(flash)"><Icon name="copy"/></button>
              </div>
            </div>
            <button class="link urls" v-else @click="open('edit',node)">待配置入口</button>
            <div class="usage">
              <div v-for="(label,key) in periods" :key="key"><span>{{label}}</span>{{nodeUsage(node,key)}}</div>
            </div>
            <div class="state">
              <span :class="['badge',status(node)]"><i class="dot"></i>{{labels[status(node)]}}</span>
            </div>
            <div class="row-actions">
              <button class="link" :disabled="!endpoints(node).length" @click="open('client',node)">客户端配置</button>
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
        <TrafficChart v-if="view==='overview'||view==='traffic'" :traffic="traffic" :size="size" :overview="view==='overview'" @details="view='traffic'"/>
        <BudgetPanel v-if="view==='traffic'" :data="traffic.budget" :partial="traffic.partialMonth" :save="saveBudget" :refreshing="refreshing" @refresh="refresh()"/>
        <section v-if="view==='traffic' && nodes.length" class="card chart media-usage">
          <h2>入口累计流量</h2>
          <div v-for="node in nodes" :key="node.id" class="entry-totals">
            <h3>{{node.name}}</h3>
            <div v-for="mode in (node.cfUrl || totalsFor(node).cfBytes ? ['direct','cf','vps'] : ['direct','vps'])" :key="mode">
              <span :class="mode">{{playback[mode]}}</span>
              <b>{{size((totalsFor(node)[{direct:'directBytes',cf:'cfBytes',vps:'relayBytes'}[mode]] || 0)/1073741824)}}</b>
            </div>
          </div>
          <p>从 v0.21.23 起按入口统计网关发送的流量。播放器从外部地址直接下载的流量不计入。</p>
        </section>
        <section v-if="view==='traffic' && nodes.length" class="card chart media-usage">
          <h2>节点播放流量</h2>
          <div v-for="node in nodes" :key="node.id" class="line">
            <span>{{node.name}}</span><b>{{size(totalsFor(node).mediaBytes / 1073741824)}}</b>
          </div>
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
              <div><dt>记录时区</dt><dd>{{health.viewZone||'Asia/Shanghai'}}</dd></div>
            </dl>
            <StorageSummary :api="api"/>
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
