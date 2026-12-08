# Notification providers (go-uptime-kuma-client)

Upstream reference: `.scratch/uptime-kuma` is a git checkout of Uptime Kuma at
the 3.x tag pinned in `.github/workflows/ci.yml`
(`git -C .scratch/uptime-kuma describe --tags`); read the 2.x side at the 2.x
tag pinned there with `git -C .scratch/uptime-kuma show <tag>:<path>`. If the
checkout is not available, do not report an upstream mismatch you cannot
verify; list it as an open question instead.

Find the provider by its `name = "…"` in `server/notification-providers/*.js`
and its form through the key in `src/components/notifications/index.js`; the
file names follow neither the provider name nor each other (`aliyun-sms.js`
has `name = "AliyunSMS"`, its form is `AliyunSms.vue`). Check the Go doc
comments against that source. See CLAUDE.md, Working with Notifications.

- [high] `Type()` returns exactly the provider `name` Uptime Kuma dispatches on,
  whatever its casing. A mismatch only fails once an alert fires, and
  `marshalJSON` writes `Type()` over the stored type, so a read-modify-write
  breaks a working notification.
- [high] Every JSON tag matches the upstream config key exactly (case included).
- [high] For a new provider, or a new or changed secret field (password, token,
  API key, webhook secret, client key), the secret is masked in `String()`:
  copy the details, set the field to `"***"` when it is not empty, then format
  with `formatNotification` (see `notification_kwtsms.go`). Most existing
  providers do not mask yet, a known gap: do not report them unless the change
  touches their `String()` or their secret fields.
- [medium] For a new or changed field, `omitempty` agrees with upstream (do not
  ask to change the wire behavior of unchanged fields): required fields carry no
  `omitempty`; optional fields without a form default use `omitempty` (or a
  pointer) so an unset value is not persisted as an empty string. A pointer must
  be justified by a real difference between absent and zero, or by round-trip
  faithfulness, and the doc must not claim more than upstream does.
- [medium] Doc comments state server behavior that upstream actually implements:
  defaults, trimming/normalization, validation, what is sent where. A provider
  or field existing on only one server line is documented as such ("new in
  Uptime Kuma 3.0").
- [medium] A provider file follows the sibling pattern: `Base` + `<X>Details`,
  `UnmarshalJSON` via `unmarshalTo`, `MarshalJSON` via `marshalJSON`; the
  wrapper's `Type()` delegates to `<X>Details.Type()`, which is a single
  `return "literal"` (any other form escapes
  `TestTypeMatchesUpstreamProviderName`); `String()` is
  `formatNotification(Base, false)` plus `formatNotification(details, true)`.
  When the upstream name's casing looks wrong, a `Note:` comment on `Type()`
  warns against "fixing" it (see `notification_kwtsms.go`). Exempt:
  `notification_base.go` and `notification_generic.go`, whose `Type()` returns
  the stored type, and the shared `helpers.go`.
- [medium] Removing, renaming or retyping an exported identifier without a
  `Deprecated:` path is a breaking change for callers: report it as a behavior
  change and ask for a deprecation or a `!` in the commit title.
- [low] For a new or changed field, a secret's doc comment says it is a secret
  (as `KwtSMSDetails.Password` does: "It is a secret"). Do not ask for this in
  unchanged code.
