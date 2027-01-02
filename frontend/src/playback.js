export const playback = {vps:'VPS 中转',cf:'CF 中转',direct:'直连',schedule:'历史时段分流'}

export const isRelayOnly=node=>node?.strategy==='vps'||node?.fullProxy===true

export function endpoints(node){
  if (!node) return []
  const primary=isRelayOnly(node)?'vps':'direct'
  const entries=[]
  if(node.publicUrl)entries.push({mode:primary,url:node.publicUrl})
  if(node.cfUrl)entries.push({mode:'cf',url:node.cfUrl})
  if(node.relayUrl)entries.push({mode:'vps',url:node.relayUrl})
  return entries
}
