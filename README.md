# Relay Desk

让手机、电视和播放器通过自己的 VPS 访问远程 Emby。

![Relay Desk](frontend/src/assets/hero.png)

Relay Desk 是一个轻量的 Emby 多节点反向代理面板。它把原本只能通过代理工具访问的 Emby 上游，变成一个固定的 VPS 公网入口，适合个人家庭使用和小规模共享。

## 它解决什么问题

| 常见问题 | Relay Desk 的处理方式 |
| --- | --- |
| 手机或电视无法直接访问远程 Emby | VPS 代替客户端连接上游 Emby |
| 不同视频需要不同播放源 | 每个上游保存为独立节点，可以单独启用或暂停 |
| 播放时需要 Range、跳转和持续传输 | 代理会透传 Range、重定向和流式响应 |
| 不想运行 Docker 或数据库服务 | 单个 Linux 二进制加 SQLite，systemd 负责守护 |
| 想知道 VPS 用了多少流量 | 记录每个节点的请求量和实际代理字节数 |
| 没有域名 | 可以直接使用 VPS IP 和高位端口访问 HTTP |

VPS 必须能够访问你的 Emby 上游。上游账号权限、媒体权限和服务商限制仍然由上游 Emby 决定。

## 工作方式

```mermaid
flowchart LR
    A[手机 / 电视 / Emby 客户端] -->|58443| B[Relay Desk VPS]
    B --> C[节点 1 Emby]
    B --> D[节点 2 Emby]
    B --> E[节点 3 Emby]
    F[管理浏览器] -->|58442| G[Relay Desk 面板]
    G --> B
```

客户端只连接 VPS。Relay Desk 根据节点编号把请求转发到对应的 Emby 上游。

## 主要功能

- Web 管理面板，适合手机浏览器操作
- SQLite 保存节点和流量记录
- 添加、暂停、启用、删除多个 Emby 节点
- 节点健康检查和响应延迟显示
- 反代 Emby API、图片、字幕和视频流
- 支持 Range 请求，拖动进度条可以继续播放
- 支持上游跳转和持续流式传输
- 统计今日流量、本月流量和请求量
- Basic Auth 保护管理面板
- SHA256 校验二进制升级包
- 更新失败自动尝试回滚
- 支持备份、恢复和卸载

## 一键安装

准备一台可以访问互联网的 Linux VPS，使用 root 执行：

```bash
bash <(curl -fsSL https://github.com/svendou/emby-panel-lite/releases/latest/download/relay-desk.sh)
```

无参数运行会打开管理菜单。选择 `1` 完成安装或更新。

菜单包含以下操作：

```text
1  安装或更新
2  启动服务
3  停止服务
4  重启服务
5  查看状态
6  查看日志
7  备份 SQLite
8  恢复 SQLite
9  卸载并保留数据
10 卸载并删除全部数据
0  退出
```

需要直接安装时，可以使用：

```bash
bash <(curl -fsSL https://github.com/svendou/emby-panel-lite/releases/latest/download/relay-desk.sh) install
```

服务器有多个公网 IP 时，可以显式指定公网地址：

```bash
PUBLIC_HOST=你的服务器IP PANEL_PORT=58442 PROXY_PORT=58443 \
bash <(curl -fsSL https://github.com/svendou/emby-panel-lite/releases/latest/download/relay-desk.sh) install
```

脚本会自动完成二进制下载、SHA256 校验、SQLite 目录创建、systemd 服务创建和开机启动。

## 安装完成后

管理面板默认地址：

```text
http://你的服务器IP:58442
```

查看面板账号和随机密码：

```bash
cat /etc/relay-desk/relay-desk.env
```

公共影视代理入口：

```text
http://你的服务器IP:58443
```

## 添加第一个节点

打开面板后选择“添加节点”，填写：

- 节点名称，例如 `主线路`
- 上游 Emby 地址，例如 `https://emby.example.com`
- 入口模式
- 公开端口，公共模式通常填写 `58443`

