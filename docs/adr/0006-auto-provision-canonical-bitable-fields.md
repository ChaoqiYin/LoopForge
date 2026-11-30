# 0006. Auto-provision canonical Bitable fields on channel binding

- Status: Accepted
- Date: 2026-11-30
- Deciders: LoopForge platform
- Related: #1, #2, #4

## Context

The first implementation exposed a manual field-mapping form: an operator
typed the external Bitable column name for every internal semantic field
(`business_key`, `title`, `status`, …). That repeated knowledge the platform
already owns, slowed the first connection, and let a partially filled mapping
reach sync. The requirement document assumed configurable mapping because
teams are expected to bring differently shaped tables, but in practice the
platform can own the canonical schema and write it into the table.

Two constraints shaped the decision:

- An existing table may already contain columns the team uses, and silently
  renaming or deleting them would destroy their data and automations.
- The Bitable API cannot make a synced (read-only) table editable, so any
  write can fail with a platform error that must be shown to the operator.

## Decision

The canonical Work Item field set is code-defined in `internal/domain`, with
the default display names (业务唯一键, 标题, 外部业务状态, 描述, 优先级, 负责人,
验收标准, 关联仓库, 外部链接).

Binding a Management Connection works in two explicit steps:

- **Preview** (`GET /api/work-management/connections/:id/fields/preview`)
  lists the external table's fields and compares them by exact display name.
  Each canonical field is reported as `reuse` (a same-named field exists) or
  `create` (missing). The response says whether anything needs provisioning.
- **Provision** (`POST /api/work-management/connections/:id/fields/provision`)
  creates only the missing canonical fields as Bitable text fields, reuses
  same-named fields, and then persists the resulting field mappings.

Provisioning never renames, retypes or deletes an existing field, and ignores
non-canonical columns. A synced table rejects creation; the platform error is
returned as-is and the connection stays not ready.

The sync endpoint refuses to start while no mappings exist and returns
`409 Conflict` with a pointer to schema initialization. The manual
field-mapping endpoint stays for API compatibility but the system
configuration page no longer renders it.

## Consequences

- First-time binding is two clicks: preview, confirm. Operators no longer
  retype names the platform already knows.
- A table whose columns use different names keeps those columns and gains a
  canonical column beside them. To reuse existing data, the operator renames
  columns to canonical names before provisioning; this is the deliberate
  price of never touching existing columns.
- Adding a canonical field in a future release needs no SQL migration: the
  code list changes and the operator runs preview/provision again.
- Read-only synced tables cannot be provisioned. The operator must fix the
  source table or point the connection at an editable one.
- Field type changes after provisioning are still detected by connection
  validation; automatic writeback pauses on type changes.
- Tests cover preview reuse/create classification, idempotent provisioning,
  the sync guard, and the HTTP surface through a fake Bitable boundary.

## Alternatives considered

- **Rename existing fields to canonical names:** destructive; breaks
  formulas, views and automations that reference the old name.
- **Hardcode a deployment-specific column set:** conflicts with the
  community-repository rule that private deployment details stay out of the
  repository.
- **Keep manual mapping only:** rejected by the product decision; the table
  should be brought to the platform's schema, not the reverse.
- **Auto-provision without confirmation:** writes to an external system are
  outward-facing and hard to reverse; preview keeps the operator in control.
