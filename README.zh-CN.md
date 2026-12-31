<h1 align="center">Emby Panel Lite</h1>

<p align="center">在一个面板管理多个 Emby 入口，按播放表现选择直连或 VPS 中转。</p>

<p align="center"><a href="./README.md">English</a> | <a href="./README.zh-CN.md">简体中文</a></p>

<p align="center"><a href="https://github.com/svendou/emby-panel-lite/releases/latest"><img src="https://img.shields.io/github/v/release/svendou/emby-panel-lite" alt="最新版本"></a> <a href="https://github.com/svendou/emby-panel-lite/actions/workflows/docker-publish.yml"><img src="https://img.shields.io/github/actions/workflow/status/svendou/emby-panel-lite/docker-publish.yml?branch=main" alt="主分支镜像构建"></a></p>

## 主要功能

- 每个节点可独立配置完整域名或端口，选择普通代理、全程代理或智能分流。
- [流量趋势](./docs/images/traffic.png) 默认显示北京时间当天的 5 分钟流量，可切换每小时或近七日每日汇总。
- 在顶部「流量」设置月度额度，可选预设、自行输入或不限（∞）。额度仅用于统计，不影响播放线路。
- 给匿名网络命名并按节点设置线路，在设备画像中查看近 30 天的时段学习结果。
- 在「使用记录」查看所有线路。在「智能分流」对比直连与中转表现、管理设备、复盘选路决策。
- 分开显示播放和暂停，按客户端的上报周期识别迟报。

## 架构

```text
┌────────┐           ┌─────────────────┐           ┌───────────────┐
│ Player │ ── API ──▶│ Emby Panel Lite │ ── API ──▶│ Emby upstream │
└───┬────┘           │     on VPS      │           └───────────────┘
    │                └────────┬────────┘
    │                         │                    ┌───────────────┐
    ├◀──── VPS relay ─────────┴────────────────────┤ Media source  │
    └◀──── Direct after redirect ──────────────────┤               │
                                                   └───────────────┘
```

智能分流在网关收到外部媒体地址时选路。直连后，面板依据播放器上报估算播放质量，无法测量播放器从片源下载的实际速度。

## 使用示例

假设同一设备在相同节点、网络分组、片源和码率档连续看完三集不同的视频，直连评分均为 60。每集结束后留出 3 分钟确认没有重播。下一次选路时，达标线可从 85 降至 60，历史分数保持原值。片长已知、结束位置达到 90%、有效观看覆盖至少 80% 且样本充分，才可能计入完播。

## 快速安装

