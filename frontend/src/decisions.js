export const scopeLabel={slot:'当前时段',adjacent:'含相邻时段',day:'全天',feedback:'时段反馈'}
export const thresholdLabel=f=>f.Shared?.ThresholdScope?'片源共享':f.Basis==='manual'?'自定义':f.Basis==='local'?'设备学习':f.Basis==='default'?'默认':f.Threshold===85?'默认':'历史记录'
export const modes={auto:'自动分流',direct:'固定直连',vps:'固定 VPS'}
export const modeOptions=Object.entries(modes).map(([value,label])=>({value,label}))
export const band={ultra:'超高码率',unknown:'码率未知',low:'低码率',medium:'中码率',high:'高码率'}
export const reason={regional:'同网段多台设备直连异常，中转稳定',health_probe:'区域异常缓解，尝试恢复直连',proven:'同组中转改善率较高，优先尝试 VPS',budget:'历史额度策略（已停用）',network:'网络环境指定线路',manual:'设备指定线路',few:'可比较样本不足',qualified:'直连已达到门槛',below:'中转均分未达到门槛',close:'中转优势不足 10 分',source_issue:'疑似片源异常，暂缓切换',no_gain:'近期中转改善率偏低',cold:'参考相似播放记录，首次尝试中转',busy:'VPS 上行接近容量，优先直连',better:'近期 VPS 均分明显更高',relay_poor:'近期 VPS 表现不佳，优先直连',completed:'多集直连完播，已达到学习门槛',replay:'一分钟内重播，按网络波动处理',both_failed:'双线路异常，暂缓切换',retry:'历史故障重试（已停用）',blocked:'临时熔断',peak:'时段风险',probe:'恢复试播',default:'优先直连'}
export const grade={pending:'等待确认',insufficient:'证据不足',strong:'明显改善',effective:'有效改善',slight:'轻微改善',flat:'收益有限',worse:'评分下降',failed:'中转异常',reopened:'中转后再次重播',below_target:'改善后仍未达标'}
