# GDPR self-service: data export and account deletion

Issue #118. Two routes, registered by `routes.RegisterGDPR`, both acting on the
signed-in agent's own account (no user id in the request; an admin
impersonation token works, which is how an emailed request is served):

- `GET /api/gdpr/export` — one JSON download of everything held about the agent.
- `POST /api/gdpr/delete` — `{"confirm": "<username>", "deletePlugins": true}`.
  `confirm` is the username, or the email for an account without one.
  `deletePlugins` must be literally `true` if the agent authors any IITC plugin.
  Errors: `400 confirm_mismatch`, `400 plugins_not_acknowledged`,
  `400 invalid_body`, `500 delete_failed` (rolled back).
  Success: `{"deleted":true,"pluginsDeleted":N,"nl1331KeysDeleted":N,"mediagress":{"playersDeleted":N,"mediasAnonymised":N,"uploadsDeleted":N}}`.

Code: [internal/gdpr](../internal/gdpr), [internal/routes/gdpr.go](../internal/routes/gdpr.go).

## Deletion matrix

Everything runs in one transaction; any failure rolls it all back. Only a
failure of PocketBase's post-commit file removal is tolerated (logged by user
id, still `200`), because by then the rows are gone.

| Data | On delete |
| --- | --- |
| `users` record | deleted last |
| `_externalAuths`, `_authOrigins` | removed by PocketBase with the user |
| tokens | invalid once the record is gone |
| `user_badges` | deleted |
| `iitc_tokens` | deleted |
| `iitc_plugins` authored (+ versions, icon, files) | deleted, only with `deletePlugins: true` |
| `players` where `user` = the agent | deleted (after the links below are cleared) |
| `medias` where `player` is one of theirs | **kept**; `uploader_ign` = `UNKNOWN`, `uploader_faction` = `MACHINA`, `player` cleared, `$.inInventory` removed from `original_data` (no `updated` stamp) |
| `media_uploads` where `player` is one of theirs | deleted (renaming would collide on the unique `(media_url_id, uploader_ign)` index) |
| `bug_reports` by the agent | deleted, together with **everyone's** comments/upvotes on them |
| `bug_comments`, `bug_upvotes` by the agent elsewhere | deleted |
| `user_nl_keys_owned` (legacy NL-1331 keys; no code references it) | deleted before the user: its `user` relation is required and does **not** cascade, so it blocks the account delete otherwise. Counted as `nl1331KeysDeleted`. |
| `medias` / `media_uploads` matched only by nickname | **untouched** — see below |
| other users' `iitc_plugins.access`, `email_campaigns.targeting` | dangling user ids left as is |
| `_logs`, backups, Telegram, Mailjet, Cloudflare | not deletable here; see retention below |

**Mediagress is matched only through `players.user`** (set by the verification
flow). `uploader_ign` is self-asserted on an unauthenticated route, so a
nickname match proves nothing. An unverified agent's Mediagress rows are not
touched; they are handled manually on request (help@ingress.plus): find the
rows by nickname, then run the same scrub (`UNKNOWN` / `MACHINA`, delete their
`media_uploads`).

Anonymised discoveries count under `UNKNOWN` in the contributor statistics
(the existing scrub convention); `players.ClaimHistory` refuses to claim it.

Skipping rules: only `bug_reports`, `bug_comments`, `bug_upvotes`,
`user_nl_keys_owned` and `nl1331_keys` may be absent (unused or legacy). Any
other missing collection fails the request. The "comments/upvotes on my
reports" step is skipped when `bug_reports` itself is missing.

## Export

Explicit field allowlist per collection; nothing is serialised from a record
wholesale. `nl1331.keysOwned` lists the legacy portal keys with the portal name
resolved. `media_uploads.agent_guid_hashed` is exported only when non-empty.
Never exported: password / `tokenKey`, `iitc_tokens.token_hash`,
`iitc_plugins.access`, `review_notes` on plugins and versions, other agents'
comments on the agent's reports. Files are listed by name, not embedded.
Headers: `Content-Disposition: attachment; filename="ingress-plus-export-<date>.json"`,
`Cache-Control: private, no-store`, `Vary: Authorization`, `X-Content-Type-Options: nosniff`.

## Manual steps in the PocketBase admin UI (not in git)

Checked against the live schema (read-only) on 2026-12-19.

1. **Rate limits**: production already has rate limiting enabled with
   `CF-Connecting-IP` as the trusted proxy header; the only rule today is
   `POST /api/mu-calc`. Add two rules: `GET /api/gdpr/export` and
   `POST /api/gdpr/delete` (audience: authenticated).
2. **Relations**: nothing to change. The live constraints are what the code and
   tests assume: `bug_reports.reporter`, `bug_comments.user` and
   `user_nl_keys_owned.user` are required without cascade (the code deletes
   those rows first); `players.user`, `medias.player` and `media_uploads.player`
   are optional without cascade (the code clears/deletes them before the
   players go). Re-check this if a new collection gets a relation to `users`:
   a required non-cascading one blocks account deletion until this package
   deletes its rows too.
3. **`users` deleteRule stays locked** (superusers only); the Go route is the
   only self-service path.
4. **Retention**: `_logs` are kept 3 days and backups 7 days (as stated on the
   privacy page), so deleted data can persist in backups for up to a week.
5. No schema changes are required.
