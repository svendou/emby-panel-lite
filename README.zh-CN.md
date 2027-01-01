<h1 align="center">Emby Panel Lite</h1>

<p align="center">在一个面板管理多个 Emby 入口，自行安排直连和 VPS 中转时段。</p>

<p align="center"><a href="./README.md">English</a> | <a href="./README.zh-CN.md">简体中文</a></p>

<p align="center"><a href="https://github.com/svendou/emby-panel-lite/releases/latest"><img src="https://img.shields.io/github/v/release/svendou/emby-panel-lite" alt="最新版本"></a> <a href="https://github.com/svendou/emby-panel-lite/actions/workflows/docker-publish.yml"><img src="https://img.shields.io/github/actions/workflow/status/svendou/emby-panel-lite/docker-publish.yml?branch=main" alt="主分支镜像构建"></a></p>

## 主要功能

- 每个节点可独立配置完整域名或端口，选择普通代理、全程代理或时段分流。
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

想在工作日晚上通过 VPS 播放，可选择周一至周五，填写 18:30 到 23:00。18:30 开始中转，23:00 恢复普通代理。周五 22:00 到次日 01:00 的规则也覆盖周六凌晨。

## 快速安装

在使用 systemd 的 Linux amd64 或 arm64 主机上，以 root 身份运行[发行版安装脚本](https://github.com/svendou/emby-panel-lite/releases/latest)。

```bash
bash <(curl -fsSL https://github.com/svendou/emby-panel-lite/releases/latest/download/emby-panel-lite.sh)
```

选择「服务管理」→「安装」。托管域名模式先准备面板域名和 VPS 公网 IPv4。安装后使用脚本显示的地址和账号登录，立即修改初始密码。

## 快速开始

1. 选择「添加节点」，填写名称和上游 Emby 地址。
2. 托管模式下，将节点域名的 A 记录指向 VPS，填写完整域名，如 `de.tv.example.com`。IP 模式下填写独立端口。
3. 在「播放方式」选择「时段分流」。点击「添加时段」，选择星期，填写 VPS 起止时间并保存。
4. 在「时段分流」按星期查看时间轴，点击「编辑时段」可增删规则。工作日和周末可以分别设置。每天可设置多个时段，时间不能重叠。
5. 打开「客户端配置」，将节点地址填入播放器。在「使用记录」核对实际媒体线路。

从 v0.21.22 起，原智能节点升级后默认全天直连，固定线路不变。时段分流只在指定时间走 VPS，评分、网络偏好和 60 秒重播均不会改线。以每次新请求到达网关的时间为准。正在传输的连接和有效的中转链接可以继续使用，播放器缓存的直链可能绕过网关。

## HTTP/3 与 QUIC

托管模式在配置站点和使用新版脚本更新时检测 Nginx 的 `--with-http_v3_module`。模块可用且 UDP 443 空闲时，面板和节点域名同时提供 HTTP/3 和 TCP HTTPS。模块缺失、端口占用或配置校验失败时保留 TCP。自定义反代和 Docker 用户需在外层网关配置 HTTP/3。

公网防火墙和云安全组需单独允许 UDP 443，保留 TCP 443 和证书验证用的 TCP 80。使用支持 HTTP/3 的 curl 从外网测试托管域名。浏览器能看到 Alt-Svc 仅表示服务器通告了协议。直连片源是否支持 HTTP/3 取决于片源服务。

```bash
curl --http3-only -I https://panel.example.com/
```

## 界面示例

截图均使用模拟数据。

![每周时间表](./docs/images/diagnostics.png)

![设置节点的 VPS 时段](./docs/images/editor.png)

![使用完整域名添加节点](./docs/images/add.png)

## 运行与排查

- 时区默认北京时间，可将服务环境变量 `VIEW_TIME_ZONE` 设置为 IANA 时区或 `UTC`。重启后在「设置 → 数据存储」查看。切换时区后，规则仍按新时区的当地钟点执行。[查看分流设计](./docs/smart-routing-design.md)
- 本月流量和额度共用 UTC 月度账本。删除节点后，本月已用流量仍会保留。流量趋势按保留节点的请求结束时间统计。旧记录只有小时汇总时按小时展示，只有 UTC 日汇总时单独提示。刷新流量会保留未保存的额度输入。
- 自定义 HTTPS 反代需保留原始 `Host`（含非标准端口），将 `X-Forwarded-Proto` 设为 `https`，并用客户端 IP 覆盖 `X-Real-IP`。
- 更新前请备份数据和配置。v0.14.0 起不支持从更早版本原地迁移。

## 问题反馈

在 [GitHub Issues](https://github.com/svendou/emby-panel-lite/issues) 提供版本、客户端和复现步骤。请先移除令牌、真实地址与账号信息。

## Star History

下图由第三方服务 Star History 提供，动态展示公开仓库 `svendou/emby-panel-lite` 的星标趋势。

[![Star History](https://api.star-history.com/svg?repos=svendou%2Femby-panel-lite&type=Date)](https://star-history.com/#svendou/emby-panel-lite&Date)
