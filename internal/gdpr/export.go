package gdpr

import (
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// ExportFormat is bumped when the shape of the export changes incompatibly.
const ExportFormat = 1

// Every collection is exported through an explicit field allowlist, never by
// serialising the record. That keeps password hashes, tokenKey, token_hash and
// anything a future schema change adds out of the file by default; a field
// that is not listed here is simply not exported. A listed field missing from
// the live schema is skipped, so the lists can safely name optional fields.
var (
	userFields = []string{
		"id", "email", "username", "display_name", "faction", "avatar", "public", "supporter",
		"hasUsernameGlow", "newsletterOptIn", "verification", "verified", "emailVisibility",
		"onboardingState", "agentStatsApiKey", "theGridApiKey", "statsTrackerProApiKey",
		"created", "updated",
	}
	userBadgeFields = []string{"id", "badge", "tier", "stat", "hasWings", "created", "updated"}
	tokenFields     = []string{"id", "label", "last_used_at", "created"}
	// "access" (other agents' ids) and "review_notes" (admin notes) are
	// deliberately absent, here and on versions.
	pluginFields = []string{
		"id", "slug", "name", "description", "category", "homepage_url", "icon", "status",
		"current_version", "created", "updated",
	}
	versionFields = []string{
		"id", "plugin", "version", "changelog", "file", "sha256", "status",
		"created", "updated",
	}
	playerFields = []string{"id", "player_hash", "last_ign", "last_faction", "verified_at", "created", "updated"}
	mediaFields  = []string{
		"id", "url_id", "media_id", "image_url", "content_url", "short_description", "description",
		"released_at", "uploader_ign", "uploader_faction", "level", "approved", "topic",
		"destination", "original_data", "created", "updated",
	}
	uploadFields    = []string{"id", "media_url_id", "uploader_ign", "uploader_faction", "agent_guid_hashed", "player", "created", "updated"}
	bugReportFields = []string{
		"id", "title", "description", "ingress_version", "reproduction_steps", "status",
		"attachments", "created", "updated",
	}
	bugCommentFields = []string{"id", "bug", "comment", "created", "updated"}
	bugUpvoteFields  = []string{"id", "bug", "created", "updated"}
)

var exportNotes = []string{
	"Files (bug report attachments, plugin icons, plugin version files) are listed by file name and are not embedded in this export.",
	"Server logs, backups and copies held by third-party services (email delivery, Telegram, CDN) are not included.",
	"Comments that other agents wrote on your bug reports are not included, as they are those agents' data.",
	"Mediagress rows are included only when they are linked to your account through a verified Ingress identity.",
}

// pick copies the allowlisted fields that exist on the record's collection.
func pick(r *core.Record, fields []string) map[string]any {
	out := make(map[string]any, len(fields))
	for _, name := range fields {
		if r.Collection().Fields.GetByName(name) != nil {
			out[name] = r.Get(name)
		}
	}
	return out
}

func pickAll(records []*core.Record, fields []string) []map[string]any {
	// Non-nil so an empty section serialises as [] rather than null.
	out := make([]map[string]any, 0, len(records))
	for _, r := range records {
		out = append(out, pick(r, fields))
	}
	return out
}

// Export gathers everything the site holds about user into one JSON-ready
// map. A missing optional collection yields an empty section; any other
// missing collection is an error.
func Export(app core.App, user *core.Record) (map[string]any, error) {
	uid := user.Id

	externalAuths, err := app.FindAllExternalAuthsByRecord(user)
	if err != nil {
		return nil, err
	}
	externals := make([]map[string]any, 0, len(externalAuths))
	for _, ea := range externalAuths {
		externals = append(externals, map[string]any{
			"provider": ea.Provider(), "providerId": ea.ProviderId(),
			"created": ea.Created(), "updated": ea.Updated(),
		})
	}

	authOriginRecords, err := app.FindAllAuthOriginsByRecord(user)
	if err != nil {
		return nil, err
	}
	origins := make([]map[string]any, 0, len(authOriginRecords))
	for _, ao := range authOriginRecords {
		origins = append(origins, map[string]any{
			"fingerprint": ao.Fingerprint(), "created": ao.Created(), "updated": ao.Updated(),
		})
	}

	badges, err := exportBadges(app, uid)
	if err != nil {
		return nil, err
	}

	// A shared query shape for "rows whose <column> is one of mine".
	section := func(collection string, expr dbx.Expression, fields []string) ([]map[string]any, error) {
		records, err := findRecords(app, collection, expr)
		if err != nil {
			return nil, err
		}
		return pickAll(records, fields), nil
	}

	var iitc, mediagress, bugs = map[string]any{}, map[string]any{}, map[string]any{}

	keys, err := exportNL1331Keys(app, uid)
	if err != nil {
		return nil, err
	}

	if iitc["tokens"], err = section("iitc_tokens", owned("user", uid), tokenFields); err != nil {
		return nil, err
	}
	if iitc["plugins"], err = section("iitc_plugins", owned("author", uid), pluginFields); err != nil {
		return nil, err
	}
	if iitc["versions"], err = section("iitc_plugin_versions",
		dbx.NewExp("plugin IN (SELECT id FROM iitc_plugins WHERE author = {:uid})", dbx.Params{"uid": uid}),
		versionFields); err != nil {
		return nil, err
	}

	players, err := findRecords(app, "players", owned("user", uid))
	if err != nil {
		return nil, err
	}
	mediagress["players"] = pickAll(players, playerFields)
	mediagress["discoveredMedias"] = []map[string]any{}
	mediagress["uploads"] = []map[string]any{}
	// With no linked player there is nothing provably theirs, and an empty
	// IN () list is not valid SQL on every driver anyway.
	if len(players) > 0 {
		ids := make([]any, len(players))
		for i, p := range players {
			ids[i] = p.Id
		}
		if mediagress["discoveredMedias"], err = section("medias", dbx.In("player", ids...), mediaFields); err != nil {
			return nil, err
		}
		uploads, err := section("media_uploads", dbx.In("player", ids...), uploadFields)
		if err != nil {
			return nil, err
		}
		for _, u := range uploads {
			// Mostly unused: only worth showing when it holds something.
			if u["agent_guid_hashed"] == "" {
				delete(u, "agent_guid_hashed")
			}
		}
		mediagress["uploads"] = uploads
	}

	if bugs["reports"], err = section("bug_reports", owned("reporter", uid), bugReportFields); err != nil {
		return nil, err
	}
	if bugs["comments"], err = section("bug_comments", owned("user", uid), bugCommentFields); err != nil {
		return nil, err
	}
	if bugs["upvotes"], err = section("bug_upvotes", owned("user", uid), bugUpvoteFields); err != nil {
		return nil, err
	}

	return map[string]any{
		"format":     ExportFormat,
		"exportedAt": time.Now().UTC().Format(time.RFC3339),
		"account":    pick(user, userFields),
		"logins":     map[string]any{"externalAuths": externals, "authOrigins": origins},
		"badges":     badges,
		"iitc":       iitc,
		"mediagress": mediagress,
		"bugs":       bugs,
		"nl1331":     map[string]any{"keysOwned": keys},
		"notes":      exportNotes,
	}, nil
}

// exportBadges adds the badge title next to each id so the file is readable
// without access to the badges collection.
func exportBadges(app core.App, uid string) ([]map[string]any, error) {
	rows, err := findRecords(app, "user_badges", owned("user", uid))
	if err != nil {
		return nil, err
	}
	out := pickAll(rows, userBadgeFields)
	if len(rows) == 0 {
		return out, nil
	}

	ids := make([]any, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.GetString("badge"))
	}
	badges, err := findRecords(app, "badges", dbx.In("id", ids...))
	if err != nil {
		return nil, err
	}
	titles := make(map[string]string, len(badges))
	for _, b := range badges {
		titles[b.Id] = b.GetString("title")
	}
	for i, r := range rows {
		out[i]["badge"] = r.GetString("badge")
		out[i]["badgeTitle"] = titles[r.GetString("badge")]
	}
	return out, nil
}

// exportNL1331Keys lists the legacy NL-1331 portal keys the user owns, with
// the portal name resolved from nl1331_keys.
func exportNL1331Keys(app core.App, uid string) ([]map[string]any, error) {
	rows, err := findRecords(app, "user_nl_keys_owned", owned("user", uid))
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}

	ids := make([]any, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.GetString("portal_name"))
	}
	portals, err := findRecords(app, "nl1331_keys", dbx.In("id", ids...))
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(portals))
	for _, p := range portals {
		names[p.Id] = p.GetString("portal_name")
	}
	for _, r := range rows {
		portal := r.GetString("portal_name")
		out = append(out, map[string]any{
			"id": r.Id, "portal": portal, "portalName": names[portal], "created": r.Get("created"),
		})
	}
	return out, nil
}
