<script setup>
import {computed,onMounted,onUnmounted,ref} from 'vue'
import Icon from './Icon.vue'
const props=defineProps(['api','settings'])
const modes={direct:'IP 直连',managed:'域名托管',custom:'自定义反代'}
const state=ref({}),mode=ref(props.settings.accessMode || 'direct')
const panel=ref(''),media=ref(''),agree=ref(false),install=ref(false),pending=ref(false),error=ref(''),restore=ref(false)
const busy=computed(()=>state.value.busy||pending.value)
const active=computed(()=>state.value.active)
const trial=computed(()=>state.value.pending)
const managed=computed(()=>mode.value==='managed')
const fmt=d=>new Date(d).toLocaleString('zh-CN',{hour12:false})
let timer,closed=false
function clear(){error.value='';state.value.message='';state.value.error='';agree.value=false;install.value=false}
async function update(action=''){
  if(pending.value || closed)return
  clearTimeout(timer)
  error.value=''
  pending.value=true
  try{
    const data=action?await props.api('/api/access','POST',{mode:mode.value,panel:panel.value,media:media.value,action,install:install.value,agree:action==='direct'?restore.value:agree.value},{'X-Panel-Action':'access'}):await props.api('/api/access')
    if(closed)return
    state.value=data
    const target=data.active||data.pending
    if(target){
      mode.value=target.mode
      panel.value=target.panel
      media.value=target.media
    }
    if(action==='confirm'||action==='direct'){
      if(action==='direct'&&!data.tunnel){
        location.replace(data.directPanel)
      }else location.replace(location.origin+'/')
      return
    }
    if(action==='cancel'){
      if(data.tunnel || location.hostname!==panel.value.split(':')[0])clear()
      else location.replace(data.directPanel)
    }
  }catch(e){error.value=e.message}
  finally{
    pending.value=false
    if(!closed && (state.value.busy||state.value.pending)) timer=setTimeout(()=>update(),state.value.busy?2200:12000)
  }
}
onMounted(()=>update())
onUnmounted(()=>{closed=true;clearTimeout(timer)})
</script>

