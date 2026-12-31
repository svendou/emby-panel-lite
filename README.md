<h1 align="center">Emby Panel Lite</h1>

<p align="center">Manage multiple Emby endpoints and choose direct streaming or VPS relay based on playback quality.</p>

<p align="center"><a href="./README.md">English</a> | <a href="./README.zh-CN.md">简体中文</a></p>

<p align="center"><a href="https://github.com/svendou/emby-panel-lite/releases/latest"><img src="https://img.shields.io/github/v/release/svendou/emby-panel-lite" alt="Latest release"></a> <a href="https://github.com/svendou/emby-panel-lite/actions/workflows/docker-publish.yml"><img src="https://img.shields.io/github/actions/workflow/status/svendou/emby-panel-lite/docker-publish.yml?branch=main" alt="Docker build on main"></a></p>

## Highlights

- Give each node a domain or port and choose direct, full proxy or smart routing.
- Review all routes in Usage. Open Smart routing to compare routes, manage devices and replay a decision in the simulator.
- View [traffic trends](./docs/images/traffic.png) in Beijing time (UTC+8). Today opens first with five-minute intervals. Switch to hourly totals or daily totals for the last seven days.
- In **流量** (Traffic), select a monthly allowance, enter a custom amount in GB or choose unlimited (∞). The allowance only tracks usage and never changes a route.
- Name anonymized networks, set route preferences per node and inspect the last 30 days of time-of-day learning in Device profiles.
- See paused sessions separately. The router learns how often a client reports progress.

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

The gateway chooses a route when it sees an external media URL. After a direct redirect, the panel estimates quality from player reports. It cannot measure the player’s download speed from the source.

## Usage example

Suppose one device finishes three different episodes on the same node, network group, source and bitrate tier. Each direct play scores 60. After the three-minute learning confirmation period for each episode, the next session can qualify at 60 instead of 85. Recorded scores stay unchanged. A completion requires a known duration, at least 90% final position, at least 80% observed coverage and enough reliable samples.

## Quick install

