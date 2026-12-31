<script setup>
import {ref,onMounted,onUnmounted} from 'vue'
import Icon from './Icon.vue'
const props=defineProps(['api'])
const state=ref(null),password=ref(''),allowlist=ref(''),code=ref(''),error=ref(''),message=ref(''),setup=ref(null),busy=ref(false),action=ref('')
let timer
function cancel(){
  clearTimeout(timer)
  setup.value=null;password.value=code.value=action.value=error.value=message.value=''
  allowlist.value=state.value?.allowlist||''
}
async function request(op=''){
  busy.value=true;error.value=message.value=''
  try{
    const response=op?await props.api('/api/security','POST',{action:op,code:code.value,password:password.value,allowlist:allowlist.value},{'X-Panel-Action':'security'}):await props.api('/api/security')
    if(op==='setup'){
      setup.value=response
      action.value='enable'
      timer=setTimeout(()=>{cancel();error.value='绑定已超时，请重新生成二维码'},300000)
    }else{
      state.value=response
      cancel()
      if(op)message.value='安全设置已保存，其他会话已退出'
    }
  }catch(e){error.value=e.message}
  finally{busy.value=false}
}
onMounted(()=>request())
onUnmounted(cancel)
</script>
<template>
  <section class="card profile security">
    <h2><Icon name="lock"/>登录保护</h2>
    <template v-if="state">
      <dl>
        <div><dt>当前来源</dt><dd>{{state.tunnel?'本机 / SSH 隧道':state.ip}}</dd></div>
        <div><dt>失败限制</dt><dd>每个 IP 每 10 分钟最多 5 次</dd></div>
        <div><dt>管理白名单</dt><dd>{{state.allowlist?'已设置':'未限制'}}<button class="link" v-if="!action && state.secure" @click="action='allow'">设置</button></dd></div>
        <div><dt>两步验证</dt><dd>{{state.enabled?'已启用':'未启用'}}<button v-if="!action && state.secure" class="link" @click="action=state.enabled?'disable':'setup'">{{state.enabled?'停用':'绑定验证器'}}</button></dd></div>
      </dl>
      <p v-if="!state.secure" class="warning">通过 HTTPS 或 SSH 隧道登录后，可修改白名单和两步验证。</p>
      <form v-if="action" @submit.prevent="request(action)">
        <template v-if="action==='allow'">
          <label>允许登录面板的 IP 或网段<input v-model="allowlist" placeholder="用逗号分隔，留空取消限制"></label>
          <p>仅限制面板，不影响播放。本机 SSH 隧道可用于恢复。使用自定义反代时，必须由反代覆盖 X-Real-IP。</p>
        </template>
        <label>当前管理密码<input v-model="password" required type="password" autocomplete="current-password"></label>
        <template v-if="setup">
          <p>用验证器扫描二维码，或手动输入密钥。请在 5 分钟内完成绑定。</p>
          <img :src="'data:image/png;base64,'+setup.qr" alt="验证器绑定二维码" width="210" height="210">
          <code>{{setup.key}}</code>
        </template>
        <label v-if="setup||action==='disable'">验证器动态码<input v-model="code" required inputmode="numeric" autocomplete="one-time-code" maxlength="6" placeholder="输入新的 6 位动态码"></label>
        <div class="tools"><button type="button" class="soft" :disabled="busy" @click="cancel">取消</button><button class="primary" :disabled="busy">{{({allow:'保存白名单',setup:'生成二维码',enable:'确认绑定',disable:'确认停用'})[action]}}</button></div>
      </form>
      <p v-else>验证器丢失时，可在服务器脚本的「服务管理 → 恢复管理登录」中重置登录保护。</p>
    </template>
    <div v-if="message" role="status" class="online">{{message}}</div>
    <div v-if="error" role="alert">{{error}}</div>
  </section>
</template>
<style scoped>
.security{gap:16px}
.security form{display:grid;gap:14px}
.security dd{display:flex;align-items:center;gap:8px;flex-wrap:wrap;justify-content:flex-end}
.security dt{flex:none}
.security p{font-size:14px;line-height:1.6}
.security img{aspect-ratio:1;max-width:100%;height:auto}
</style>
