export const playback = {vps:'VPS 中转',direct:'直连',schedule:'历史时段分流'}

export const isRelayOnly=node=>node?.strategy==='vps'||node?.fullProxy===true

export function endpoints(node){
  if (!node?.publicUrl) return []
  const primary=isRelayOnly(node)?'vps':'direct'
  const entries=[{mode:primary,url:node.publicUrl}]
  if(node.relayUrl)entries.push({mode:'vps',url:node.relayUrl})
  return entries
}
