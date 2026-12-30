<script setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'

const activeView = ref('overview')
const authenticated = ref(null)
const loginBusy = ref(false)
const loginError = ref('')
const loginForm = ref({username: '', password: ''})
const account = ref({username: '', passwordSet: false})
const accountForm = ref({username: '', password: ''})
const showForm = ref(false)
const saving = ref(false)
const toast = ref('')
const nodes = ref([])
const traffic = ref({today: 0, month: 0, quota: 1500, requests: 0})
const settings = ref({publicHost: '117.72.32.123', publicPort: 58443, panelPort: 58442, proxyPort: 58443, upstream: 'wfc.vban.xyz'})
const form = ref({name: '', targetUrl: 'https://', publicPort: 58443, ingress: 'root', enabled: true})
const scrollY = ref(0)
const maskProgress = ref(0)
const storyStep = ref(0)
const maskSection = ref(null)
const storyRoot = ref(null)

const nav = [
  {id: 'overview', label: '总览', code: '01'},
  {id: 'nodes', label: '节点', code: '02'},
  {id: 'traffic', label: '流量', code: '03'},
  {id: 'account', label: '账号管理', code: '04'},
  {id: 'settings', label: '设置', code: '05'}
]
const onlineCount = computed(() => nodes.value.filter(n => n.status === 'online').length)
const quotaPercent = computed(() => Math.min(100, Math.round((traffic.value.month / traffic.value.quota) * 100)))
const viewTitle = computed(() => nav.find(n => n.id === activeView.value)?.label || '总览')
const prettyGB = v => `${Number(v || 0).toFixed(v < 10 ? 1 : 0)} GB`
const statusLabel = status => ({online: '在线', standby: '备用', checking: '检测中', offline: '已暂停'}[status] || '未知')
const sceneStyle = computed(() => ({transform: `translate3d(0, ${Math.min(scrollY.value * .08, 80).toFixed(1)}px, 0)`}))
const sceneBackStyle = computed(() => ({transform: `translate3d(0, ${Math.min(scrollY.value * .02, 24).toFixed(1)}px, 0)`}))
const maskOldStyle = computed(() => ({transform: `translate3d(0, ${(-maskProgress.value * 18).toFixed(1)}px, 0) scale(${(1 - maskProgress.value * .055).toFixed(4)})`, filter: `blur(${(maskProgress.value * 12).toFixed(1)}px) brightness(${(1 - maskProgress.value * .3).toFixed(3)})`}))
const maskNewStyle = computed(() => ({clipPath: `inset(${((1 - maskProgress.value) * 100).toFixed(2)}% 0 0 0 round ${Math.round((1 - maskProgress.value) * 32)}px ${Math.round((1 - maskProgress.value) * 32)}px 0 0)`}))

