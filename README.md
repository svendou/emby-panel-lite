<p align="center">
  <img src="./frontend/src/assets/hero.png" width="240" alt="Emby Panel Lite 图标">
</p>

<h1 align="center">Emby Panel Lite</h1>

<p align="center">让手机、电视和播放器通过自己的 VPS 访问远程 Emby</p>

## 它解决什么问题

远程 Emby 只能在特定网络环境中访问时，手机、电视和播放器往往需要单独配置代理。播放源较多时，地址管理、节点切换和流量统计也会变得麻烦。

Emby Panel Lite 在 VPS 上提供一个统一入口，把请求转发到不同的 Emby 节点。客户端只需要配置 VPS 地址，节点和流量在网页面板中管理。

| 能力 | 使用价值 |
| --- | --- |
| 多节点管理 | 不同播放源分别保存，可以单独启用、暂停和删除 |
| 视频流反代 | 透传 Range、跳转和流式响应，支持拖动进度条 |
| 健康检查 | 定期检测上游状态和响应延迟 |
| 流量统计 | 记录请求数量和实际代理字节数 |
| 单文件部署 | Go 二进制、SQLite 和 systemd，不需要 Docker 或额外数据库服务 |
| 网页登录 | 独立登录页和退出功能，管理 API 使用会话 Cookie |

VPS 需要能够访问你的 Emby 上游。上游账号权限、媒体权限和服务商限制仍由上游 Emby 决定。

## 工作方式

```text
┌──────────────────────┐        TCP 58443        ┌──────────────────────┐
│ 手机 / 电视 / 播放器 │ ──────────────────────▶ │  Emby Panel Lite VPS │
└──────────────────────┘                         └──────────┬───────────┘
                                                            │
                           ┌────────────────────────────────┼────────────────────────┐
                           │                                │                        │
                           ▼                                ▼                        ▼
                   ┌──────────────┐                 ┌──────────────┐         ┌──────────────┐
                   │ Emby 节点 1  │                 │ Emby 节点 2  │         │ Emby 节点 3  │
                   └──────────────┘                 └──────────────┘         └──────────────┘

┌──────────────────────┐        TCP 58442        ┌──────────────────────┐
│ 管理浏览器           │ ──────────────────────▶ │ 网页管理面板         │
└──────────────────────┘                         └──────────────────────┘
```

## 快速安装

准备一台可以访问互联网的 Linux VPS，使用 root 执行：

```bash
bash <(curl -fsSL https://github.com/svendou/emby-panel-lite/releases/latest/download/relay-desk.sh)
```

脚本会打开分级管理菜单。进入“服务管理”后选择“安装或更新”，它会自动下载并校验最新二进制，创建 SQLite 数据目录，注册 systemd 服务并启动程序。菜单顶部会显示当前服务状态和版本号。

直接安装可以使用：

```bash
bash <(curl -fsSL https://github.com/svendou/emby-panel-lite/releases/latest/download/relay-desk.sh) install
```

服务器有多个公网 IP 时，可以显式指定入口地址：

```bash
PUBLIC_HOST=你的服务器IP PANEL_PORT=58442 PROXY_PORT=58443 \
bash <(curl -fsSL https://github.com/svendou/emby-panel-lite/releases/latest/download/relay-desk.sh) install
```

## 快速开始

安装完成后按以下步骤使用：

1. 打开 `http://你的服务器IP:58442`
2. 使用安装脚本最后显示的初始账号和密码登录
3. 进入“节点”页面，添加上游 Emby 地址
4. 复制面板生成的公开地址到手机、电视或播放器
5. 在“总览”和“流量”页面查看节点状态和流量

管理面板端口是 `58442`，影视代理端口是 `58443`。

## 节点入口模式

### 全量反代

适合需要完整访问 Emby API、海报、字幕和视频的节点。

```text
http://你的服务器IP:58443/proxy/节点ID
```

### 路径入口

适合把多个上游放在同一个公共端口下。

```text
http://你的服务器IP:58443/wfc/节点ID
```

