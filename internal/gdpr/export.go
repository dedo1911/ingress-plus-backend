package gdpr

import (
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// ExportFormat is bumped when the shape of the export changes incompatibly.
const ExportFormat = 1

var exportNotes = []string{
	"Files (bug report attachments, plugin icons, plugin version files) are listed by file name and are not embedded in this export.",
	"Server logs, backups and copies held by third-party services (email delivery, Telegram, CDN) are not included.",
	"Comments that other Agents wrote on your bug reports are not included, as they are those Agents' data.",
	"Mediagress rows are included only when they are linked to your account through a verified Ingress identity. Rows that merely carry your Agent name are not included, because the plugin cannot conclusively confirm that IITC reports your actual Agent name. If you uploaded Mediagress items without verifying, you can contact help@ingress.plus.",
}

// pick copies the fields the section lists, and only those, that exist on the
// record's collection. Every export goes through the section schema (schema.go)
// rather than serialising the record, so password hashes, tokenKey, token_hash
// and anything a future schema change adds stay out of the file by default. A
// listed field missing from the live schema is skipped, and a listed field that
// is not a column at all (a looked-up name, say) is filled in by the caller.
func pick(r *core.Record, s *Section) map[string]any {
	out := make(map[string]any, len(s.Fields))
	for _, f := range s.Fields {
		if r.Collection().Fields.GetByName(f.Name) != nil {
			out[f.Name] = r.Get(f.Name)
		}
	}
	return out
}

func pickAll(records []*core.Record, s *Section) []map[string]any {
	// Non-nil so an empty section serialises as [] rather than null.
	out := make([]map[string]any, 0, len(records))
	for _, r := range records {
		out = append(out, pick(r, s))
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
	section := func(collection string, expr dbx.Expression, s *Section) ([]map[string]any, error) {
		records, err := findRecords(app, collection, expr)
		if err != nil {
			return nil, err
		}
		return pickAll(records, s), nil
	}

	var iitc, mediagress, bugs = map[string]any{}, map[string]any{}, map[string]any{}

	visits, err := exportNL1331Visits(app, uid)
	if err != nil {
		return nil, err
	}
	letters, err := section("user_nl_letters", owned("user", uid), secLetters)
	if err != nil {
		return nil, err
	}

	if iitc["tokens"], err = section("iitc_tokens", owned("user", uid), secTokens); err != nil {
		return nil, err
	}
	if iitc["plugins"], err = section("iitc_plugins", owned("author", uid), secPlugins); err != nil {
		return nil, err
	}
	if iitc["versions"], err = section("iitc_plugin_versions",
		dbx.NewExp("plugin IN (SELECT id FROM iitc_plugins WHERE author = {:uid})", dbx.Params{"uid": uid}),
		secVersions); err != nil {
		return nil, err
	}

	players, err := findRecords(app, "players", owned("user", uid))
	if err != nil {
		return nil, err
	}
	mediagress["players"] = pickAll(players, secPlayers)
	mediagress["discoveredMedias"] = []map[string]any{}
	mediagress["uploads"] = []map[string]any{}
	// With no linked player there is nothing provably theirs, and an empty
	// IN () list is not valid SQL on every driver anyway.
	if len(players) > 0 {
		ids := make([]any, len(players))
		for i, p := range players {
			ids[i] = p.Id
		}
		if mediagress["discoveredMedias"], err = section("medias", dbx.In("player", ids...), secMedias); err != nil {
			return nil, err
		}
		uploads, err := section("media_uploads", dbx.In("player", ids...), secUploads)
		if err != nil {
			return nil, err
		}
		mediagress["uploads"] = uploads
	}

	if bugs["reports"], err = section("bug_reports", owned("reporter", uid), secReports); err != nil {
		return nil, err
	}
	if bugs["comments"], err = section("bug_comments", owned("user", uid), secComments); err != nil {
		return nil, err
	}
	if bugs["upvotes"], err = section("bug_upvotes", owned("user", uid), secUpvotes); err != nil {
		return nil, err
	}

	return map[string]any{
		"format":     ExportFormat,
		"exportedAt": time.Now().UTC().Format(time.RFC3339),
		"account":    pick(user, secAccount),
		"logins":     map[string]any{"externalAuths": externals, "authOrigins": origins},
		"badges":     badges,
		"iitc":       iitc,
		"mediagress": mediagress,
		"bugs":       bugs,
		"nl1331":     map[string]any{"visits": visits, "letters": letters},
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
	out := pickAll(rows, secBadges)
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

// exportNL1331Visits lists the NL-1331 Portals the user recorded, with the
// Portal name resolved from nl1331_portals.
func exportNL1331Visits(app core.App, uid string) ([]map[string]any, error) {
	rows, err := findRecords(app, "user_nl_visits", owned("user", uid))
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
	portals, err := findRecords(app, "nl1331_portals", dbx.In("id", ids...))
	if err != nil {
		return nil, err
	}
	type portalInfo struct{ name, guid string }
	info := make(map[string]portalInfo, len(portals))
	for _, p := range portals {
		info[p.Id] = portalInfo{p.GetString("portal_name"), p.GetString("portal_guid")}
	}
	for _, r := range rows {
		portal := r.GetString("portal_name")
		out = append(out, map[string]any{
			"id": r.Id, "portal": portal, "portalName": info[portal].name, "portalGuid": info[portal].guid,
			"interaction_status": r.Get("interaction_status"), "owned_keys": r.Get("owned_keys"),
			"created": r.Get("created"), "updated": r.Get("updated"),
		})
	}
	return out, nil
}