function flash(message) {
  toast.value = message
  window.clearTimeout(flash.timer)
  flash.timer = window.setTimeout(() => toast.value = '', 2600)
}
function exportBackup() {
  const payload = {exportedAt: new Date().toISOString(), settings: settings.value, nodes: nodes.value}
  const blob = new Blob([JSON.stringify(payload, null, 2)], {type: 'application/json'})
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = `relay-desk-backup-${new Date().toISOString().slice(0, 10)}.json`
  link.click()
  URL.revokeObjectURL(url)
  flash('配置备份已下载')
}
async function api(path, options = {}) {
  try {
    const res = await fetch(path, {credentials: 'same-origin', headers: {'Content-Type': 'application/json'}, ...options})
    if (res.status === 401) {
      authenticated.value = false
      return null
    }
    if (!res.ok) throw new Error(await res.text())
    return await res.json()
  } catch (error) {
    flash(error?.message || '请求失败')
    return null
  }
}
async function checkAuth() {
  const res = await fetch('/api/auth/me', {credentials: 'same-origin'})
  if (!res.ok) {
    authenticated.value = false
    return
  }
  authenticated.value = true
  await loadData()
  await loadAccount()
}
async function submitLogin() {
  loginBusy.value = true
  loginError.value = ''
  try {
    const res = await fetch('/api/login', {method: 'POST', credentials: 'same-origin', headers: {'Content-Type': 'application/json'}, body: JSON.stringify(loginForm.value)})
    if (!res.ok) throw new Error(await res.text())
    authenticated.value = true
    loginForm.value.password = ''
    await loadData()
    await loadAccount()
  } catch (error) {
    loginError.value = error?.message || '登录失败，请检查账号和密码'
  } finally {
    loginBusy.value = false
  }
}
async function logout() {
  await fetch('/api/logout', {method: 'POST', credentials: 'same-origin'})
  authenticated.value = false
  loginForm.value.password = ''
}
async function loadAccount() {
  const saved = await api('/api/account')
  if (saved) {
    account.value = saved
    accountForm.value.username = saved.username
  }
}
async function saveAccount() {
  if (!accountForm.value.username.trim() || accountForm.value.password.length < 8) {
    return flash('用户名不能为空，新密码至少 8 位')
  }
  const saved = await api('/api/account', {method: 'PUT', body: JSON.stringify(accountForm.value)})
  if (!saved) return
  flash('账号已保存，请使用新账号重新登录')
  await logout()
}
async function loadData() {
  const [n, t, s] = await Promise.all([api('/api/nodes'), api('/api/traffic'), api('/api/settings')])
  if (n && n.items) nodes.value = n.items
  else nodes.value = []
  if (t) traffic.value = t
  if (s) settings.value = {...settings.value, ...s}
}
async function saveNode() {
  if (!form.value.name.trim() || !form.value.targetUrl.startsWith('https://')) return flash('请填写名称和 HTTPS 上游地址')
  saving.value = true
  const payload = {...form.value}
  const saved = await api('/api/nodes', {method: 'POST', body: JSON.stringify(payload)})
  if (!saved?.node) {
    saving.value = false
    return
  }
  nodes.value.unshift(saved.node)
  saving.value = false
  showForm.value = false
  form.value = {name: '', targetUrl: 'https://', publicPort: 58443, ingress: 'root', enabled: true}
  flash('节点已写入 SQLite')
}
async function toggleNode(node) {
  const result = await api(`/api/nodes/${node.id}/toggle`, {method: 'POST'})
  if (!result) return
  node.status = result.status || (node.status === 'offline' ? 'online' : 'offline')
  flash(node.status === 'offline' ? '节点已暂停' : '节点已启用')
}
async function removeNode(node) {
  const result = await api(`/api/nodes/${node.id}`, {method: 'DELETE'})
  if (!result?.deleted) return
  nodes.value = nodes.value.filter(n => n.id !== node.id)
  flash('节点已删除')
}
async function saveSettings() {
  const saved = await api('/api/settings', {method: 'PUT', body: JSON.stringify(settings.value)})
  if (saved) settings.value = {...settings.value, ...saved}
  flash('设置已保存到 SQLite')
}
function measureScroll() {
  scrollY.value = window.scrollY
  const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches
  if (maskSection.value && !reduced) {
    const r = maskSection.value.getBoundingClientRect()
    maskProgress.value = Math.max(0, Math.min(1, -r.top / Math.max(1, maskSection.value.offsetHeight - window.innerHeight)))
  }
  if (storyRoot.value) {
    const steps = storyRoot.value.querySelectorAll('.story-step')
    let active = 0
    steps.forEach((step, index) => { if (step.getBoundingClientRect().top < window.innerHeight * .58) active = index })
    storyStep.value = active
  }
}
let frame = 0
function onScroll() { cancelAnimationFrame(frame); frame = requestAnimationFrame(measureScroll) }
onMounted(checkAuth)
onMounted(() => { window.addEventListener('scroll', onScroll, {passive: true}); measureScroll() })
onBeforeUnmount(() => { window.removeEventListener('scroll', onScroll); cancelAnimationFrame(frame) })
</script>

