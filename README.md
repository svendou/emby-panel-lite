<h1 align="center">Emby Panel Lite</h1>

<p align="center">Manage multiple Emby endpoints and schedule VPS relay by weekday and time.</p>

<p align="center"><a href="./README.md">English</a> | <a href="./README.zh-CN.md">简体中文</a></p>

<p align="center"><a href="https://github.com/svendou/emby-panel-lite/releases/latest"><img src="https://img.shields.io/github/v/release/svendou/emby-panel-lite" alt="Latest release"></a> <a href="https://github.com/svendou/emby-panel-lite/actions/workflows/docker-publish.yml"><img src="https://img.shields.io/github/actions/workflow/status/svendou/emby-panel-lite/docker-publish.yml?branch=main" alt="Docker build on main"></a></p>

## Highlights

- Choose a domain or port for each node and select direct, full proxy or scheduled routing.
- Review clients, playback modes, media routes and status for the last 24 hours in **使用记录** (Usage).
- Managed Nginx sites can serve HTTP/3 alongside TCP when QUIC is available.
- View [traffic trends](./docs/images/traffic.png) in Beijing time (UTC+8). Today opens first with five-minute intervals. Switch to hourly totals or daily totals for the last seven days.
- In **流量** (Traffic), select a monthly allowance, enter a custom amount in GB or choose unlimited (∞). The allowance only tracks usage and never changes a route.

## Architecture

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

Direct mode lets the player follow an upstream redirect to the media source. When Emby serves the media itself, bytes still pass through the VPS. Full proxy mode relays media through the VPS.

## Usage example

For weekday evenings, select Monday through Friday and enter 18:30 to 23:00. Relay starts at 18:30 and ends at 23:00. A Friday window from 22:00 to 01:00 also covers the first hour of Saturday.

## Quick install

On a Linux amd64 or arm64 host with systemd, run the [release installer](https://github.com/svendou/emby-panel-lite/releases/latest) as root.

```bash
bash <(curl -fsSL https://github.com/svendou/emby-panel-lite/releases/latest/download/emby-panel-lite.sh)
```

Choose **服务管理 → 安装** (Service management → Install). For managed domains, prepare the panel domain and public VPS IPv4 address. Sign in using the address and credentials printed by the installer and change the initial password immediately.

## Quick start

1. Open **添加节点** (Add node) and enter a name and upstream Emby URL.
2. For managed domains, point the node’s A record to the VPS and enter the full hostname, such as `de.tv.example.com`. In IP mode, use a dedicated port.
3. Select **时段分流** (Scheduled routing) under **播放方式**. Click **添加时段**, choose weekdays, enter start and end times for VPS relay, and save.
4. Open **时段分流** to inspect the weekly timeline. Click **编辑时段** to add or remove windows. Each day supports multiple non-overlapping windows.
5. Copy the address from **客户端配置** into your player. Verify the media route in **使用记录**.

As of v0.21.22, former smart nodes start with an empty schedule and default to direct mode. Fixed routes stay unchanged. Scheduled nodes relay only during configured windows. Scores, network preferences and replays within 60 seconds no longer change routes. The gateway checks each new request. Existing transfers and valid relay links can continue. Cached direct URLs may bypass the gateway.

## HTTP/3 and QUIC

Managed setup and updates through the new installer check Nginx for `--with-http_v3_module`. If available and UDP 443 is free, the panel and managed media domains serve HTTP/3 alongside TCP HTTPS. TCP remains available if the module is missing, the port is occupied or validation fails. For custom proxies and Docker, configure HTTP/3 on the external gateway.

Allow UDP 443 in your firewall and cloud security group. Keep TCP 443 and TCP 80 for certificate validation. Test the hostname from an external network with an HTTP/3-enabled curl build. Alt-Svc alone only advertises support. Direct media connections depend on the media source.

```bash
curl --http3-only -I https://panel.example.com/
```

## Screenshots

Screenshots use simulated data.

![Weekly schedule](./docs/images/diagnostics.png)

![Set VPS windows for one node](./docs/images/editor.png)

![Add a node with a full hostname](./docs/images/add.png)

## Operations

- The default time zone is Beijing time. Set `VIEW_TIME_ZONE` to an IANA time zone or `UTC`. Restart and check **设置 → 数据存储**. Schedules follow local wall time in the selected zone. [Routing design in Chinese](./docs/smart-routing-design.md)
- The monthly traffic card and allowance share one UTC ledger. Deleting a node keeps its monthly usage in the ledger. Trends count completed requests on retained nodes. Legacy hourly totals are shown at hourly resolution. Older UTC day-only amounts are reported separately. Refreshing totals preserves unsaved allowance edits.
- For a custom HTTPS reverse proxy, preserve the original `Host` including any nonstandard port, set `X-Forwarded-Proto` to `https` and overwrite `X-Real-IP` with the client IP.
- Back up data and configuration before updating. In-place upgrades from versions earlier than v0.14.0 are unsupported.

## Support

Report the version, player and reproduction steps in [GitHub Issues](https://github.com/svendou/emby-panel-lite/issues). Remove tokens, private URLs and account details first.

## Star History

The chart loads a third-party SVG from Star History for the public repository `svendou/emby-panel-lite`.

[![Star History](https://api.star-history.com/svg?repos=svendou%2Femby-panel-lite&type=Date)](https://star-history.com/#svendou/emby-panel-lite&Date)
