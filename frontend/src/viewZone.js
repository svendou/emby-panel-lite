import {computed,ref} from 'vue'

const defaultZone='Asia/Shanghai'
export const viewZone=ref(defaultZone)
const offsets=ref([])
const supported=ref(true)
let clockDelta=0

export function setViewZone(zone=defaultZone,serverTime,transitions=[]){
  viewZone.value=zone
  offsets.value=transitions
  const server=Date.parse(serverTime)
  clockDelta=Number.isFinite(server)?server-Date.now():0
  try {
    new Intl.DateTimeFormat('zh-CN',{timeZone:zone})
    supported.value=true
  } catch {
    supported.value=false
  }
}

function offsetAt(seconds){
  for(let i=offsets.value.length-1;i>=0;i--){
    const rule=offsets.value[i]
    if(seconds>=rule.from)return rule.seconds
  }
}

export function formatViewTime(seconds,options={}){
  const offset=offsetAt(seconds)
  const local=offset==null && supported.value
  const timeZone=local?viewZone.value:'UTC'
  const date=new Date((Number(seconds)+(offset??0))*1000)
  const text=date.toLocaleString('zh-CN',{hour12:false,timeZone,...options})
  return offset==null && !local?text+' UTC':text
}

export const zoneLabel=computed(()=>{
  const timeZone=viewZone.value
  if(timeZone===defaultZone)return '北京时间'
  if(timeZone==='UTC')return 'UTC'
  if(!supported.value)return offsets.value.length?timeZone+'（服务器时间）':'UTC（浏览器不支持 '+timeZone+'）'
  const parts=new Intl.DateTimeFormat('zh-CN',{timeZone,timeZoneName:'long'}).formatToParts(new Date(Date.now()+clockDelta))
  return parts.find(p=>p.type==='timeZoneName')?.value||timeZone
})

export function viewClock(){
  const now=Date.now()+clockDelta
  const offset=offsetAt(now/1000)
  let date=new Date(now+(offset??0)*1000)
  if(offset==null&&supported.value){
    const parts=new Intl.DateTimeFormat('en-GB',{timeZone:viewZone.value,year:'numeric',month:'numeric',day:'numeric',hour:'numeric',minute:'numeric',hourCycle:'h23'}).formatToParts(date)
    const f=Object.fromEntries(parts.map(p=>[p.type,Number(p.value)]))
    date=new Date(Date.UTC(f.year,f.month-1,f.day,f.hour,f.minute))
  }
  return {day:date.getUTCDay()||7,minute:date.getUTCHours()*60+date.getUTCMinutes()}
}
