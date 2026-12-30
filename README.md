# Relay Desk

一个面向 Emby 多节点反代的轻量管理面板。

## 技术选择

- 前端使用 Vue 3 + Vite，构建后是静态文件
- 后端使用 Go + `modernc.org/sqlite`，编译为单个 Linux 二进制
- SQLite 文件位于 `data/emby-panel.db`
- 管理面板监听 `0.0.0.0:58442`
- 公共播放代理监听 `0.0.0.0:58443`

Vue 构建后由 Go 服务直接提供，运行时不需要 Node.js。

## 本地开发

```bash
cd emby-panel-lite
npm install --prefix frontend
npm run build
npm start
```

浏览器访问 `http://服务器IP:58442`。

前端开发模式：

```bash
npm run dev --prefix frontend
```

## 已实现功能

- 总览页，显示在线节点、本月流量、请求量和平均延迟
- 多节点列表
- 添加节点并保存到 SQLite
- 生成 `/proxy/{节点 ID}` 播放代理路径
- 透传 Emby 的 Range 请求、跳转和流式响应
- 记录代理出站字节数并按天、按月统计
- 每 60 秒检测上游 `/System/Info/Public`，记录在线状态和延迟
- 启停节点
- 删除节点
- 流量概览
- 公网入口和数据存储设置页
- 手机端响应式布局

## 生产部署

管理面板使用 `58442` 端口，公共代理使用独立的 `58443` 端口。客户端使用节点返回的地址，例如：

```text
http://117.72.32.123:58443/proxy/5
```

云服务商安全组需要放行 TCP `58442` 和 `58443`。当前代理端口是 HTTP。需要 HTTPS 时，在前面加一个已经配置证书的 Nginx 或 Caddy，并将代理流量转发到 `127.0.0.1:58443`。

```bash
sudo install -d -m 0755 /opt/emby-panel-lite
sudo cp -r backend package.json /opt/emby-panel-lite/
cd /opt/emby-panel-lite
sudo DATA_DIR=/opt/emby-panel-lite/data PORT=8788 node backend/server.mjs
```

生产服务文件见 `deploy/relay-desk.service`。前端已经构建并嵌入 Go 二进制，部署时不需要运行 Vite 或 Node.js。

## 数据库

所有节点配置写入 SQLite 的 `nodes` 表。设置写入 `settings` 表。数据库使用 WAL 模式，适合单机管理面板和少量并发写入。备份时可以复制以下文件：

```text
data/emby-panel.db
data/emby-panel.db-wal
data/emby-panel.db-shm
```

如果服务已经停止，只需要备份 `emby-panel.db`。
## Docker 部署

项目提供了 Docker 镜像和 Compose 配置。源码推送到 `main` 后，GitHub Actions 会自动构建并发布：

```text
ghcr.io/svendou/emby-panel-lite:latest
```

服务器不需要反复拉取整个 Git 项目，只拉取镜像中发生变化的层：

```bash
cd /opt/emby-panel-lite-docker
mkdir -p data
curl -fsSL https://raw.githubusercontent.com/svendou/emby-panel-lite/main/docker-compose.yml -o docker-compose.yml
docker compose pull
docker compose up -d
```

更新时执行：

```bash
docker compose pull
docker compose up -d --remove-orphans
```

SQLite 数据保存在 `./data`，容器更新不会丢失。面板映射到 `58442`，公共代理映射到 `58443`。云安全组需要放行 TCP `58442` 和 `58443`。

如果 GHCR 镜像是私有的，服务器首次拉取前登录一次：

```bash
echo "$GITHUB_TOKEN" | docker login ghcr.io -u svendou --password-stdin
```

之后更新只需要执行 `docker compose pull && docker compose up -d`。Docker 会复用没有变化的层。

### 可直接使用的 docker-compose.yml 模板

把下面内容保存为 `docker-compose.yml`。首次创建数据目录时，需要让容器用户 `100:101` 拥有写权限：

```yaml
services:
  relay-desk:
    image: ghcr.io/svendou/emby-panel-lite:latest
    container_name: relay-desk
    restart: unless-stopped
    environment:
      DATA_DIR: /data
      LISTEN_ADDR: 0.0.0.0:58442
      PROXY_ADDR: 0.0.0.0:58443
      PUBLIC_BASE_URL: http://你的服务器IP:58443
    ports:
      - "58442:58442"
      - "58443:58443"
    volumes:
      - ./data:/data
    healthcheck:
      test: ["CMD", "wget", "-qO-", "http://127.0.0.1:58442/api/health"]
      interval: 30s
      timeout: 5s
      retries: 3
      start_period: 10s
```

启动命令：

```bash
mkdir -p data
sudo chown -R 100:101 data
docker compose pull
docker compose up -d
docker compose ps
```

以后更新只需要：

```bash
docker compose pull
docker compose up -d --remove-orphans
```

如果需要从源码本地构建，把 `image:` 换成 `build: .`，然后执行 `docker compose up -d --build`。

## 二进制管理脚本

Release 会提供 `relay-desk-linux-amd64`、`relay-desk-linux-arm64`、SHA256 文件和管理脚本。脚本不会拉取完整源码：

一键安装可以直接运行下面这一行。脚本会自动识别服务器 IP，并使用面板 `58442` 和影视代理 `58443`。

```bash
bash <(curl -fsSL https://raw.githubusercontent.com/svendou/emby-panel-lite/main/deploy/relay-desk.sh)
```

无参数运行会打开交互菜单。菜单包含安装或更新、启停服务、状态、日志、SQLite 备份与恢复、保留数据卸载、清除数据卸载。

也可以显式指定公网 IP：

```bash
PUBLIC_HOST=你的服务器IP PANEL_PORT=58442 PROXY_PORT=58443 bash <(curl -fsSL https://raw.githubusercontent.com/svendou/emby-panel-lite/main/deploy/relay-desk.sh) install
```

需要无交互执行时可以传入 `install`、`update`、`start`、`stop`、`restart`、`status`、`logs`、`backup`、`restore` 或 `uninstall`。

脚本支持 `install`、`update`、`start`、`stop`、`restart`、`status`、`logs`、`backup`、`restore` 和 `uninstall`。更新会校验 SHA256，保留旧二进制，启动失败时自动回滚。配置保存在 `/etc/relay-desk/relay-desk.env`，SQLite 数据保存在 `/opt/emby-panel-lite/data`。

面板默认启用 Basic Auth，账号密码也保存在 `/etc/relay-desk/relay-desk.env`。面板端口是 `58442`，影视代理端口是 `58443`。没有域名和可信证书时，建议只给自己的 IP 放行 `58442`。需要 HTTPS 时，可以设置 `TLS_CERT_FILE` 和 `TLS_KEY_FILE`，或者在前面使用已经配置证书的 Nginx/Caddy。

节点模式说明如下。`root` 使用 `/proxy/{节点ID}`，`path` 使用 `/wfc/{节点ID}`，`port` 会监听节点填写的独立端口。独立端口不能占用面板端口和公共代理端口。
健康检查接口是 `GET /api/health`，它只返回服务和数据库状态，不需要认证。除该接口外，面板页面和所有管理 API 都要求 Basic Auth。没有域名时可以继续使用 HTTP 加 IP 地址。要让客户端信任 HTTPS，需要域名证书，或者通过 `TLS_CERT_FILE` 和 `TLS_KEY_FILE` 提供证书文件。开启内置 TLS 后，面板和公共代理都会使用 HTTPS。

