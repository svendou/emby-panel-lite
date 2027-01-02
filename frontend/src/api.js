export function useApi({needCode,reset,message}) {
  return async function api(path,method='GET',body,headers={}) {
    const controller = new AbortController()
    const nodeWrite = /^\/api\/nodes(?:\/\d+)?$/.test(path) && method!=='GET'
    // Each managed hostname may require its own certificate operation.
    const nodeTimeout=780000*Math.max(1,[body?.nodeDomain,body?.relayDomain,body?.cfDomain].filter(Boolean).length)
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
