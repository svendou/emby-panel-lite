export function useApi({needCode,reset,message}) {
  return async function api(path,method='GET',body,headers={}) {
    const controller = new AbortController()
    const nodeWrite = /^\/api\/nodes(?:\/\d+)?$/.test(path) && method!=='GET'
    // Managed dual-domain writes can run two certificate operations in sequence.
    const nodeTimeout=body?.relayDomain?1560000:780000
    const timer=setTimeout(()=>controller.abort(),nodeWrite?nodeTimeout:path.endsWith('refresh')||path==='/api/access'?90000:15000)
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
}