在使用 systemd 的 Linux amd64 或 arm64 主机上，以 root 身份运行[发行版安装脚本](https://github.com/svendou/emby-panel-lite/releases/latest)。

```bash
bash <(curl -fsSL https://github.com/svendou/emby-panel-lite/releases/latest/download/emby-panel-lite.sh)
```

选择「服务管理」→「安装」。托管域名模式先准备面板域名和 VPS 公网 IPv4。安装后使用脚本显示的地址和账号登录，立即修改初始密码。

## 快速开始

1. 选择「添加节点」，填写名称和上游 Emby 地址。
2. 托管模式下，将节点域名的 A 记录指向 VPS，填写完整域名，如 `de.tv.example.com`。IP 模式下填写独立端口。
3. 选择「智能分流」并保存。打开「客户端配置」，把节点地址填入播放器。
4. 播放一集视频，在「智能分流 → 分流总览」查看线路。暂停后，收到暂停上报的会话会移到「已暂停」。
5. 在「设备画像」或「决策详情」选择「带入模拟器」，修改条件试算线路。模拟不会改变播放或学习记录。
6. 在「智能分流 → 效果分析」比较近七日的直连与中转评分，展开中转分组查看近期决策。

## 界面示例

截图均使用模拟数据。

![用完整域名添加智能节点](./docs/images/add.png)

![直连和中转的 24 小时趋势、当前播放及已暂停会话](./docs/images/diagnostics.png)

![近七日分流效果和中转分组](./docs/images/analysis.png)

[设备画像与时段学习](./docs/images/devices.png) · [网络环境](./docs/images/networks.png) · [流量额度](./docs/images/cost.png)

## 运行与排查

- 本月流量和额度共用 UTC 月度账本。删除节点后，本月已用流量仍会保留。流量趋势按保留节点的请求结束时间统计。旧记录只有小时汇总时按小时展示，只有 UTC 日汇总时单独提示。刷新流量会保留未保存的额度输入。
- 设备模拟和实际选路共用冷启动评分规则。决策详情仅在显示时对均分取舍，模拟不会写入学习数据。
- 仓库内的 Compose 配置预留 30 秒停止时间。服务最多等待 11 秒让请求收尾，再为短期分流状态保存设置 5 秒超时。强制停止可能丢失这些短期记录。

- 分流时区默认使用北京时间。在服务环境中设置 `VIEW_TIME_ZONE=America/New_York` 等 IANA 时区名或 `UTC`，重启后在「设置 → 数据存储」查看。安装脚本默认读取 `/etc/emby-panel-lite/emby-panel-lite.env`。无效时区会阻止服务启动。切换时区后重新积累对应时段的反馈，保留已确认的观看习惯。流量趋势固定使用北京时间，月度额度按 UTC 统计。
- 同一智能节点内，设备跨网络共享同片源、同码率档、同时段的播放表现。新设备可直接参考已确认的完播。不同 Emby 节点各自学习，即使共用同一个 CDN 也互不影响。
- 中转后期疑似卡顿保留正式评分。旧连接持续停滞时，重复或回退的取流请求可计入重连，仍需结合播放器进度判断。
- 决策详情显示达标线来源和设备覆盖。两小时时段样本不足时，先参考相邻时段，再扩大到全天。固定策略和快速重播保持各自的作用范围。
- 在「决策详情 → 播放与学习数据」查看中转速率和重连依据。正常预读后的空闲不会单独触发故障。拖动恢复按最近 32 次有效样本的第 75 百分位计算。
- 服务正常关闭后可恢复尚未过期的快速重播和线路健康记录。重启不能续接正在传输的连接。
- v0.20.0 起，多台设备、多部影片同时出现直连异常时，可临时优先使用已验证稳定的 VPS。异常缓解后用新播放试探直连，历史改善率也会影响常规切换条件。
- 七日分析从升级至 v0.21.0 后开始积累。按分流时区统计今天及前六天，最多保留 10 万条匿名结果，原始决策快照仍保留 24 小时。待确认、证据不足和疑似片源异常不计入改善率。中转流量只含归档前能关联到会话的媒体字节。
- 自定义 HTTPS 反代需保留原始 `Host`（含非标准端口），将 `X-Forwarded-Proto` 设为 `https`，并用客户端 IP 覆盖 `X-Real-IP`。
- 设备画像中的固定线路优先于自动分流，仅对该节点的新播放生效。选择「自动分流」可恢复自动选路。
- 同一设备通过同一节点明确停止后 60 秒内重播未完播的同一集，优先走 VPS。超过 60 秒按常规策略选路，启动慢或故障不会延长重播窗口。换源、切换码率档或正常完播后重看会重新选路。双线路异常保护可暂缓切换。客户端缓存直链时，重播可能绕过网关。
- 快速重播时，若同网络、同版本的 VPS 播放流畅达标并通过停止后 60 秒的确认期，直连有效分按重播间隔封顶。15 秒内为 40 分，超过 15 至 30 秒为 45 分，超过 30 至 60 秒为 50 分。原分更低时沿用原分。展开记录可查看实测分和修正结果。
- SenPlayer 和网易爆米花等客户端未正确上报倍速时，系统可从连续两段进度推断常见快放倍速。分流详情显示推断倍速，历史区分已完播、已切集和已停止。
- 可通过服务环境变量 `VPS_UPLINK_MBPS` 设置上行容量，单位为 Mbps。未设置时仅显示实测流量。详见[智能分流规则](./docs/smart-routing-design.md)。
- 更新前请备份数据和配置。v0.14.0 起不支持从更早版本原地迁移。

## 问题反馈

在 [GitHub Issues](https://github.com/svendou/emby-panel-lite/issues) 提供版本、客户端和复现步骤。请先移除令牌、真实地址与账号信息。

## Star History

[![Star History](https://api.star-history.com/svg?repos=svendou%2Femby-panel-lite&type=Date)](https://star-history.com/#svendou/emby-panel-lite&Date)
