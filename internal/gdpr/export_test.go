package gdpr_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dedo1911/ingress-plus-backend/internal/gdpr"
	"github.com/dedo1911/ingress-plus-backend/internal/gdpr/gdprtest"
)

func exportJSON(t *testing.T, w *world) (map[string]any, string) {
	t.Helper()
	user, _ := w.app.FindRecordById("users", w.alice.Id)
	data, err := gdpr.Export(w.app, user)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out, string(raw)
}

func section(t *testing.T, m map[string]any, path ...string) []any {
	t.Helper()
	var cur any = m
	for _, p := range path {
		cur = cur.(map[string]any)[p]
	}
	list, ok := cur.([]any)
	if !ok {
		t.Fatalf("%v is %T, want a JSON array", path, cur)
	}
	return list
}

func TestExportContainsTheUsersData(t *testing.T) {
	w := newWorld(t)
	out, raw := exportJSON(t, w)

	if out["format"] != float64(1) || out["exportedAt"] == "" {
		t.Errorf("format/exportedAt: %v %v", out["format"], out["exportedAt"])
	}
	account := out["account"].(map[string]any)
	if account["email"] != "alice@test.invalid" || account["username"] != "alice" || account["agentStatsApiKey"] != "ALICE-AGENTSTATS-KEY" {
		t.Errorf("account = %v", account)
	}

	badges := section(t, out, "badges")
	if len(badges) != 1 || badges[0].(map[string]any)["badgeTitle"] != "Explorer" || badges[0].(map[string]any)["hasWings"] != true {
		t.Errorf("badges = %v", badges)
	}
	if n := len(section(t, out, "iitc", "tokens")); n != 1 {
		t.Errorf("tokens = %d", n)
	}
	if n := len(section(t, out, "iitc", "plugins")); n != 1 {
		t.Errorf("plugins = %d", n)
	}
	versions := section(t, out, "iitc", "versions")
	if len(versions) != 1 || !strings.HasSuffix(versions[0].(map[string]any)["file"].(string), ".js") ||
		strings.Contains(versions[0].(map[string]any)["file"].(string), "/") {
		t.Errorf("versions = %v", versions)
	}
	if n := len(section(t, out, "mediagress", "players")); n != 2 {
		t.Errorf("players = %d", n)
	}
	if n := len(section(t, out, "mediagress", "discoveredMedias")); n != 4 {
		t.Errorf("discoveredMedias = %d, want 4 (nickname-only rows are not provably hers)", n)
	}
	if n := len(section(t, out, "mediagress", "uploads")); n != 3 {
		t.Errorf("uploads = %d, want 3", n)
	}
	reports := section(t, out, "bugs", "reports")
	if len(reports) != 1 {
		t.Fatalf("reports = %d", len(reports))
	}
	// Files are listed by name only, never embedded or given a path.
	att, _ := reports[0].(map[string]any)["attachments"].([]any)
	if len(att) != 1 || !strings.HasPrefix(att[0].(string), "screenshot") || strings.ContainsAny(att[0].(string), `/\`) {
		t.Errorf("attachments = %v", att)
	}
	if n := len(section(t, out, "bugs", "comments")); n != 1 {
		t.Errorf("comments = %d", n)
	}
	if n := len(section(t, out, "bugs", "upvotes")); n != 1 {
		t.Errorf("upvotes = %d", n)
	}
	ext := section(t, out, "logins", "externalAuths")
	if len(ext) != 1 || ext[0].(map[string]any)["provider"] != "google" || ext[0].(map[string]any)["providerId"] != "g-alice" {
		t.Errorf("externalAuths = %v", ext)
	}
	if o := section(t, out, "logins", "authOrigins"); len(o) != 1 || o[0].(map[string]any)["fingerprint"] != "fp-alice" {
		t.Errorf("authOrigins = %v", o)
	}
	visits := section(t, out, "nl1331", "visits")
	if len(visits) != 1 {
		t.Fatalf("nl1331 visits = %v", visits)
	}
	v := visits[0].(map[string]any)
	if v["portalName"] != "Alice Portal" || v["portalGuid"] != "guid-a" || v["portal"] == "" || v["interaction_status"] != "captured" || v["owned_keys"] != float64(3) {
		t.Errorf("nl1331 visit = %v", v)
	}
	letters := section(t, out, "nl1331", "letters")
	if len(letters) != 2 {
		t.Fatalf("nl1331 letters = %v", letters)
	}
	var seen bool
	for _, l := range letters {
		m := l.(map[string]any)
		if m["letter"] == "NL-1331S" {
			seen = true
			if m["interaction_status"] != "visited" || m["owned_keys"] != float64(2) || m["id"] == "" {
				t.Errorf("nl1331 letter = %v", m)
			}
		}
	}
	if !seen {
		t.Errorf("NL-1331S letter missing: %v", letters)
	}
	if len(section(t, out, "notes")) == 0 {
		t.Error("no notes")
	}
	if !strings.Contains(raw, "inInventory") {
		t.Error("original_data of her discoveries should be exported")
	}
}

// leakedValues are values that must never reach any output file; leakedKeys are
// field names that must never appear in data.json (the report may legitimately
// name them when explaining what it left out).
func leakedValues(w *world) []string {
	return []string{
		"aaaa", "bbbb", // iitc token hashes (hers and bob's)
		"ADMIN-ONLY-NOTE",                     // plugin / version review notes
		w.bob.Id, "bob@test.invalid", "h-bob", // another user
		"bob on alice's", "bob on bob's", "bob bug", "Bob Portal", // another user's bug-tracker / key content
	}
}

var leakedKeys = []string{"token_hash", "tokenKey", "password", `"access"`, "review_notes"}

func TestExportLeaksNothingSecretOrForeign(t *testing.T) {
	w := newWorld(t)
	_, raw := exportJSON(t, w)

	for _, forbidden := range append(leakedValues(w), leakedKeys...) {
		if strings.Contains(raw, forbidden) {
			t.Errorf("export contains %q", forbidden)
		}
	}
}

func TestExportWithoutLinkedPlayerOrBugTracker(t *testing.T) {
	app := gdprtest.NewApp(t, false)
	user := gdprtest.User(t, app, "solo")

	data, err := gdpr.Export(app, user)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(data)
	// Empty sections must be [] and not null, so a reader can iterate them.
	for _, want := range []string{`"discoveredMedias":[]`, `"uploads":[]`, `"reports":[]`, `"visits":[]`, `"comments":[]`, `"upvotes":[]`, `"badges":[]`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("export lacks %s: %s", want, raw)
		}
	}
}

// FindAllRecords, not a paged list: a long history is exported whole.
func TestExportIsNotTruncated(t *testing.T) {
	app := gdprtest.NewApp(t, true)
	u := gdprtest.User(t, app, "collector")
	b := gdprtest.Create(t, app, "badges", map[string]any{"title": "B"})
	for range 60 {
		gdprtest.Create(t, app, "user_badges", map[string]any{"user": u.Id, "badge": b.Id})
	}
	data, err := gdpr.Export(app, u)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(data["badges"].([]map[string]any)); n != 60 {
		t.Errorf("badges = %d, want 60", n)
	}
}
