export const weekdays=['一','二','三','四','五','六','日']
export const minute=s=>s?Number(s.slice(0,2))*60+Number(s.slice(3)):NaN
export const clock=m=>String(Math.floor(m/60)).padStart(2,'0')+':'+String(m%60).padStart(2,'0')

export function timeline(rules,day){
  const spans=[]
  for(const r of rules){
    const a=minute(r.start),b=minute(r.end)
    if(!Number.isFinite(a+b)||a===b)continue
    if(r.days.includes(day))spans.push([a,b>a?b:1440])
    if(b<a&&b>0&&r.days.includes(day===1?7:day-1))spans.push([0,b])
  }
  return spans.sort((a,b)=>a[0]-b[0])
}

export function scheduleError(rules){
  const week=Array.from({length:7},()=>[])
  for(const [i,r] of rules.entries()){
    if(!r.days.length)return '时段 '+(i+1)+' 请选择生效星期'
    if(!r.start||!r.end||r.start===r.end)return '时段 '+(i+1)+' 需要不同的开始和结束时间'
    for(let day=1;day<=7;day++){
      const slots=week[day-1]
      for(const [a,b] of timeline([r],day)){
        const earlier=slots.find(s=>a<s.b&&s.a<b)
        if(earlier)return '周'+weekdays[day-1]+'的时段 '+earlier.index+' 和时段 '+(i+1)+' 重叠'
        slots.push({a,b,index:i+1})
      }
    }
  }
  return ''
}