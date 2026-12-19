// Package gdprtest builds the PocketBase schema and seed data the gdpr and
// routes tests share. Collection schemas are not in git, so this mirrors the
// fields the code touches. It is only imported from tests.
package gdprtest

import (
	"testing"

	"github.com/dedo1911/ingress-plus-backend/internal/iitc"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
	"github.com/pocketbase/pocketbase/tools/filesystem"
	"github.com/pocketbase/pocketbase/tools/types"
)

// NewApp returns a test app with every collection the GDPR code touches. The
// required/cascade flags of every relation mirror the live production schema,
// so the tests prove deletion works against the real constraints: notably
// bug_reports.reporter, bug_comments.user and user_nl_visits.user and user_nl_letters.user are
// required and do NOT cascade, so the user delete fails unless those rows are
// removed first. withOptional adds the collections that may be absent in
// production (the bug tracker and the NL-1331 tables).
func NewApp(t testing.TB, withOptional bool) *tests.TestApp {
	t.Helper()
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)

	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []core.Field{
		&core.TextField{Name: "username"},
		&core.TextField{Name: "display_name"},
		&core.TextField{Name: "faction"},
		&core.TextField{Name: "verification"},
		&core.BoolField{Name: "supporter"},
		&core.TextField{Name: "agentStatsApiKey"},
		&core.TextField{Name: "theGridApiKey"},
		&core.TextField{Name: "statsTrackerProApiKey"},
	} {
		if users.Fields.GetByName(f.GetName()) == nil {
			users.Fields.Add(f)
		}
	}
	save(t, app, users)

	if err := iitc.CreateCollections(app); err != nil {
		t.Fatal(err)
	}

	badges := base("badges", &core.TextField{Name: "title"})
	save(t, app, badges)
	save(t, app, base("user_badges",
		rel("user", users.Id, false, true),
		rel("badge", badges.Id, false, true),
		&core.NumberField{Name: "tier"},
		&core.BoolField{Name: "hasWings"},
		&core.AutodateField{Name: "created", OnCreate: true},
		&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
	))

	players := base("players",
		&core.TextField{Name: "player_hash"},
		rel("user", users.Id, false, false),
		&core.TextField{Name: "last_ign"},
		&core.TextField{Name: "last_faction"},
	)
	save(t, app, players)
	save(t, app, base("medias",
		&core.TextField{Name: "media_id"},
		&core.TextField{Name: "uploader_ign"},
		&core.TextField{Name: "uploader_faction"},
		&core.JSONField{Name: "original_data", MaxSize: 1 << 20},
		rel("player", players.Id, false, false),
		&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
	))
	uploads := base("media_uploads",
		&core.TextField{Name: "media_url_id"},
		&core.TextField{Name: "uploader_ign"},
		&core.TextField{Name: "uploader_faction"},
		rel("player", players.Id, false, false),
	)
	uploads.AddIndex("idx_media_uploads_url_ign", true, "media_url_id, uploader_ign", "")
	save(t, app, uploads)

	if withOptional {
		keys := base("nl1331_portals",
			&core.TextField{Name: "portal_name", Required: true},
			&core.FileField{Name: "portal_image", MaxSelect: 1, MaxSize: 1 << 20},
			&core.TextField{Name: "portal_guid"},
		)
		save(t, app, keys)
		letters := base("user_nl_letters",
			rel("user", users.Id, true, false),
			&core.TextField{Name: "letter", Required: true},
			&core.SelectField{Name: "interaction_status", MaxSelect: 1, Values: []string{"none", "visited", "captured"}},
			&core.NumberField{Name: "owned_keys", OnlyInt: true, Min: types.Pointer(0.0)},
			&core.AutodateField{Name: "created", OnCreate: true},
			&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
		)
		letters.AddIndex("idx_user_nl_letters", true, "user, letter", "")
		save(t, app, letters)
		save(t, app, base("user_nl_visits",
			rel("user", users.Id, true, false),
			rel("portal_name", keys.Id, true, true),
			&core.SelectField{Name: "interaction_status", MaxSelect: 1, Values: []string{"none", "visited", "captured"}},
			&core.NumberField{Name: "owned_keys", OnlyInt: true, Min: types.Pointer(0.0)},
			&core.AutodateField{Name: "created", OnCreate: true},
			&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
		))

		reports := base("bug_reports",
			rel("reporter", users.Id, true, false),
			&core.TextField{Name: "title"},
			&core.TextField{Name: "description"},
			&core.FileField{Name: "attachments", MaxSelect: 5, MaxSize: 1 << 20},
		)
		save(t, app, reports)
		save(t, app, base("bug_comments",
			rel("bug", reports.Id, true, true),
			rel("user", users.Id, true, false),
			&core.TextField{Name: "comment"},
		))
		save(t, app, base("bug_upvotes",
			rel("bug", reports.Id, true, true),
			rel("user", users.Id, true, true),
		))
	}
	return app
}

