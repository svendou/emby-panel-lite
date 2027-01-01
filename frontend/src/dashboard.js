import {ref} from 'vue'
import {setViewZone} from './viewZone'

export function useDashboard({api,auth,view,working,flash}) {
  const nodes = ref([])
  const refreshing = ref(false)
  const traffic = ref({})
  const settings = ref({})
  const health = ref({})
  const host = ref('')
  const last = ref('')
  const error = ref('')
  let pollTimer, generation=0, attempts=0
  function resetAttempts(){attempts=0}
  function cancelRefresh(){
    generation++
    clearTimeout(pollTimer)
    refreshing.value=false
    resetAttempts()
  }
  function clearDashboard(){
    cancelRefresh()
    nodes.value=[]
    settings.value={}
    traffic.value={}
    health.value={}
    last.value=''
    host.value=error.value=''
  }
  function schedule(){
    clearTimeout(pollTimer)
    if (!auth.value || !['overview','nodes','traffic','routing'].includes(view.value)) return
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
      setViewZone(h.viewZone,h.time,h.zoneOffsets)
      if (initial || view.value!=='settings') host.value=s.publicHost
      last.value=new Date().toLocaleTimeString('zh-CN',{hour12:false})
      error.value=''
      if (probe) flash('节点状态已刷新')
    } catch(e) { if(token===generation) error.value=e.message }
    finally {
      if(token===generation){ refreshing.value=false; schedule() }
    }
  }
  async function saveBudget(Quota){
    const budget=await api('/api/routing/budget','PUT',{Quota},{'X-Panel-Action':'budget'})
    if(auth.value){
      // Invalidate any poll started before the PUT, including on a tab change.
      cancelRefresh()
      traffic.value={...traffic.value,month:budget.Used,quota:budget.Quota,budget}
      refresh()
    }
    return budget
  }
  return {schedule,refresh,saveBudget,cancelRefresh,clearDashboard,resetAttempts,nodes,refreshing,traffic,settings,health,host,last,error}
}
