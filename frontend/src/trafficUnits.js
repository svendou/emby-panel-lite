const scales=[
  {min:1024,factor:1/1024,unit:'TiB',digits:2},
  {min:1,factor:1,unit:'GiB',digits:2},
  {min:1/1024,factor:1024,unit:'MiB',digits:1},
  {min:1/1048576,factor:1048576,unit:'KiB',digits:0},
  {min:0,factor:1073741824,unit:'B',digits:0}
]

export function trafficScale(gib){
  return gib>0?scales.find(scale=>gib>=scale.min):scales[1]
}

export function size(gib,partial=false){
  if(!Number.isFinite(gib))return '—'
  const {factor,unit,digits}=trafficScale(gib)
  const value=gib*factor
  // Round a lower bound down so a displayed minimum never overstates usage.
  const shown=partial?Math.floor(value*10**digits)/10**digits:value
  return (partial?'≥ ':'')+shown.toLocaleString('zh-CN',{maximumFractionDigits:digits})+' '+unit
}
