# OpenClaw Integration Notes

This repo uses OpenClaw as Discord-facing operator shell, but keeps Kubernetes access in watcher service.

## Environment

- `GEMINI_API_KEY`
- `GEMINI_PRIMARY_MODEL=gemini-3.1-flash-lite`
- `GEMINI_ESCALATION_MODEL=gemini-3.5-flash`
- `WATCHER_BASE_URL=http://watcher:8080`
- `OPENCLAW_DISCORD_TOKEN`
- `OPENCLAW_DISCORD_DM_POLICY=pairing`
- `OPENCLAW_DISCORD_ALLOW_FROM=<your-discord-user-id>`

## Recommended OpenClaw wiring

- register HTTP tools that map to watcher endpoints
- set system prompt from `system-prompt.md`
- keep Discord access allowlisted
- avoid shell/file tools in operator session
- if OpenClaw supports per-session sandboxing, do not use unrestricted `main` session for bot traffic

## Model routing

- default: `gemini-3.1-flash-lite`
- incident deep-dive: `gemini-3.5-flash`
- keep low thinking budget for routine summaries