func base(name string, fields ...core.Field) *core.Collection {
	c := core.NewBaseCollection(name)
	c.Fields.Add(fields...)
	return c
}

func rel(name, collectionID string, required, cascade bool) core.Field {
	return &core.RelationField{Name: name, CollectionId: collectionID, MaxSelect: 1, Required: required, CascadeDelete: cascade}
}

func save(t testing.TB, app core.App, m core.Model) {
	t.Helper()
	if err := app.Save(m); err != nil {
		t.Fatal(err)
	}
}

// Create saves a record of the named collection with the given fields.
func Create(t testing.TB, app core.App, collection string, fields map[string]any) *core.Record {
	t.Helper()
	col, err := app.FindCollectionByNameOrId(collection)
	if err != nil {
		t.Fatal(err)
	}
	r := core.NewRecord(col)
	for k, v := range fields {
		r.Set(k, v)
	}
	save(t, app, r)
	return r
}

// User creates a users record. email is <username>@test.invalid, or
// nameless@test.invalid when username is empty.
func User(t testing.TB, app core.App, username string) *core.Record {
	t.Helper()
	users, _ := app.FindCollectionByNameOrId("users")
	r := core.NewRecord(users)
	email := username + "@test.invalid"
	if username == "" {
		email = "nameless@test.invalid"
	}
	r.SetEmail(email)
	r.SetPassword("1234567890")
	r.Set("username", username)
	save(t, app, r)
	return r
}

// Plugin creates a plugin with one version file, authored by author.
func Plugin(t testing.TB, app core.App, author *core.Record, slug string, accessUserIDs ...string) *core.Record {
	t.Helper()
	p := Create(t, app, "iitc_plugins", map[string]any{
		"slug": slug, "name": slug, "author": author.Id, "status": "approved",
		"access": map[string]any{"userIds": accessUserIDs}, "review_notes": "ADMIN-ONLY-NOTE",
	})
	file, err := filesystem.NewFileFromBytes([]byte("// ==UserScript=="), "plugin.user.js")
	if err != nil {
		t.Fatal(err)
	}
	v := Create(t, app, "iitc_plugin_versions", map[string]any{
		"plugin": p.Id, "version": "1.0.0", "status": "approved", "file": file, "review_notes": "ADMIN-ONLY-NOTE",
	})
	// plugin -> current_version -> plugin is a cycle the delete must survive.
	p.Set("current_version", v.Id)
	save(t, app, p)
	return p
}

// Count returns the number of rows in a collection matching a raw WHERE
// clause (pass "1=1" for all).
func Count(t testing.TB, app core.App, collection, where string) int {
	t.Helper()
	var out struct {
		N int `db:"n"`
	}
	if err := app.DB().NewQuery("SELECT COUNT(*) n FROM " + collection + " WHERE " + where).One(&out); err != nil {
		t.Fatal(err)
	}
	return out.N
}
