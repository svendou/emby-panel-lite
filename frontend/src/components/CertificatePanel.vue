<script setup>
import {computed,onMounted,onUnmounted,ref} from 'vue'
import Icon from './Icon.vue'

const props=defineProps(['api','host'])
const emit=defineEmits(['lock','changed'])
const cert=ref(null)
const error=ref('')
const confirm=ref('')
const agree=ref(false)
const pending=ref(false)
const now=ref(Date.now())
let timer,clock,closed=false
const remaining=computed(()=>Math.max(0,Math.ceil((Date.parse(cert.value?.retryAt)-now.value)/1000)))
const due=computed(()=>cert.value?.renewAt && Date.parse(cert.value.renewAt)<=now.value)
const unchanged=computed(()=>props.host===cert.value?.host)
const expiring=computed(()=>cert.value?.expires && Date.parse(cert.value.expires)-now.value<=86400000)
const state=computed(()=>{
  const c=cert.value
  if (!c) return '读取中'
  if (c.busy) return c.enabled?'正在续期':'正在申请'
  if (c.expired) return '已过期'
  if (c.shared && c.error) return '加载失败'
  if (c.enabled && expiring.value) return '即将到期'
  if (c.manual) return '外部证书'
  if (c.available) return '可复用'
  if (c.error) return c.enabled?'续期失败':'申请失败'
  return c.enabled?'已启用':'未启用'
})
const date=value=>new Date(value).toLocaleString('zh-CN',{hour12:false})
async function update(action=''){
  if (pending.value||closed) return
  clearTimeout(timer)
  error.value=''
  pending.value=true
  try{
    const old=cert.value
    const c=action ? await props.api('/api/certificate','POST',
      {action,host:old.host,agree:agree.value},{'X-Panel-Action':'certificate'}) : await props.api('/api/certificate')
    if (closed) return
    cert.value=c
    confirm.value=''
    agree.value=false
    emit('lock',c.busy || (c.enabled && !c.manual))
    if (action==='disable'){
      if (location.protocol==='https:') {
        location.replace('http://'+location.host+'/')
        return
      }
      location.reload()
      return
    }
    if (old && old.enabled!==c.enabled) {
      location.reload()
      return
    }
    if (action==='reload') emit('changed')
  }catch(e){error.value=e.message}
  finally{
    pending.value=false
    if (!closed && cert.value?.busy) timer=setTimeout(()=>update(),2000)
  }
}
onMounted(()=>{
  update()
  clock=setInterval(()=>{now.value=Date.now()},1000)
})
onUnmounted(()=>{closed=true;clearTimeout(timer);clearInterval(clock)})
</script>

<template>
  <article class="card profile certificate" aria-label="HTTPS 证书">
    <div class="line">
      <h2><Icon name="lock"/>HTTPS 证书</h2>
      <span role="status" :class="['badge',cert?.expired||cert?.error?'offline':cert?.busy||expiring?'checking':cert?.enabled||cert?.available?'online':'paused']">
        <i class="dot"></i>{{state}}
      </span>
    </div>
    <template v-if="cert">
      <dl>
        <div><dt>公网地址</dt><dd>{{cert.host || '未设置'}}</dd></div>
        <div v-if="cert.issuer"><dt>签发机构</dt><dd>{{cert.issuer}}</dd></div>
        <div v-if="cert.shared || cert.available"><dt>续期管理</dt><dd>Certbot</dd></div>
        <div v-if="cert.expires"><dt>到期时间</dt><dd>{{date(cert.expires)}}</dd></div>
        <div v-if="cert.renewAt"><dt>自动续期</dt><dd>到期前 72 小时</dd></div>
        <div v-if="cert.enabled && cert.retryAt"><dt>下次重试</dt><dd>{{date(cert.retryAt)}}</dd></div>
      </dl>
      <p v-if="cert.manual">证书由服务器配置文件提供，请在服务器上管理续期。</p>
      <p v-else-if="!cert.enabled && !cert.busy && (!unchanged || !cert.eligible)">请先在「代理入口」保存这台服务器的公网 IPv4 地址。</p>
      <template v-else>
        <p v-if="cert.busy">正在验证 {{cert.host}}。可离开此页，签发后会自动启用 HTTPS。</p>
        <p v-else-if="cert.shared">Certbot 负责续期，面板每 5 分钟自动加载证书。请保留原有验证配置和续期任务。</p>
        <p v-else-if="cert.available">已检测到匹配的 Certbot 证书。复用后面板和影视端口保持不变，请重新登录并复制新的 HTTPS 地址。</p>
        <p v-else-if="!cert.enabled">通过 Let's Encrypt 申请 IP 证书。签发和续期需要公网 TCP 80 可达且未被占用。启用后需重新登录并更新播放器地址。</p>
        <p v-else>面板和影视入口已使用 HTTPS。请保持 TCP 80 入站可用，以便自动续期。</p>
        <p v-if="cert.error" role="alert">{{cert.error}}</p>
        <template v-if="!cert.busy">
          <div v-if="cert.available" class="tools">
            <button class="primary" :disabled="pending" @click="update('reuse')">复用现有证书并启用 HTTPS</button>
            <button class="soft" :disabled="pending" @click="update()">重新检测</button>
          </div>
          <template v-else-if="!cert.enabled">
            <label class="accept-terms">
              <input type="checkbox" v-model="agree">
              <span>我有权管理此 IP，并同意 <a href="https://letsencrypt.org/repository/" target="_blank" rel="noopener noreferrer">Let's Encrypt 服务条款</a></span>
            </label>
            <div class="tools">
              <button class="primary" :disabled="!agree||pending||remaining>0" @click="update('enable')">
                {{remaining>0?remaining+' 秒后可重试':'申请并启用 HTTPS'}}
              </button>
              <button class="soft" :disabled="pending" @click="update()">重新检测</button>
            </div>
          </template>
          <template v-else-if="confirm==='disable'">
            <p class="warning">停用后面板和所有代理端口改为 HTTP。{{cert.shared?'Certbot 仍会独立续期。':'面板将停止自动续期。'}}请使用 SSH 隧道管理面板。</p>
            <div class="tools"><button class="soft" @click="confirm=''">取消</button>
              <button class="destructive" :disabled="pending" @click="update('disable')">确认停用</button></div>
          </template>
          <div v-else class="tools">
            <button v-if="due" class="soft" :disabled="pending||remaining>0" @click="update('renew')">立即续期</button>
            <button class="soft" :disabled="pending" @click="update(cert.shared?'reload':'')">{{cert.shared?'重新加载':'刷新证书'}}</button>
            <button class="danger" :disabled="pending" @click="confirm='disable'">停用 HTTPS</button>
          </div>
        </template>
      </template>
    </template>
    <div v-if="error" role="alert">{{error}} <button class="link" @click="update()">重新读取</button></div>
  </article>
</template>

<style scoped>
.certificate {gap:16px}
.certificate p,.accept-terms {line-height:1.65;font-size:14px}
.accept-terms {display:flex;align-items:flex-start;gap:10px}
.accept-terms input[type=checkbox] {flex:none;width:18px;height:18px;margin:3px 0 0;padding:0;cursor:pointer;accent-color:var(--gold)}
.accept-terms a {color:var(--gold);text-decoration:underline;text-underline-offset:3px}
.tools {flex-wrap:wrap}
.certificate button:disabled {cursor:not-allowed}
@media(max-width:400px){.certificate h2{font-size:17px}.tools button{padding-inline:8px}}
</style>