### 独立端口

适合客户端对固定端口兼容性更好的情况。节点填写 `59001` 后，地址为：

```text
http://你的服务器IP:59001
```

独立端口不能使用 `58442` 或 `58443`。新增独立端口后，需要在云安全组放行对应 TCP 端口。

## 管理面板

管理面板提供以下功能：

- 添加、启用、暂停和删除节点
- 查看节点在线状态和响应延迟
- 查看今日流量、本月流量和请求数量
- 修改公网入口显示地址
- 查看当前管理账号
- 修改管理账号和密码
- 下载 JSON 配置备份
- 退出当前登录会话

账号和密码配置保存在 SQLite 的 `settings` 表中。密码只保存加盐哈希，面板不会显示旧密码。修改密码后需要使用新密码重新登录。

初次安装时，脚本只在终端显示一次随机密码。后续可以在面板的“设置”页面修改账号和密码，也可以在菜单的“账号管理”中重置密码。

## 手机和电视配置

在 Emby 客户端或播放器中填写面板生成的公开地址，例如：

```text
http://你的服务器IP:58443/proxy/1
```

Emby 用户名和密码继续使用上游 Emby 账号。Emby Panel Lite 负责网络转发和节点管理，不替代 Emby 的登录系统。

## 流量说明

视频经过 VPS 转发时会产生 VPS 出站流量。面板记录代理响应的实际字节数，用于查看和估算使用量。

实际计费以 VPS 服务商的流量规则为准。重复播放、拖动进度条和多设备同时观看都会增加流量。

## 安全组端口

建议开放：

- `58442/TCP`，管理面板，建议只允许自己的 IP
- `58443/TCP`，影视代理，需要对手机和电视开放
- 独立端口模式使用的 TCP 端口
- `22/TCP`，SSH，建议限制来源 IP

`8788` 不需要开放。

## HTTPS

没有域名时可以使用 VPS IP 加 HTTP。客户端信任的 HTTPS 通常需要域名和受信任证书。

Emby Panel Lite 支持通过 `TLS_CERT_FILE` 和 `TLS_KEY_FILE` 加载证书，也可以在前面使用已经配置证书的 Nginx 或 Caddy。

## 常用维护

```bash
# 打开管理菜单
bash <(curl -fsSL https://github.com/svendou/emby-panel-lite/releases/latest/download/relay-desk.sh)

# 更新到最新版本
bash <(curl -fsSL https://github.com/svendou/emby-panel-lite/releases/latest/download/relay-desk.sh) update

# 查看服务状态
bash <(curl -fsSL https://github.com/svendou/emby-panel-lite/releases/latest/download/relay-desk.sh) status

# 查看实时日志
bash <(curl -fsSL https://github.com/svendou/emby-panel-lite/releases/latest/download/relay-desk.sh) logs
```

菜单分为服务管理、账号管理、数据管理和卸载管理。账号管理可以查看 SQLite 中的账号状态并重置密码，数据管理可以备份或恢复 SQLite，卸载管理可以选择保留或删除本地数据。 菜单支持上下方向键和回车，也可以使用数字快捷选择。

本机数据目录：

```text
/opt/emby-panel-lite/data/emby-panel.db
```

systemd 服务名：

```text
relay-desk.service
```

## 常见问题

### 没有域名可以使用吗

可以使用 VPS IP 和 HTTP。需要受信任的 HTTPS 时，需要准备域名证书。

### 播放时出现 HTTP 403 怎么办

先确认上游 Emby 账号可以直接播放该视频，再确认 VPS 可以访问上游。上游返回的权限错误会传递给客户端。

### 不同播放源怎么处理

每个播放源添加为一个节点，播放时使用对应节点显示的公开地址。

### 视频流量会不会算到 VPS

会。视频经过 VPS 转发，观看设备越多，VPS 出站流量越高。

### 忘记面板密码怎么办

密码无法从 SQLite 哈希中还原。可以使用安装脚本重新设置管理账号，或者在能够登录时通过“设置”页面修改密码。