On a Linux amd64 or arm64 host with systemd, run the [release installer](https://github.com/svendou/emby-panel-lite/releases/latest) as root.

```bash
bash <(curl -fsSL https://github.com/svendou/emby-panel-lite/releases/latest/download/emby-panel-lite.sh)
```

Choose **服务管理 → 安装** (Service management → Install). For managed domains, prepare the panel domain and public VPS IPv4 address. Sign in using the address and credentials printed by the installer and change the initial password immediately.

## Quick start

1. Open **添加节点** (Add node) and enter a name and upstream Emby URL.
2. For managed domains, point the node’s A record to the VPS and enter the full hostname, such as `de.tv.example.com`. In IP mode, use a dedicated port.
3. Select **智能分流** (Smart routing) and save. Open **客户端配置** (Client settings) and enter the node address in your player.
4. Play an episode and check **智能分流 → 分流总览** (Smart routing → Overview). A pause report moves the session to **已暂停** (Paused).
5. In **设备画像** (Device profiles) or **决策详情** (Decision details), select **带入模拟器** to test a different scenario without changing playback or learning data.
6. Open **智能分流 → 效果分析** (Routing analysis). Compare seven days of direct and relay scores, then expand a relay group to inspect recent decisions.

## Reading the quality matrix

In **分流总览 → 时段质量**, select a node and media source, then switch between direct and VPS. The default window covers seven calendar days. You can also select 24 hours or 30 days. Select a score to see how many plays were scored and their mean threshold. A dash means no eligible score.

The five time ranges group plays by start time. **当前时段建议** compares the same two-hour slot across the selected days. A direct average of 65 clears a learned threshold of 60. The suggestion describes historical performance. Device settings, network conditions and quick replays can change the actual route. From v0.21.21 the panel keeps up to 100,000 anonymous measurements for 30 days. The first upgrade imports only available snapshots from the last 24 hours.

## Pause, resume and replay

| Player action | What to expect in Smart routing |
| --- | --- |
| Pause and resume | The same play keeps its route and bitrate tier. Paused time adds neither watched time nor stalls. |
| Resume after a clean restart | From v0.21.20, the panel can recover a paused play for 30 minutes from the last pause report. The first valid progress report sets a new baseline. |
| Stop and reopen an unfinished episode | Within 60 seconds, the same device and node favor VPS relay. After that, normal routing applies. |
| Report progress without a confirmed route | **线路未确认** means the panel can estimate playback quality but cannot assign the score to either route. The record stays out of learning. |

Recovery requires the same node, device, item and playback session (`PlaySessionId`). A known change of network, source, rendition or bitrate tier prevents reuse. The panel keeps an anonymous matching key and watched ranges, without storing the raw session ID or stream URL. When possible, **使用记录** (Usage) continues the original row.

If the route remains unconfirmed, check whether the player sent a session ID and whether the service shut down cleanly. A cached direct link may bypass the gateway. The version running **before** shutdown must support recovery.

## Screenshots

All screenshots use simulated data.

![Adding a smart node with a full hostname](./docs/images/add.png)

![24-hour route trends, active playback and paused sessions](./docs/images/diagnostics.png)

![Seven-day routing outcomes and relay groups](./docs/images/analysis.png)

[Device and time-of-day profiles](./docs/images/devices.png) · [Network policies](./docs/images/networks.png) · [Monthly allowance](./docs/images/cost.png)

## Operations

- The monthly traffic card and allowance share one UTC ledger. Deleting a node keeps its monthly usage in the ledger. Trends count completed requests on retained nodes. Legacy hourly totals are shown at hourly resolution. Older UTC day-only amounts are reported separately. Refreshing totals preserves unsaved allowance edits.
- Device simulations use the same cold-start score comparisons as live routing. The decision view rounds the averages for display. A simulation leaves learning data unchanged.
- The included Compose file allows 30 seconds for shutdown. The service gives requests up to 11 seconds to finish and sets a 5-second deadline for saving short-term routing state. A forced stop can lose that state.

- Routing defaults to Beijing time. Set `VIEW_TIME_ZONE` to an IANA name such as `America/New_York` or to `UTC`. The installer reads `/etc/emby-panel-lite/emby-panel-lite.env`. Restart the service and check **设置 → 数据存储** (Settings → Storage). Invalid zones prevent startup. Changing zones keeps confirmed viewing habits and starts fresh time-of-day feedback. Traffic trends use Beijing time and the monthly quota uses UTC.
- Within a smart node, devices on different networks share evidence for the same media source, bitrate tier and time of day. A new device can use verified completions immediately. Each Emby node stays independent, even when two upstreams share a CDN.
- A suspected late stall preserves an established relay score. Repeated or backward range requests can count as retries when older streams stop writing. The panel also checks player progress before reporting a stall.
- The decision view shows the threshold source and device coverage. The router expands a sparse two-hour window to include neighboring slots, then the full day. Device overrides and quick replays stay local.
- Expand playback measurements under Decision details to inspect relay throughput and range restarts. Idle buffers alone do not trigger failures. Seek recovery uses the 75th percentile of up to 32 recent measurements.
- Clean shutdowns preserve unexpired replay and route health evidence. A restart closes open streaming connections.
- Since v0.20.0, repeated failures across multiple devices and titles can favor a healthy relay. Recovery probes test direct playback on new sessions. Group history also adjusts the score advantage required to switch.
- Seven-day results start accumulating with v0.21.0. The window covers today and six previous calendar days in the routing time zone, up to 100,000 anonymized results. Decision snapshots expire after 24 hours. The improvement rate excludes pending, uncertain and isolated outcomes. Relay bytes include only media sent through tracked sessions before archival.
- For a custom HTTPS reverse proxy, preserve the original `Host` including any nonstandard port, set `X-Forwarded-Proto` to `https` and overwrite `X-Real-IP` with the client IP.
- A fixed route in a device profile takes priority over automatic routing on that node for new sessions. Select **自动分流** to restore automatic routing.
- Reopening an unfinished title within 60 seconds after an explicit stop on the same node and device favors VPS relay. After 60 seconds normal routing applies, even following a slow start or failure. Changing source or bitrate tier triggers a fresh decision. A relay failure can temporarily suppress switching. Cached direct links may bypass the gateway.
- After a quick replay on the same network and rendition, a smooth, verified relay session followed by 60 seconds without another replay caps the direct score for routing. The cap is 40 through 15 seconds, 45 through 30 seconds and 50 through 60 seconds. Lower scores stay unchanged. Expand the play to compare measured and effective scores.
- When SenPlayer, Filmly or another client omits playback speed or reports 1×, two consistent progress intervals can establish a faster rate. Routing details show the inferred speed. History distinguishes completion, switching episodes and stopping.
- Set the optional service environment variable `VPS_UPLINK_MBPS` to your upload capacity in Mbps. Without it, the panel reports measured traffic only. See the [routing rules in Chinese](./docs/smart-routing-design.md).
- Back up data and configuration before updating. In-place upgrades from versions earlier than v0.14.0 are unsupported.

## Support

Report the version, player and reproduction steps in [GitHub Issues](https://github.com/svendou/emby-panel-lite/issues). Remove tokens, private URLs and account details first.

## Star History

The chart loads a third-party SVG from Star History for the public repository `svendou/emby-panel-lite`.

[![Star History](https://api.star-history.com/svg?repos=svendou%2Femby-panel-lite&type=Date)](https://star-history.com/#svendou/emby-panel-lite&Date)
