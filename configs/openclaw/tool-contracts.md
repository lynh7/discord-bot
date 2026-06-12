# Watcher Tool Contracts

OpenClaw should call watcher over internal Docker network at `WATCHER_BASE_URL`.

## Tools

### `get_cluster_summary`

- Method: `GET`
- Path: `/summary`
- Use when: user asks overall health, heartbeat, or "anything wrong?"

Example response:

```json
{
  "cluster": "homeserver",
  "updated_at": "2026-06-12T10:00:00+00:00",
  "summary": {
    "nodes_total": 3,
    "nodes_ready": 3,
    "pods_total": 48,
    "pods_unhealthy": 1,
    "incidents_open": 2,
    "kubernetes_connected": true
  }
}
```

### `get_recent_incidents`

- Method: `GET`
- Path: `/incidents`
- Use when: user asks failures, alerts, unstable workloads

### `get_namespace_health`

- Method: `GET`
- Path: `/namespaces/{namespace}`
- Use when: user asks about one namespace

## Future write tools

Do not add by default.

If later needed, create separate service and credentials for actions like:

- `restart_deployment`
- `scale_deployment`

Those tools should require:

- explicit Discord approval
- audit log entry
- namespace allowlist
- workload allowlist
