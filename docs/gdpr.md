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
  Success: `{"deleted":true,"pluginsDeleted":N,"mediagress":{"playersDeleted":N,"mediasAnonymised":N,"uploadsDeleted":N}}`.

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

Skipping rules: only the bug-tracker collections may be absent (unused, likely
to be removed). Any other missing collection fails the request.

## Export

Explicit field allowlist per collection; nothing is serialised from a record
wholesale. Never exported: password / `tokenKey`, `iitc_tokens.token_hash`,
`iitc_plugins.access`, `review_notes` on plugins and versions, other agents'
comments on the agent's reports. Files are listed by name, not embedded.
Headers: `Content-Disposition: attachment; filename="ingress-plus-export-<date>.json"`,
`Cache-Control: private, no-store`, `Vary: Authorization`, `X-Content-Type-Options: nosniff`.

## Manual steps in the PocketBase admin UI (not in git)

1. **Rate limits**: enable rate limiting and add rules for `GET /api/gdpr/export`
   and `POST /api/gdpr/delete` (audience: authenticated). Set the trusted proxy
   header to `CF-Connecting-IP` so the limiter sees the real client IP.
2. **Inbound relations onto `users`, `bug_reports`, `players`, `iitc_plugins`,
   `iitc_plugin_versions`**: make sure no *required* relation without cascade
   points at a record this code does not delete first (the delete would fail
   and roll back). `medias.player` / `media_uploads.player` may cascade: the
   links are cleared before the players go.
3. **`users` deleteRule stays locked** (superusers only); the Go route is the
   only self-service path.
4. **Log retention**: keep `_logs` retention short and state it, together with
   backup retention, in the privacy policy — deleted data persists in backups
   until they rotate.
5. No schema changes are required.
