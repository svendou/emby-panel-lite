<h1 align="center">Emby Panel Lite</h1>

<p align="center">Give one Emby server a direct address and a VPS relay address. Switch in your player when needed.</p>

<p align="center"><a href="./README.md">English</a> | <a href="./README.zh-CN.md">简体中文</a></p>

<p align="center"><a href="https://github.com/svendou/emby-panel-lite/releases/latest"><img src="https://img.shields.io/github/v/release/svendou/emby-panel-lite" alt="Latest release"></a> <a href="https://github.com/svendou/emby-panel-lite/actions/workflows/docker-publish.yml"><img src="https://img.shields.io/github/actions/workflow/status/svendou/emby-panel-lite/docker-publish.yml?branch=main" alt="Docker build on main"></a></p>

## Highlights

- Configure either or both addresses on one node. Both use the same upstream and Emby account.
- Review clients, playback modes, media routes and status for the last 24 hours in **使用记录** (Usage).
- Managed Nginx sites can serve HTTP/3 alongside TCP when QUIC is available.
- View [traffic trends](./docs/images/traffic.png) in Beijing time (UTC+8). Today opens first with five-minute intervals. Switch to hourly totals or daily totals for the last seven days.
- In **流量** (Traffic), select a monthly allowance, enter a custom amount in GiB or choose unlimited (∞). The allowance only tracks usage and never changes a route.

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

Save `direct.example.com` and `vps.example.com` in the player. Start with the direct address. If playback buffers, stop, select the VPS address and reopen the title. Some players merge entries with the same Emby server ID. In that case, edit the saved address. Changing the route does not reduce the source bitrate.

## Quick install

On a Linux amd64 or arm64 host with systemd, run the [release installer](https://github.com/svendou/emby-panel-lite/releases/latest) as root.

```bash
bash <(curl -fsSL https://github.com/svendou/emby-panel-lite/releases/latest/download/emby-panel-lite.sh)
```

Choose **服务管理 → 安装** (Service management → Install). For managed domains, prepare the panel domain and public VPS IPv4 address. Sign in using the address and credentials printed by the installer and change the initial password immediately.

## Quick start

1. Open **添加节点** (Add node) and enter a name and upstream Emby URL.
2. For managed domains, point both A records to the VPS and enter the full hostnames under **直连** and **VPS 中转**. In IP mode, choose distinct ports. Leave either field blank for a single entry.
3. Save the node. Open **客户端配置**, select each address and copy it into your player. Use the same Emby account for both.
4. Check the actual media route in **使用记录**. The **流量** page counts gateway response bytes by entry starting at upgrade. Downloads straight from a CDN are invisible to the gateway. Earlier totals remain on the node.

**Upgrading to v0.21.23** removes scheduled routing and clears saved windows. Scheduled and former smart entries keep their addresses and become direct. Fixed direct and VPS entries retain their modes. Add the second address manually. No automatic switching occurs.

## HTTP/3 and QUIC

Managed setup and updates through the new installer check Nginx for `--with-http_v3_module`. If available and UDP 443 is free, the panel and managed media domains serve HTTP/3 alongside TCP HTTPS. TCP remains available if the module is missing, the port is occupied or validation fails. For custom proxies and Docker, configure HTTP/3 on the external gateway.

Allow UDP 443 in your firewall and cloud security group. Keep TCP 443 and TCP 80 for certificate validation. Test the hostname from an external network with an HTTP/3-enabled curl build. Alt-Svc alone only advertises support. Direct media connections depend on the media source.

```bash
curl --http3-only -I https://panel.example.com/
```

## Screenshots

Screenshots use simulated data.

![Today, month and lifetime traffic](./docs/images/overview.png)

![Direct and VPS addresses](./docs/images/diagnostics.png)

![Copy and check the VPS address](./docs/images/editor.png)

![Configure both hostnames on one node](./docs/images/add.png)

## Operations

- Playback history defaults to Beijing time. Set `VIEW_TIME_ZONE` to an IANA time zone or `UTC` and restart. [Entry design and version history in Chinese](./docs/smart-routing-design.md)
- From v0.21.24, the dashboard and each node show today, this month and lifetime traffic in binary units (1 GiB = 1,073,741,824 bytes). Days and months start at midnight Beijing time. The allowance keeps its previous numeric value. Open responses settle about every five seconds and on close. Each response with data counts once, at its first write.
- Today and lifetime cover retained nodes. Monthly usage and the allowance also include deleted nodes. The panel shows any unassigned difference. On upgrade, the panel recovers the first eight hours from available records. Old UTC day totals that cannot be split yield a lower bound (≥). Deleted details cannot be reconstructed.
- For a custom HTTPS reverse proxy, preserve the original `Host` including any nonstandard port, set `X-Forwarded-Proto` to `https` and overwrite `X-Real-IP` with the client IP.
- Back up data and configuration before updating. In-place upgrades from versions earlier than v0.14.0 are unsupported.

## Support

Report the version, player and reproduction steps in [GitHub Issues](https://github.com/svendou/emby-panel-lite/issues). Remove tokens, private URLs and account details first.

## Star History

The chart loads a third-party SVG from Star History for the public repository `svendou/emby-panel-lite`.

[![Star History](https://api.star-history.com/svg?repos=svendou%2Femby-panel-lite&type=Date)](https://star-history.com/#svendou/emby-panel-lite&Date)
