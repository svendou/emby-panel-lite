import {ref,onUnmounted} from 'vue'

const routes={direct:{label:'直连',tone:'online'},vps:{label:'VPS',tone:'warning'}}
export const mediaRoute=value=>routes[value]||{label:'未确认',tone:''}

// Page cursors are immutable row IDs, so incoming plays don't move older pages.
export function useHistory(api,path,field){
  const pages=ref([0]),filter=ref(0),data=ref(null),pending=ref(false),error=ref('')
  const url=(node,stack)=>path+'?node='+node+'&before='+stack.at(-1)
  let expiry,closed=false
  function scheduleExpiry(){
    clearTimeout(expiry)
    const snapshot=data.value
    if(!snapshot?.serverTime)return
    const offset=snapshot.serverTime*1000-Date.now()
    const expires=row=>((row.RecordedAt||row.At)+86400)*1000
    function prune(){
      const now=Date.now()+offset
      snapshot[field]=snapshot[field].filter(r=>expires(r)>now)
      if(snapshot[field].length){
        const next=Math.min(...snapshot[field].map(expires))
        expiry=setTimeout(prune,Math.max(1,next-now))
      }
    }
    prune()
  }
  async function load(node=filter.value,stack=pages.value,action){
    if(pending.value)return
    pending.value=true
    try{
      const endpoint=url(node,stack)
      let result=await (action?action(endpoint):api(endpoint))
      if(node && result.smartNodes && !result.smartNodes.some(n=>n.id===node)){
        node=0
        stack=[0]
        result=await api(url(node,stack))
      }
      if(closed)return
      pages.value=stack
      filter.value=node
      data.value=result
      scheduleExpiry()
      error.value=''
    }catch(e){
      error.value=e.message
      data.value=null
      clearTimeout(expiry)
    }finally{pending.value=false}
  }
  onUnmounted(()=>{closed=true;clearTimeout(expiry)})
  return {pages,filter,data,pending,error,load}
}
