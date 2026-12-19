# GDPR self-service: data export and account deletion

Issue #118. Two routes, registered by `routes.RegisterGDPR`, both acting on the
signed-in agent's own account (no user id in the request; an admin
impersonation token works, which is how an emailed request is served):

- `GET /api/gdpr/export` — a ZIP download of everything held about the agent (see Export).
- `POST /api/gdpr/delete` — `{"confirm": "<username>", "deletePlugins": true}`.
  `confirm` is the username, or the email for an account without one.
  `deletePlugins` must be literally `true` if the agent authors any IITC plugin.
  Errors: `400 confirm_mismatch`, `400 plugins_not_acknowledged`,
  `400 invalid_body`, `500 delete_failed` (rolled back).
  Success: `{"deleted":true,"pluginsDeleted":N,"nl1331VisitsDeleted":N,"nl1331LettersDeleted":N,"mediagress":{"playersDeleted":N,"mediasAnonymised":N,"uploadsDeleted":N}}`.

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
| `user_nl_visits` (NL-1331 Portals the agent visited / Portal Keys held; no website code uses it yet) | deleted before the user: its `user` relation is required and does **not** cascade, so it blocks the account delete otherwise. Counted as `nl1331VisitsDeleted`. |
| `user_nl_letters` (per-letter NL-1331 progress and Portal Keys held) | deleted before the user, same reason (required, non-cascading `user` relation). Counted as `nl1331LettersDeleted`. |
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
`user_nl_visits`, `user_nl_letters` and `nl1331_portals` may be absent (unused, or a feature that is not live yet). Any
other missing collection fails the request. The "comments/upvotes on my
reports" step is skipped when `bug_reports` itself is missing.

## Export

`ingress-plus-export-<date>.zip` with exactly three entries:

- `data.json` — the machine-readable export (Art. 20), `format: 1`. Complete,
  including the agent's saved API keys.
- `report.html` — the same data for a person (Art. 15): header and per-section
  counts, an "About this export" block (purposes, recipients, retention, rights,
  sources), one table per section with every field explained, and a "what is not
  included, and why" list. Self-contained: inline CSS only, no script, a
  `default-src 'none'` CSP, everything escaped by `html/template`. API keys are
  masked there (last four characters).
- `data-dictionary.json` — every field's label, kind, sensitivity and
  explanation, plus the omission register.

The archive is built in memory first, so a failure is a clean JSON
`500 export_failed`, never a truncated download. Headers:
`Content-Type: application/zip`,
`Content-Disposition: attachment; filename="ingress-plus-export-<date>.zip"`,
`Cache-Control: private, no-store`, `Vary: Authorization`,
`X-Content-Type-Options: nosniff`.

### One schema drives everything

[internal/gdpr/schema.go](../internal/gdpr/schema.go) is the only place that
says what is exported. Each `Section` lists its `Field`s (name, label,
explanation, kind, sensitive) and its `Omitted` fields (with the reason). `pick`
copies exactly those fields, so a field cannot reach `data.json` without a
label and an explanation, and a column a collection gains later is not
exported until someone writes it down here. `BuildArchive`
([bundle.go](../internal/gdpr/bundle.go), template in `report.html.tmpl`)
renders all three files from it. To add a field: add it to the section (and
to the collection's live schema); the tests fail if the dictionary and
`data.json` disagree.

Deliberately not exported (each has an entry in the dictionary and the report):
password / `tokenKey`, `iitc_tokens.token_hash`, `iitc_plugins.access` (other
agents' ids), `review_notes` on plugins and versions, owner relations (always
the agent), other agents' comments/upvotes on the agent's bug reports, file
contents (names only), Mediagress rows matched only by nickname, server logs,
backups and processors' own copies.

## Manual steps in the PocketBase admin UI (not in git)

Checked against the live schema (read-only) on 2026-12-19.

0. **NL-1331 schema**: production already has the final shape, nothing to
   change. `user_nl_visits`: `user` (relation to users, required, no cascade),
   `portal_name` (relation to `nl1331_portals`, required, cascade),
   `interaction_status` (select: `none` / `visited` / `captured`), `owned_keys`
   (integer, min 0). `user_nl_letters`: `user` (required, no cascade), `letter`
   (text, an `nl1331_portals.portal_name`), `interaction_status`, `owned_keys`,
   unique on (`user`, `letter`). `nl1331_portals` (public) holds `portal_name`,
   `portal_image`, `portal_guid`; the `nl1331_counts` / `nl1331_letter_counts`
   views are derived, so nothing to export or delete. Also drop the never-used `user_badges.stat`, and `media_uploads.agent_guid_hashed`
   (never populated, superseded by the `player` relation; dropping it is
   [player-identity.md](player-identity.md) rollout step 7). The export no longer
   lists either.

1. **Rate limits**: production already has rate limiting enabled with
   `CF-Connecting-IP` as the trusted proxy header; the only rule today is
   `POST /api/mu-calc`. Add two rules: `GET /api/gdpr/export` and
   `POST /api/gdpr/delete` (audience: authenticated).
2. **Relations**: nothing to change. The live constraints are what the code and
   tests assume: `bug_reports.reporter`, `bug_comments.user` and
   `user_nl_visits.user` and `user_nl_letters.user` are required without cascade (the code deletes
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
