# Kubernetes Operator Agent Scaffold

Scaffold for Raspberry Pi 4 hosted operator stack:

- `watcher`: read-only Kubernetes watcher and summary API
- `openclaw`: operator chat/runtime container
- `data`: local state files for dedupe and audit-friendly snapshots
- `configs/openclaw`: system prompt and tool contracts
- `k8s/rbac`: minimal-permission Kubernetes service account manifests

## Goals

- Keep Kubernetes access minimal
- Keep Gemini usage cheap
- Send cluster alerts/status to Discord
- Keep OpenClaw away from raw cluster credentials when possible

## Layout

- `docker-compose.yml`: local stack for Pi 4
- `.env.example`: required environment variables
- `services/watcher`: Python watcher service
- `data`: runtime files mounted into containers
- `configs/openclaw`: prompt and integration notes
- `k8s/rbac`: starter RBAC manifests

## Design

`watcher` talks to Kubernetes API with read-only credentials. It stores compact in-memory state, exposes HTTP endpoints, and pushes Discord heartbeats/alerts.

`openclaw` should query `watcher` over internal Docker network instead of talking to Kubernetes directly. Gemini should receive compact summaries, not raw events/logs.

## Bring Up

1. Copy `.env.example` to `.env`.
2. Fill Gemini, Discord, and Kubernetes settings.
3. Review `k8s/rbac/read-only-watcher.yaml`.
4. Start stack with `docker compose up --build -d`.
5. Wire OpenClaw tools to `watcher` endpoints described in `configs/openclaw/tool-contracts.md`.
6. In OpenClaw, set primary model to `gemini-3.1-flash-lite` and escalation model to `gemini-3.5-flash`.

## Watcher Endpoints

- `GET /healthz`
- `GET /summary`
- `GET /incidents`
- `GET /namespaces/{namespace}`

## Current Alert Rules

- pod in `CrashLoopBackOff`
- restart count above `WATCHER_RESTART_THRESHOLD`
- pod stuck `Pending`
- node not `Ready`

## Safety Notes

- No Kubernetes write verbs in default RBAC
- No access to `secrets`
- No raw pod logs sent to Gemini by default
- No auto-remediation in initial scaffold

## Next Steps

- Replace placeholder OpenClaw image/config if your chosen release expects different env names
- Add Discord approval flow before any future write action
- Add persistent store if you want incident history beyond process memory
- Add second, separate service account if you later want tightly scoped patch actions
