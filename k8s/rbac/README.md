# RBAC Notes

Default manifest is read-only.

Included:

- `get`
- `list`
- `watch`

Excluded:

- `secrets`
- `configmaps`
- `pods/exec`
- `pods/attach`
- `pods/portforward`
- all write verbs

If later adding action tools, create separate service account and role. Do not expand this read-only account.
