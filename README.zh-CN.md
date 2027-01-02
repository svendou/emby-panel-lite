<h1 align="center">Emby Panel Lite</h1>

<p align="center">同一个 Emby 上游，直连和 VPS 中转两个地址，在播放器里按需切换。</p>

<p align="center"><a href="./README.md">English</a> | <a href="./README.zh-CN.md">简体中文</a></p>

<p align="center"><a href="https://github.com/svendou/emby-panel-lite/releases/latest"><img src="https://img.shields.io/github/v/release/svendou/emby-panel-lite" alt="最新版本"></a> <a href="https://github.com/svendou/emby-panel-lite/actions/workflows/docker-publish.yml"><img src="https://img.shields.io/github/actions/workflow/status/svendou/emby-panel-lite/docker-publish.yml?branch=main" alt="主分支镜像构建"></a></p>

## 主要功能

- 每个节点可填写一个或两个播放入口，共用上游地址和 Emby 账号。
- 在「使用记录」查看各节点近 24 小时的客户端、播放方式、媒体线路和状态。
- 托管 Nginx 支持 HTTP/3 时自动配置 QUIC，并保留 TCP 入口。
- [流量趋势](./docs/images/traffic.png) 默认显示北京时间当天的 5 分钟流量，可切换每小时或近七日每日汇总。
- 在顶部「流量」设置月度额度，可选预设、自行输入或不限（∞）。额度仅用于统计，不影响播放线路。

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

普通代理允许播放器跟随上游重定向直连片源。若上游直接返回视频内容，流量仍经过 VPS。全程代理由 VPS 代取视频。

## 使用示例

在播放器保存 `direct.example.com` 和 `vps.example.com`。平时用直连，卡顿时停止播放，切到 VPS 地址再打开影片。部分播放器会合并服务器 ID 相同的条目，这时可以编辑已保存的地址。切换线路不会降低片源码率。

## 快速安装