<template>
  <div v-if="authenticated === null" class="auth-loading"><div class="login-mark">EP</div><span>正在连接管理面板…</span></div>
  <div v-else-if="!authenticated" class="login-page">
    <div class="login-aura"></div>
    <form class="login-card" @submit.prevent="submitLogin">
      <div class="login-brand"><span class="login-mark">EP</span><span>Emby <b>Panel Lite</b></span></div>
      <span class="section-kicker">SECURE CONTROL PANEL</span>
      <h1>登录管理面板</h1>
      <p>管理 Emby 反代节点、播放入口和流量统计。</p>
      <label>账号<input v-model="loginForm.username" autocomplete="username" placeholder="请输入账号" autofocus></label>
      <label>密码<input v-model="loginForm.password" type="password" autocomplete="current-password" placeholder="请输入密码"></label>
      <div v-if="loginError" class="login-error">{{ loginError }}</div>
      <button class="login-submit" :disabled="loginBusy">{{ loginBusy ? '登录中…' : '登录' }} <span>↗</span></button>
    </form>
  </div>
  <div v-else class="app-shell" data-theme="dark">
    <div class="ambient-mesh" aria-hidden="true"></div>
    <header class="site-nav">
      <button class="wordmark" @click="activeView = 'overview'"><span class="wordmark-orb"><i></i><i></i><i></i></span><span>Emby <b>Panel Lite</b></span></button>
      <nav class="nav-links"><button v-for="item in nav" :key="item.id" :class="{active: activeView === item.id}" @click="activeView = item.id"><small>{{ item.code }}</small>{{ item.label }}</button></nav>
      <div class="nav-status"><span class="status-led"></span><span>SQLite 已连接</span><button class="nav-add" @click="showForm = true">添加节点 <b>+</b></button><button class="nav-logout" @click="logout">退出</button></div>
    </header>

    <main>
      <section v-if="activeView === 'overview'" class="overview-view console-view">
        <section class="console-toolbar section reveal-item">
          <div>
            <span class="section-kicker">OPERATIONS / OVERVIEW</span>
            <h1>服务总览</h1>
            <p>集中查看入口、节点健康和流量使用情况。</p>
          </div>
          <div class="toolbar-actions">
            <span class="sync-badge"><i class="status-led"></i> SQLite 已连接</span>
            <button class="ink-button" @click="showForm = true">添加节点 <span>+</span></button>
          </div>
        </section>

        <section class="console-grid section reveal-item">
          <article class="glass-card console-card health-card">
            <div class="console-card-head"><span>节点健康</span><span class="card-status"><i class="live-dot"></i>实时</span></div>
            <div class="health-number">{{ onlineCount }}<small>/ {{ nodes.length }} 在线节点</small></div>
            <div class="health-track"><i :style="{width: nodes.length ? `${Math.round(onlineCount / nodes.length * 100)}%` : '0%'}"></i></div>
            <div class="console-card-foot"><span>已启用线路</span><b>{{ onlineCount }} 条</b></div>
          </article>
          <article class="glass-card console-card">
            <div class="console-card-head"><span>本月流量</span><span class="card-code">BANDWIDTH</span></div>
            <div class="console-value">{{ prettyGB(traffic.month) }}</div>
            <div class="quota-bar"><i :style="{width: quotaPercent + '%'}"></i></div>
            <div class="console-card-foot"><span>月度配额 {{ prettyGB(traffic.quota) }}</span><b>{{ quotaPercent }}%</b></div>
          </article>
          <article class="glass-card console-card">
            <div class="console-card-head"><span>今日请求</span><span class="card-code">REQUESTS</span></div>
            <div class="console-value">{{ Number(traffic.requests || 0).toLocaleString('zh-CN') }}</div>
            <div class="metric-positive console-trend">实时记录</div>
            <div class="console-card-foot"><span>相较昨日</span><b>正常</b></div>
          </article>
          <article class="glass-card console-card">
            <div class="console-card-head"><span>公共代理</span><span class="card-status"><i class="live-dot"></i>HTTP</span></div>
            <div class="entry-value">{{ settings.publicHost }}</div>
            <div class="entry-port">端口 {{ settings.proxyPort || settings.publicPort || 58443 }}</div>
            <div class="console-card-foot"><span>代理入口</span><b>已配置</b></div>
          </article>
        </section>

        <section class="ops-grid section reveal-item">
          <article class="glass-card ops-panel">
            <div class="panel-heading"><div><span class="section-kicker">NODE STATUS</span><h2>节点状态</h2></div><button class="text-link" @click="activeView = 'nodes'">管理节点 <span>↗</span></button></div>
            <div class="node-ledger compact-ledger">
              <div class="ledger-head"><span>节点</span><span>上游地址</span><span>策略</span><span>状态</span></div>
              <div v-for="node in nodes.slice(0, 5)" :key="node.id" class="ledger-row"><span class="node-identity"><i :class="['status-dot', node.status]"></i><b>{{ node.name }}</b></span><span class="mono">{{ node.targetUrl.replace('https://','') }}</span><span><label class="mode-tag">{{ node.mode }}</label></span><span><label :class="['status-tag', node.status]">{{ statusLabel(node.status) }}</label></span></div>
              <div v-if="!nodes.length" class="empty-ledger"><span>暂无节点</span><button class="text-link" @click="showForm = true">添加第一个节点 <span>+</span></button></div>
            </div>
          </article>
          <article class="glass-card quick-panel">
            <div class="panel-heading"><div><span class="section-kicker">QUICK ACTIONS</span><h2>快捷操作</h2></div></div>
            <div class="quick-actions">
              <button @click="showForm = true"><span class="quick-index">01</span><span><b>添加播放节点</b><small>登记新的上游入口</small></span><em>↗</em></button>
              <button @click="activeView = 'traffic'"><span class="quick-index">02</span><span><b>查看流量账本</b><small>检查本月带宽使用</small></span><em>↗</em></button>
              <button @click="activeView = 'settings'"><span class="quick-index">03</span><span><b>检查运行设置</b><small>确认公网入口配置</small></span><em>↗</em></button>
            </div>
            <div class="system-summary"><span>存储</span><b>SQLite 3 / WAL</b><span>服务地址</span><b>127.0.0.1:8788</b></div>
          </article>
        </section>

        <section class="glass-card activity-panel section reveal-item">
          <div class="panel-heading"><div><span class="section-kicker">BANDWIDTH SNAPSHOT</span><h2>流量概览</h2></div><button class="text-link" @click="activeView = 'traffic'">打开完整账本 <span>↗</span></button></div>
          <div class="snapshot-layout"><div class="snapshot-chart"><i v-for="(h, i) in [28,42,35,54,47,63,52,78,60,86,70,94,78,88,66,73,48,56,40,44]" :key="i" :style="{height: h + '%'}"></i></div><div class="snapshot-meta"><div><span>今日</span><b>{{ prettyGB(traffic.today) }}</b></div><div><span>本月剩余</span><b>{{ prettyGB(traffic.quota - traffic.month) }}</b></div><div><span>数据来源</span><b>本机 SQLite</b></div></div></div>
        </section>
      </section>

      <section v-else-if="activeView === 'nodes'" class="inner-view section reveal-item"><div class="section-heading"><div><span class="section-kicker">NODE REGISTRY</span><h1>线路节点</h1><p>每个节点拥有独立的上游地址、入口模式和流量统计。</p></div><button class="ink-button" @click="showForm = true">添加节点 <span>+</span></button></div><div class="glass-card node-ledger expanded"><div class="ledger-head"><span>NODE</span><span>PUBLIC ENTRY</span><span>UPSTREAM</span><span>POLICY</span><span>TRAFFIC</span><span>STATUS</span><span>ACTION</span></div><div v-for="node in nodes" :key="node.id" class="ledger-row"><span class="node-identity"><i :class="['status-dot',node.status]"></i><b>{{ node.name }}</b></span><span class="mono">{{ node.publicUrl || 'https://' + settings.publicHost }}</span><span class="mono">{{ node.targetUrl }}</span><span><label class="mode-tag">{{ node.mode }}</label></span><span>{{ prettyGB(node.traffic) }}</span><span><label :class="['status-tag',node.status]">{{ statusLabel(node.status) }}</label></span><span class="row-actions"><button @click="toggleNode(node)">{{ node.status === 'offline' ? '启用' : '暂停' }}</button><button @click="removeNode(node)">删除</button></span></div><div v-if="!nodes.length" class="empty-ledger">暂无节点</div></div></section>

      <section v-else-if="activeView === 'traffic'" class="inner-view section reveal-item"><div class="section-heading"><div><span class="section-kicker">BANDWIDTH LEDGER</span><h1>流量账本</h1><p>反代视频会产生回源和出站流量，统计数据保存在 SQLite。</p></div></div><div class="traffic-surface"><div class="glass-card traffic-chart"><div class="chart-title"><span>累计流量</span><b>{{ prettyGB(traffic.month) }}</b></div><div class="chart"><i v-for="(h,i) in [28,42,35,54,47,63,52,78,60,86,70,94,78,88,66,73,48,56,40,44]" :key="i" :style="{height:h+'%'}"></i></div><div class="chart-axis"><span>本月 01</span><span>今天</span></div></div><div class="hero-color-card field-emerald quota-card"><span class="section-kicker">MONTHLY QUOTA</span><b>{{ quotaPercent }}%</b><p>已使用本月配额</p><div class="quota-bar"><i :style="{width:quotaPercent+'%'}"></i></div><small>{{ prettyGB(traffic.quota - traffic.month) }} remaining</small></div></div></section>

      <section v-else-if="activeView === 'account'" class="inner-view section reveal-item"><div class="section-heading"><div><span class="section-kicker">ACCOUNT MANAGEMENT</span><h1>账号管理</h1></div></div><div class="settings-surface"><article class="glass-card setting-card account-card"><span class="setting-symbol">⌑</span><span class="section-kicker">PANEL ACCOUNT</span><h3>管理账号</h3><div class="setting-line"><span>当前账号</span><b>{{ account.username || '未读取' }}</b></div><div class="setting-line"><span>密码状态</span><b>{{ account.passwordSet ? '已设置' : '未设置' }}</b></div><label>新账号<input v-model="accountForm.username" autocomplete="username"></label><label>新密码<input v-model="accountForm.password" type="password" autocomplete="new-password" placeholder="至少 8 位"></label><button class="ink-button" @click="saveAccount">保存并重新登录 <span>↗</span></button></article></div></section><section v-else class="inner-view section reveal-item"><div class="section-heading"><div><span class="section-kicker">LOCAL CONFIGURATION</span><h1>运行设置</h1></div></div><div class="settings-surface"><article class="glass-card setting-card"><span class="setting-symbol">⌁</span><span class="section-kicker">PUBLIC RELAY</span><h3>代理入口</h3><label>IP 地址<input v-model="settings.publicHost"></label><label>面板端口<input :value="settings.panelPort" type="number" readonly></label><label>影视代理端口<input :value="settings.proxyPort" type="number" readonly></label><button class="ink-button" @click="saveSettings">保存公网地址 <span>↗</span></button></article><article class="glass-card setting-card"><span class="setting-symbol">▦</span><span class="section-kicker">LOCAL STORAGE</span><h3>数据存储</h3><div class="setting-line"><span>数据库</span><b>SQLite 3 / WAL</b></div><div class="setting-line"><span>文件位置</span><code>/opt/emby-panel-lite/data/emby-panel.db</code></div><div class="setting-line"><span>节点数量</span><b>{{ nodes.length }} 条记录</b></div><button class="quiet-button" @click="exportBackup">导出配置备份</button></article></div></section>
    </main>

    <footer class="site-footer"><span>Emby Panel Lite / local-first control plane</span><span>Go · SQLite</span></footer>
    <div v-if="showForm" class="modal-backdrop" @click.self="showForm = false"><form class="glass-card modal" @submit.prevent="saveNode"><div class="modal-top"><div><span class="section-kicker">NEW NODE</span><h2>添加播放节点</h2></div><button type="button" class="close-btn" @click="showForm = false">×</button></div><p>保存后会写入 SQLite，并立即生成独立的播放代理路径。系统会在后台检测上游连通性。</p><label>节点名称<input v-model="form.name" placeholder="例如：主线路 · 洛杉矶" autofocus></label><label>上游 Emby 地址<input v-model="form.targetUrl" placeholder="https://emby.example.com"></label><div class="form-split"><label>公开端口<input v-model="form.publicPort" type="number" min="1" max="65535"></label><label>入口模式<select v-model="form.ingress"><option value="root">全量反代</option><option value="path">路径入口</option><option value="port">独立端口</option></select></label></div><div class="form-foot"><span><i class="live-dot"></i> PROXY READY</span><button class="ink-button" :disabled="saving">{{ saving ? '保存中…' : '保存节点' }} <span>↗</span></button></div></form></div>
    <div v-if="toast" class="toast">{{ toast }}</div>
  </div>
</template>

