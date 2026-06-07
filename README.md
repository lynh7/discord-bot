# homelab-discord-bot

A Go Discord bot that reports on your Kubernetes cluster's health via slash commands, message commands, and a daily scheduled report. Integrates with VictoriaMetrics and Alertmanager.

## Features

| Command | What it shows |
|---------|--------------|
| `/status` or `status now` | Full report: metrics + nodes + pods + alerts |
| `/nodes` or `!nodes` | Node ready state, CPU/mem usage, temperatures |
| `/pods` or `!pods` | Pod counts by namespace, failures, restarts, PV status |
| `/alerts` or `!alerts` | Firing Alertmanager alerts with severity and duration |
| Daily cron | Full `/status` report posted to a channel |

### Metrics collected

- ✅ CPU usage (cluster-wide %)
- ✅ Memory usage (%)
- ✅ Disk usage (root filesystem %)
- ✅ Node temperatures (hwmon via node_exporter)
- ✅ Ready node count
- ✅ Pod counts by namespace
- ✅ Restart count (last 24 h via container status)
- ✅ Failed pods
- ✅ Certificate expiry (via `x509_cert_expiry` or cert-manager Prometheus metrics)
- ✅ PersistentVolume state
- ✅ Top 5 CPU consumers (pods)
- ✅ Top 5 memory consumers (pods)

---

## Quick start

### 1. Build & push the image

```bash
docker build -t ghcr.io/yourusername/homelab-discord-bot:0.1.0 .
docker push ghcr.io/yourusername/homelab-discord-bot:0.1.0
```

### 2. Create your Discord bot

1. Go to https://discord.com/developers/applications → **New Application**
2. **Bot** tab → copy the token
3. **OAuth2 → URL Generator** → scopes: `bot`, `applications.commands`; permissions: `Send Messages`, `Embed Links`
4. Invite to your server, note the **Guild ID** (Server Settings → right-click server → Copy ID)
5. Create or note the **Channel ID** for scheduled reports

### 3. Deploy with Helm

#### Option A — inline secrets (dev only, never commit)

```bash
helm upgrade --install homelab-discord-bot ./helm/homelab-discord-bot \
  --namespace monitoring --create-namespace \
  --set discord.token="Bot YOUR_TOKEN_HERE" \
  --set discord.guildId="YOUR_GUILD_ID" \
  --set discord.channelId="YOUR_CHANNEL_ID" \
  --set victoriaMetrics.address="http://victoria-metrics-single-server.monitoring.svc:8428" \
  --set alertmanager.address="http://alertmanager-operated.monitoring.svc:9093"
```

#### Option B — ESO / Infisical (recommended for homelab GitOps)

```bash
# values-prod.yaml
externalSecrets:
  enabled: true
  secretStoreName: "infisical-secret-store"
  secretStoreKind: "ClusterSecretStore"
  remoteKeys:
    DISCORD_TOKEN: "HOMELAB_BOT_DISCORD_TOKEN"
    DISCORD_GUILD_ID: "HOMELAB_BOT_DISCORD_GUILD_ID"
    DISCORD_CHANNEL_ID: "HOMELAB_BOT_DISCORD_CHANNEL_ID"
```

```bash
helm upgrade --install homelab-discord-bot ./helm/homelab-discord-bot \
  -f values-prod.yaml \
  --namespace monitoring --create-namespace
```

---

## Configuration reference

| Value | Default | Description |
|-------|---------|-------------|
| `discord.token` | `""` | Discord bot token (required unless ESO enabled) |
| `discord.guildId` | `""` | Guild ID for command registration (blank = global) |
| `discord.channelId` | `""` | Channel for daily reports |
| `victoriaMetrics.address` | `http://victoria-metrics-single-server...` | VictoriaMetrics base URL |
| `alertmanager.address` | `http://alertmanager...` | Alertmanager base URL |
| `report.schedule` | `0 8 * * *` | Cron schedule for daily report (UTC) |
| `externalSecrets.enabled` | `false` | Use ESO ExternalSecret instead of plain Secret |
| `resources.requests.memory` | `64Mi` | Pod memory request |

---

## RBAC

The chart creates a `ClusterRole` with **read-only** access to:

- `nodes`, `pods`, `persistentvolumes`, `persistentvolumeclaims`, `namespaces` (core)
- `nodes`, `pods` (metrics.k8s.io — requires Metrics Server)
- `certificates` (cert-manager.io — for cert expiry)

No write permissions anywhere.

---

## Architecture

```
Discord Gateway (WebSocket)
        │
        ▼
  ┌─────────────┐    slash commands / message commands
  │  discord/bot │◄──────────────────────────────────────
  └──────┬──────┘
         │
    ┌────┴───────────────────────────┐
    │                                │
    ▼                                ▼
k8s/client.go                 metrics/victoria.go
(in-cluster RBAC)            (PromQL → /api/v1/query)
    │                                │
    │                         alertmanager/client.go
    │                         (/api/v2/alerts)
    │
    └── report/scheduler.go (cron)
              │
              └─► SendReport(channelID) → Discord embed
```

---

## Development

```bash
export DISCORD_TOKEN="Bot xxxx"
export DISCORD_GUILD_ID="111"
export DISCORD_CHANNEL_ID="222"
export VICTORIA_METRICS_ADDRESS="http://localhost:8428"
export ALERTMANAGER_ADDRESS="http://localhost:9093"
export KUBECONFIG="$HOME/.kube/config"

go run ./cmd/bot
```

To run against your homelab cluster from your workstation, just set `KUBECONFIG` — the bot auto-detects whether it's running in-cluster or with a kubeconfig.

---

## Prometheus queries used

| Metric | PromQL |
|--------|--------|
| CPU % | `100 - (avg(rate(node_cpu_seconds_total{mode="idle"}[5m])) * 100)` |
| Memory % | `(1 - (node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes)) * 100` |
| Disk % | `(1 - (node_filesystem_avail_bytes{mountpoint="/"} / node_filesystem_size_bytes{mountpoint="/"})) * 100` |
| Node temps | `avg by (instance) (node_hwmon_temp_celsius{chip=~".*coretemp.*",sensor="temp1"})` |
| Top CPU pods | `topk(5, sum by (namespace, pod) (rate(container_cpu_usage_seconds_total{container!=""}[5m])))` |
| Top Mem pods | `topk(5, sum by (namespace, pod) (container_memory_working_set_bytes{container!=""}))` |
| Cert expiry | `(x509_cert_expiry - time()) / 86400` |