在使用 systemd 的 Linux amd64 或 arm64 主机上，以 root 身份运行[发行版安装脚本](https://github.com/svendou/emby-panel-lite/releases/latest)。

```bash
bash <(curl -fsSL https://github.com/svendou/emby-panel-lite/releases/latest/download/emby-panel-lite.sh)
```

选择「服务管理」→「安装」。托管域名模式先准备面板域名和 VPS 公网 IPv4。安装后使用脚本显示的地址和账号登录，立即修改初始密码。

## 快速开始

1. 选择「添加节点」，填写名称和上游 Emby 地址。
2. 托管域名模式下，将两个域名的 A 记录指向 VPS，在「直连」和「VPS 中转」分别填写完整域名。IP 模式填写两个不同的独立端口。只用一个入口时，另一个留空。
3. 保存后打开「客户端配置」，分别选择并复制两个地址，在播放器里使用同一个 Emby 账号登录。
4. 在「使用记录」核对实际媒体线路。「流量」从升级后开始分入口统计网关发出的流量。播放器直接从 CDN 下载的流量无法统计。升级前的累计流量仍保留在节点上。

**升级到 v0.21.23** 会移除时段分流并清空时间表。原时段和智能节点沿用原地址，改为直连。固定直连和固定 VPS 节点保持原样。第二个地址需手动添加，系统不再自动切换线路。

## HTTP/3 与 QUIC

托管模式在配置站点和使用新版脚本更新时检测 Nginx 的 `--with-http_v3_module`。模块可用且 UDP 443 空闲时，面板和节点域名同时提供 HTTP/3 和 TCP HTTPS。模块缺失、端口占用或配置校验失败时保留 TCP。自定义反代和 Docker 用户需在外层网关配置 HTTP/3。

公网防火墙和云安全组需单独允许 UDP 443，保留 TCP 443 和证书验证用的 TCP 80。使用支持 HTTP/3 的 curl 从外网测试托管域名。浏览器能看到 Alt-Svc 仅表示服务器通告了协议。直连片源是否支持 HTTP/3 取决于片源服务。

```bash
curl --http3-only -I https://panel.example.com/
```

## 界面示例

截图均使用模拟数据。

![今日、本月和累计流量](./docs/images/overview.png)

![直连与 VPS 中转地址](./docs/images/diagnostics.png)

![复制并检测 VPS 入口](./docs/images/editor.png)

![一个节点配置两个域名](./docs/images/add.png)

## 运行与排查

- 使用记录默认按北京时间展示。可将服务环境变量 `VIEW_TIME_ZONE` 设置为 IANA 时区或 `UTC`，重启后生效。[查看入口设计与版本记录](./docs/smart-routing-design.md)
- 从 v0.21.24 起，总览和每个节点均展示今日、本月、累计流量。按北京时间零点换日，每月 1 日零点换月。统一使用二进制单位，1 GiB 等于 1,073,741,824 字节，原额度数值不变。播放中约每 5 秒结算一次，连接结束时补齐尾数。每个有响应数据的请求按首次写入计一次。
- 今日和累计只计算现有节点。本月流量与额度保留已删除节点用量，无法归属的差额会单独显示。升级时用现存明细补计月初前 8 小时，无法拆分的 UTC 整日汇总以 ≥ 标记下限。已删除的明细无法还原。
- 自定义 HTTPS 反代需保留原始 `Host`（含非标准端口），将 `X-Forwarded-Proto` 设为 `https`，并用客户端 IP 覆盖 `X-Real-IP`。
- 更新前请备份数据和配置。v0.14.0 起不支持从更早版本原地迁移。

## 问题反馈

在 [GitHub Issues](https://github.com/svendou/emby-panel-lite/issues) 提供版本、客户端和复现步骤。请先移除令牌、真实地址与账号信息。

## Star History

下图由第三方服务 Star History 提供，动态展示公开仓库 `svendou/emby-panel-lite` 的星标趋势。

[![Star History](https://api.star-history.com/svg?repos=svendou%2Femby-panel-lite&type=Date)](https://star-history.com/#svendou/emby-panel-lite&Date)

## CF 中转

在域名模式的节点里填写独立的 CF 播放域名。可以先留空，也可以从公共候选下拉选择或输入自定义 CNAME 目标。优选来源由第三方维护，实际速度以观影宽带测试为准。

1. 托管模式首次配置时，先把 CF 播放域名直接解析到 VPS，让面板签发源站证书。自定义反代模式需要先在自己的网关上配置该域名和证书。
2. 把播放域名添加为 Cloudflare for SaaS 自定义主机名，完成边缘证书验证，并配置到 VPS 的回源。确认回源能保留播放器域名。
3. 在 DNS 服务商处把播放域名的 DNS-only CNAME 指向面板显示的优选目标。改选预设后，同步更新这条 CNAME。面板使用现有的入口检测核对 HTTPS 和 Emby 响应。
4. 在「客户端配置」复制 CF 播放地址到播放器。保存原有直连和 VPS 地址供切换。

Cloudflare 对普通 CDN 传输视频有使用限制：[说明](https://developers.cloudflare.com/fundamentals/reference/policies-compliances/delivering-videos-with-cloudflare/)。

### CF 维护与三网检测

从侧边栏进入「CF 维护」编辑公共 CNAME 来源。内置候选全部启用，旧版内置的备用来源也会启用。也可以点「全部启用并检测」。启用的来源会出现在节点编辑下拉框并参与检测。在已有 CF 播放节点上可以手动检测，或指定一个节点并保存 15、30、60 分钟的间隔。使用 17CE 时还可选 5 分钟。默认关闭定时检测，原有 5 分钟配置切到公开探测时按 15 分钟执行。

面板默认使用 [Globalping 公共 API](https://globalping.io/docs/api.globalping.io)，无需账号或 Token。从大陆电信、联通、移动各请求探针进行 HTTPS 测试，能否覆盖三网取决于在线探针与免费额度。检测路径为 `/.well-known/emby-panel-cf-probe`，需要 Cloudflare 已为播放域名签发边缘证书并把该路径转发到面板。也可通过 `CF_17CE_USERNAME` 和 `CF_17CE_TOKEN` 继续使用 [17CE API](https://www.17ce.com/api)。面板显示成功次数、TCP 连接耗时和首字节时间。也可打开 [ITDOG](https://www.itdog.cn/http/)，使用面板显示的检测 URL，并在「指定解析」里填写候选 CNAME。

节点选「智能选择」后，每个候选 CNAME 解析出一个公网 IPv4 后，三网探针用该 IP 访问实际 CF 域名的面板探测地址。只有返回该 IP、Cloudflare 响应头及面板探测内容校验一致的结果才算成功，再按三网覆盖、成功率和首字节时间挑选候选。表格会显示本轮实测的 IPv4。自动切换 DNS 前，面板还会单独检查上游 Emby 的连接和服务信息。候选连续两轮胜出才应用。要自动更新 DNS，配置 `CF_DNS_ZONE_ID` 和具备该 Zone DNS 编辑权限的 `CF_DNS_API_TOKEN`，并先把节点的播放域名配置成已有的 DNS-only CNAME，已设置目标时，CNAME 内容须与面板记录一致。尚未设置目标时，现有 CNAME 须指向已启用的候选之一。缺少 DNS 凭据时仍会显示推荐。