上游地址需要使用 `https://`。

### 全量反代

适合需要完整访问 Emby API、海报、字幕和视频的节点。

```text
http://你的服务器IP:58443/proxy/节点ID
```

### 路径入口

适合把不同上游放在同一个公共端口下。

```text
http://你的服务器IP:58443/wfc/节点ID
```

### 独立端口

适合客户端对固定端口兼容性更好的情况。比如节点端口填写 `59001`：

```text
http://你的服务器IP:59001
```

独立端口不能和面板端口 `58442`、公共代理端口 `58443` 重复。新增独立端口后，还需要在云安全组放行对应 TCP 端口。

面板会返回每个节点的完整公开地址，客户端配置时以面板显示的地址为准。

## 手机和电视怎么填

在 Emby 客户端或播放器中，把服务器地址填写为面板生成的公开地址。

例如：

```text
http://你的服务器IP:58443/proxy/1
```

Emby 用户名和密码仍然使用上游 Emby 的账号。Relay Desk 只负责网络转发和节点管理，不会替代 Emby 的登录系统。

## 流量怎么算

视频经过 VPS 时，VPS 会产生对应的出站流量。Relay Desk 会记录实际代理响应的字节数，面板显示的流量用于管理和估算。

实际计费仍以 VPS 服务商的流量规则为准。拖动进度条、重复播放和多设备同时观看都会增加流量。

## 安全组和防火墙

建议开放：

- `58442/TCP`，管理面板，建议只允许自己的 IP
- `58443/TCP`，公共影视代理，需要对手机和电视开放
- 独立端口模式使用的 TCP 端口
- `22/TCP`，SSH，建议限制来源 IP

`8788` 不需要开放。

## HTTPS 说明

没有域名时可以使用 HTTP 加 VPS IP。客户端信任的 HTTPS 通常需要域名和受信任证书。

Relay Desk 支持通过以下环境变量加载证书：

```text
TLS_CERT_FILE=/path/to/fullchain.pem
TLS_KEY_FILE=/path/to/privkey.pem
```

也可以在 Relay Desk 前面使用已经配置证书的 Nginx 或 Caddy。

## 常用管理命令

```bash
# 打开交互菜单
bash <(curl -fsSL https://github.com/svendou/emby-panel-lite/releases/latest/download/relay-desk.sh)

# 更新到最新版本
bash <(curl -fsSL https://github.com/svendou/emby-panel-lite/releases/latest/download/relay-desk.sh) update

# 查看服务状态
bash <(curl -fsSL https://github.com/svendou/emby-panel-lite/releases/latest/download/relay-desk.sh) status

# 查看实时日志
bash <(curl -fsSL https://github.com/svendou/emby-panel-lite/releases/latest/download/relay-desk.sh) logs
```

程序目录：

```text
/opt/emby-panel-lite
```

SQLite 数据库：

```text
/opt/emby-panel-lite/data/emby-panel.db
```

服务配置：

```text
/etc/relay-desk/relay-desk.env
```

## 常见问题

### 没有域名能不能用

可以使用 VPS IP 和 HTTP。需要客户端信任的 HTTPS 时，准备域名证书。

### 播放时报 403 怎么办

先确认上游 Emby 账号可以直接播放该视频，再检查 VPS 是否可以访问上游。上游返回的权限错误会继续传递给客户端。

### 不同播放源怎么处理

每个播放源添加为一个独立节点。播放时使用对应节点显示的公开地址。

### 多个设备同时看会不会占用 VPS 流量

会。视频经过 VPS 转发，观看设备越多，VPS 出站流量越高。

### 卸载会不会删除视频文件

Relay Desk 只管理代理配置和 SQLite 数据，不会删除上游 Emby 的媒体文件。普通卸载保留 SQLite 数据，清除数据卸载才会删除本机程序、配置和数据。