<template>
  <article class="card profile access" :class="{connected: active || trial}" aria-label="访问配置">
    <div class="line">
      <h2><Icon name="server"/>访问配置</h2>
      <span class="badge" :class="trial||busy?'checking':'online'"><i class="dot"></i>{{ state.busy?'检查中':trial?'待确认':modes[active?.mode||settings.accessMode||'direct']+' · 当前' }}</span>
    </div>
    <template v-if="!active && !trial && settings.accessMode==='direct'">
      <fieldset :disabled="busy"><legend class="sr-only">选择访问方式</legend>
        <div class="segments"><label v-for="(name,key) in modes" :key="key">
          <input type="radio" v-model="mode" :value="key" name="access" @change="clear">
          <span>{{name}}</span>
        </label></div>
      </fieldset>
      <p v-if="mode==='direct' && state.localOnly" class="warning">当前为本机恢复模式，公网端口未开放。请选择域名模式重试，或通过脚本恢复 IP 直连。</p>
      <p v-else-if="mode==='direct'">使用 VPS 地址和独立端口直连。没有域名时，可在下方配置 IP 证书。</p>
      <template v-else>
        <p v-if="managed">给两个域名添加指向 <b>{{settings.publicHost}}</b> 的 A 记录，使用仅 DNS 模式。保持 TCP 80 和 443 可达。托管助手会检查现有站点，优先复用匹配证书。</p>
        <p v-else>先在本机反代配置两个 HTTPS 站点，保留原始 Host（含非标准端口），设置 X-Forwarded-Proto 为 https，覆盖 X-Real-IP 为客户端 IP。证书和续期由你的反代管理。</p>
        <div class="pair">
          <label>面板域名<input v-model.trim="panel" :disabled="busy" placeholder="panel.example.com" autocapitalize="off" spellcheck="false" @input="clear">
            <small>转发至 http://127.0.0.1:{{settings.panelPort}}</small></label>
          <label>影视域名<input v-model.trim="media" :disabled="busy" placeholder="emby.example.com" autocapitalize="off" spellcheck="false" @input="clear">
            <small>转发至 http://127.0.0.1:{{settings.proxyPort}}</small></label>
        </div>
        <p v-if="managed && state.helper===false" class="warning">未连接托管助手，请用新版安装脚本更新服务。自定义反代无需助手。</p>
        <label v-if="managed" class="choice"><input type="checkbox" v-model="install" :disabled="busy">允许在缺少依赖时通过系统软件源安装 Nginx 和 Certbot</label>
        <label class="choice"><input type="checkbox" v-model="agree" :disabled="busy"><span>我管理这两个域名，<template v-if="managed">同意 <a href="https://letsencrypt.org/repository/" target="_blank" rel="noopener noreferrer">Let's Encrypt 条款</a> 并授权配置本机 Nginx，</template>确认切换后仅监听本机，原独立端口节点改用共享短地址。</span></label>
        <div class="tools">
          <button class="soft" :disabled="busy||!panel||!media" @click="update('check')">检查环境</button>
          <button class="primary" :disabled="busy||!panel||!media||!agree||(managed&&!state.helper)" @click="update('prepare')">{{managed?'配置并验证':'验证反代'}}</button>
        </div>
      </template>
    </template>
    <template v-if="active || trial">
      <dl>
        <div><dt>面板入口</dt><dd>https://{{panel}}</dd></div>
        <div><dt>影视入口</dt><dd>https://{{media}}</dd></div>
        <div v-if="state.expires"><dt>面板与影视证书最早到期</dt><dd>{{fmt(state.expires)}}</dd></div>
        <div v-if="active"><dt>证书续期</dt><dd>{{managed?(state.managedCert?'Certbot · 每天检查两次':'复用证书 · 原任务续期'):'由外部反代负责'}}</dd></div>
        <div v-if="active && managed"><dt>最近检查</dt><dd :class="{offline:state.renewal?.failed}">{{state.renewal?fmt(state.renewal.time)+(state.renewal.failed?' · 失败，1 小时后重试':' · 正常'):'等待首次定时检查'}}</dd></div>
        <div v-if="trial"><dt>确认期限</dt><dd>{{fmt(state.deadline)}}</dd></div>
      </dl>
    </template>
    <p v-if="state.message && !state.error" role="status">{{state.message}}</p>
    <div v-if="error||state.error" role="alert">{{error||state.error}} <button class="link" :disabled="pending" @click="update()">刷新</button></div>
    <template v-if="trial && state.ready">
      <p>旧入口仍可使用。请在新域名下进入「设置」确认，超时自动取消。切换成功后请重新登录并更新播放器地址。</p>
      <div class="tools">
        <button v-if="state.here" class="primary" :disabled="busy" @click="update('confirm')">确认切换至本机监听</button>
        <a v-else :href="'https://'+trial.panel+'/#confirm-access'" target="_blank" rel="noopener noreferrer" class="open">打开新面板 <Icon name="arrow"/></a>
        <button class="soft" :disabled="busy" @click="update('cancel')">取消切换</button>
      </div>
    </template>
    <template v-if="active">
      <p>后台仅监听 127.0.0.1，端口 {{settings.panelPort}} 和 {{settings.proxyPort}} 无需对公网开放。请保留 SSH 恢复通道。</p>
      <p v-if="restore" class="warning">恢复后将重新监听原面板、影视和已启用的独立端口。{{managed?'将移除本项目托管的 Nginx 站点，并清除节点的子域名绑定。':''}}请确认防火墙和访问协议，尤其是 HTTP 明文风险。原面板地址为 {{state.directPanel}}。</p>
      <div class="tools" style="margin-top:auto">
        <button class="soft" @click="update()" :disabled="pending"><Icon name="refresh" :class="{spin:pending}"/>刷新</button>
        <button v-if="!restore" class="danger" @click="restore=true">恢复直连</button>
        <template v-else><button class="soft" @click="restore=false">取消</button><button class="destructive" :disabled="busy" @click="update('direct')">确认恢复</button></template>
      </div>
    </template>
  </article>
  <slot v-if="mode==='direct' && !trial && !active && settings.accessMode==='direct'"/>
</template>

<style scoped>
.access{grid-column:1/-1;width:100%;gap:16px}
.access .tools,.access .line{flex-wrap:wrap}
.access p,.choice{font-size:14px;line-height:1.7}
.access small{display:block;margin-top:7px;color:var(--muted);font-size:13px}
.access a{color:var(--gold);text-decoration:underline;text-underline-offset:3px}
.access .open{display:inline-flex;align-items:center;gap:8px;font-size:15px;min-height:44px}
.choice{display:flex;align-items:flex-start;gap:10px}
.choice input[type=checkbox]{width:18px;height:18px;flex:none;margin:3px 0 0;accent-color:var(--gold)}
.sr-only{position:absolute;clip-path:inset(50%);width:1px;height:1px}
.access button:disabled{cursor:not-allowed}
@media(max-width:480px){.segments span{font-size:13px}.segments{gap:1px;padding:2px}.access h2{font-size:17px}}
</style>
