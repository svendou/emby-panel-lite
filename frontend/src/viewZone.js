import {computed,ref} from 'vue'

const defaultZone='Asia/Shanghai'
export const viewZone=ref(defaultZone)

export function setViewZone(zone=defaultZone){
  try {
    new Intl.DateTimeFormat('zh-CN',{timeZone:zone})
    viewZone.value=zone
  } catch {
    // Older browsers may not know newly introduced IANA identifiers.
    viewZone.value='UTC'
  }
}

export const zoneLabel=computed(()=>{
  const timeZone=viewZone.value
  if(timeZone===defaultZone)return '北京时间'
  if(timeZone==='UTC')return 'UTC'
  const parts=new Intl.DateTimeFormat('zh-CN',{timeZone,timeZoneName:'long'}).formatToParts(new Date())
  return parts.find(p=>p.type==='timeZoneName')?.value||timeZone
})

export function currentSlot(){
  const hour=new Intl.DateTimeFormat('en-GB',{hour:'2-digit',hourCycle:'h23',timeZone:viewZone.value}).format(new Date())
  return Math.floor(Number(hour)/2)*2
}
