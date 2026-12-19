package gdpr_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"testing"

	"github.com/dedo1911/ingress-plus-backend/internal/gdpr"
	"github.com/dedo1911/ingress-plus-backend/internal/gdpr/gdprtest"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
	"github.com/pocketbase/pocketbase/tools/filesystem"
)

// world is alice (the account being deleted) plus bob (who must be untouched),
// with data in every collection the delete reaches.
type world struct {
	app         *tests.TestApp
	alice, bob  *core.Record
	alicePlayer *core.Record
	bobPlayer   *core.Record
}

const oldTimestamp = "2020-01-01 00:00:00.000Z"

const aliceOriginalData = `{"storyItem":{"mediaId":"1"},"inInventory":{"acquisitionTimestampMs":"1782748800000"}}`

func newWorld(t *testing.T) *world {
	t.Helper()
	app := gdprtest.NewApp(t, true)
	w := &world{app: app, alice: gdprtest.User(t, app, "alice"), bob: gdprtest.User(t, app, "bob")}
	// Saved before the login metadata below: PocketBase wipes a user's auth
	// origins when it thinks their password changed.
	w.alice.Set("agentStatsApiKey", "ALICE-AGENTSTATS-KEY")
	if err := app.Save(w.alice); err != nil {
		t.Fatal(err)
	}
	create := func(c string, f map[string]any) *core.Record { return gdprtest.Create(t, app, c, f) }

	// Both users mid-conversation on each other's bug reports.
	b1 := create("badges", map[string]any{"title": "Explorer"})
	create("user_badges", map[string]any{"user": w.alice.Id, "badge": b1.Id, "tier": 3, "hasWings": true})
	create("user_badges", map[string]any{"user": w.bob.Id, "badge": b1.Id, "tier": 1})

	create("iitc_tokens", map[string]any{"user": w.alice.Id, "label": "laptop", "token_hash": "aaaa"})
	create("iitc_tokens", map[string]any{"user": w.bob.Id, "label": "pc", "token_hash": "bbbb"})
	gdprtest.Plugin(t, app, w.alice, "alice-plugin", w.bob.Id)
	gdprtest.Plugin(t, app, w.bob, "bob-plugin", w.alice.Id)

	w.alicePlayer = create("players", map[string]any{"player_hash": "h-alice", "user": w.alice.Id, "last_ign": "alice", "last_faction": "RESISTANCE"})
	w.bobPlayer = create("players", map[string]any{"player_hash": "h-bob", "user": w.bob.Id, "last_ign": "bob", "last_faction": "ENLIGHTENED"})

	// Alice discovered 3 medias: object / NULL / "" original_data.
	m1 := create("medias", map[string]any{"media_id": "1", "uploader_ign": "alice", "uploader_faction": "RESISTANCE", "player": w.alicePlayer.Id})
	m2 := create("medias", map[string]any{"media_id": "2", "uploader_ign": "alice", "uploader_faction": "RESISTANCE", "player": w.alicePlayer.Id})
	m3 := create("medias", map[string]any{"media_id": "3", "uploader_ign": "alice", "uploader_faction": "RESISTANCE", "player": w.alicePlayer.Id})
	w.exec(t, "UPDATE medias SET original_data = {:d} WHERE id = {:id}", m1.Id, aliceOriginalData)
	w.exec(t, "UPDATE medias SET original_data = NULL WHERE id = {:id}", m2.Id, nil)
	w.exec(t, "UPDATE medias SET original_data = '' WHERE id = {:id}", m3.Id, nil)
	// NL-1331 visits: required, non-cascading user relation.
	kA := create("nl1331_portals", map[string]any{"portal_name": "Alice Portal", "portal_guid": "guid-a"})
	kB := create("nl1331_portals", map[string]any{"portal_name": "Bob Portal", "portal_guid": "guid-b"})
	create("user_nl_letters", map[string]any{"user": w.alice.Id, "letter": "NL-1331S", "interaction_status": "visited", "owned_keys": 2})
	create("user_nl_letters", map[string]any{"user": w.alice.Id, "letter": "NL-1331T"})
	create("user_nl_letters", map[string]any{"user": w.bob.Id, "letter": "NL-1331S"})
	create("user_nl_visits", map[string]any{"user": w.alice.Id, "portal_name": kA.Id, "interaction_status": "captured", "owned_keys": 3})
	create("user_nl_visits", map[string]any{"user": w.bob.Id, "portal_name": kB.Id})

	// A second players record for alice, to exercise the multi-element IN.
	alicePlayer2 := create("players", map[string]any{"player_hash": "h-alice-2", "user": w.alice.Id, "last_ign": "alice"})
	create("medias", map[string]any{"media_id": "6", "uploader_ign": "alice", "uploader_faction": "RESISTANCE", "player": alicePlayer2.Id})
	create("media_uploads", map[string]any{"media_url_id": 3, "uploader_ign": "alice", "uploader_faction": "RESISTANCE", "player": alicePlayer2.Id})
	// Bob's media, a nickname-only media (same IGN as alice, no player) and
	// an unrelated one.
	create("medias", map[string]any{"media_id": "4", "uploader_ign": "bob", "uploader_faction": "ENLIGHTENED", "player": w.bobPlayer.Id})
	create("medias", map[string]any{"media_id": "5", "uploader_ign": "alice", "uploader_faction": "RESISTANCE"})
	// Moderators find rows to curate by "updated": it must survive the scrub.
	if _, err := app.DB().NewQuery("UPDATE medias SET updated = {:t}").Bind(map[string]any{"t": oldTimestamp}).Execute(); err != nil {
		t.Fatal(err)
	}

	// media_uploads: two of alice's, one of bob's, one nickname-only "alice".
	for _, u := range []struct {
		ign, faction, player string
		url                  int
	}{
		{"alice", "RESISTANCE", w.alicePlayer.Id, 1}, {"alice", "RESISTANCE", w.alicePlayer.Id, 2},
		{"bob", "ENLIGHTENED", w.bobPlayer.Id, 1}, {"alice", "RESISTANCE", "", 9},
	} {
		create("media_uploads", map[string]any{"media_url_id": u.url, "uploader_ign": u.ign, "uploader_faction": u.faction, "player": u.player})
	}

	// Bug tracker: alice reports, bob comments and upvotes it; bob reports,
	// alice comments and upvotes that.
	shot, err := filesystem.NewFileFromBytes([]byte("png"), "screenshot.png")
	if err != nil {
		t.Fatal(err)
	}
	ra := create("bug_reports", map[string]any{"reporter": w.alice.Id, "title": "alice bug", "attachments": []*filesystem.File{shot}})
	rb := create("bug_reports", map[string]any{"reporter": w.bob.Id, "title": "bob bug"})
	create("bug_comments", map[string]any{"bug": ra.Id, "user": w.bob.Id, "comment": "bob on alice's"})
	create("bug_upvotes", map[string]any{"bug": ra.Id, "user": w.bob.Id})
	create("bug_comments", map[string]any{"bug": rb.Id, "user": w.alice.Id, "comment": "alice on bob's"})
	create("bug_upvotes", map[string]any{"bug": rb.Id, "user": w.alice.Id})
	create("bug_comments", map[string]any{"bug": rb.Id, "user": w.bob.Id, "comment": "bob on bob's"})

	// Login metadata PocketBase must remove with the account.
	ea := core.NewExternalAuth(app)
	ea.SetCollectionRef(w.alice.Collection().Id)
	ea.SetRecordRef(w.alice.Id)
	ea.SetProvider("google")
	ea.SetProviderId("g-alice")
	if err := app.Save(ea); err != nil {
		t.Fatal(err)
	}
	ao := core.NewAuthOrigin(app)
	ao.SetCollectionRef(w.alice.Collection().Id)
	ao.SetRecordRef(w.alice.Id)
	ao.SetFingerprint("fp-alice")
	if err := app.Save(ao); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *world) exec(t *testing.T, q, id string, arg any) {
	t.Helper()
	params := map[string]any{"id": id}
	if arg != nil {
		params["d"] = arg
	}
	if _, err := w.app.DB().NewQuery(q).Bind(params).Execute(); err != nil {
		t.Fatal(err)
	}
}

// counts is a snapshot of every row count, to prove "nothing changed".
func (w *world) counts(t *testing.T) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, c := range []string{"users", "user_badges", "iitc_tokens", "iitc_plugins", "iitc_plugin_versions", "players",
		"medias", "media_uploads", "bug_reports", "bug_comments", "bug_upvotes", "user_nl_visits", "user_nl_letters", "nl1331_portals", "_externalAuths", "_authOrigins"} {
		out[c] = gdprtest.Count(t, w.app, c, "1=1")
	}
	return out
}

func equalCounts(t *testing.T, got, want map[string]int) {
	t.Helper()
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %d rows, want %d", k, got[k], v)
		}
	}
}

func TestDeleteRemovesEverythingOfTheUser(t *testing.T) {
	w := newWorld(t)
	app := w.app
	for _, c := range []string{"_externalAuths", "_authOrigins"} {
		if n := gdprtest.Count(t, app, c, "recordRef = '"+w.alice.Id+"'"); n != 1 {
			t.Fatalf("seed: %s = %d, want 1", c, n)
		}
	}

	res, err := gdpr.Delete(app, w.alice.Id, "alice", true)
	if err != nil {
		t.Fatal(err)
	}
	want := gdpr.DeleteResult{PluginsDeleted: 1, Nl1331VisitsDeleted: 1, Nl1331LettersDeleted: 2, PlayersDeleted: 2, MediasAnonymised: 4, UploadsDeleted: 3}
	if res != want {
		t.Errorf("result = %+v, want %+v", res, want)
	}

	if _, err := app.FindRecordById("users", w.alice.Id); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("alice still exists: %v", err)
	}
	for _, c := range []struct{ name, where string }{
		{"user_badges", "user = '" + w.alice.Id + "'"},
		{"iitc_tokens", "user = '" + w.alice.Id + "'"},
		{"iitc_plugins", "author = '" + w.alice.Id + "'"},
		{"players", "user = '" + w.alice.Id + "'"},
		{"user_nl_visits", "user = '" + w.alice.Id + "'"},
		{"user_nl_letters", "user = '" + w.alice.Id + "'"},
		{"media_uploads", "player != ''  AND player NOT IN ('" + w.bobPlayer.Id + "')"},
		{"bug_reports", "reporter = '" + w.alice.Id + "'"},
		{"bug_comments", "user = '" + w.alice.Id + "'"},
		{"bug_upvotes", "user = '" + w.alice.Id + "'"},
		{"media_uploads", "player = '" + w.alicePlayer.Id + "'"},
		{"_externalAuths", "recordRef = '" + w.alice.Id + "'"},
		{"_authOrigins", "recordRef = '" + w.alice.Id + "'"},
	} {
		if n := gdprtest.Count(t, app, c.name, c.where); n != 0 {
			t.Errorf("%s: %d rows left for alice", c.name, n)
		}
	}
	// Her plugin's version went with the plugin, bob's stayed.
	if n := gdprtest.Count(t, app, "iitc_plugin_versions", "1=1"); n != 1 {
		t.Errorf("iitc_plugin_versions = %d, want 1 (bob's)", n)
	}
	// Bob's comment and upvote on alice's report went with that report; the
	// rest of his activity stays.
	if n := gdprtest.Count(t, app, "bug_comments", "1=1"); n != 1 {
		t.Errorf("bug_comments = %d, want 1 (bob on bob's)", n)
	}
	if n := gdprtest.Count(t, app, "bug_upvotes", "1=1"); n != 0 {
		t.Errorf("bug_upvotes = %d, want 0", n)
	}
}

func TestDeleteAnonymisesDiscoveredMedias(t *testing.T) {
	w := newWorld(t)
	if _, err := gdpr.Delete(w.app, w.alice.Id, "alice", true); err != nil {
		t.Fatal(err)
	}

	// All six medias survive: the cascade-delete players relation must not
	// have taken the four anonymised ones with their player.
	if n := gdprtest.Count(t, w.app, "medias", "1=1"); n != 6 {
		t.Fatalf("medias = %d, want 6", n)
	}
	if n := gdprtest.Count(t, w.app, "medias", "updated != '"+oldTimestamp+"'"); n != 0 {
		t.Errorf("%d medias had updated restamped", n)
	}
	for _, id := range []string{"1", "2", "3", "6"} {
		m, err := w.app.FindFirstRecordByData("medias", "media_id", id)
		if err != nil {
			t.Fatalf("media %s: %v", id, err)
		}
		if m.GetString("uploader_ign") != "UNKNOWN" || m.GetString("uploader_faction") != "MACHINA" || m.GetString("player") != "" {
			t.Errorf("media %s not anonymised: ign=%q faction=%q player=%q", id,
				m.GetString("uploader_ign"), m.GetString("uploader_faction"), m.GetString("player"))
		}
	}

	// object original_data: inInventory removed, the rest kept
	m1, _ := w.app.FindFirstRecordByData("medias", "media_id", "1")
	var data map[string]any
	if err := json.Unmarshal([]byte(m1.GetString("original_data")), &data); err != nil {
		t.Fatalf("original_data: %v", err)
	}
	if _, ok := data["inInventory"]; ok {
		t.Error("inInventory still present")
	}
	if data["storyItem"] == nil {
		t.Error("rest of original_data was lost")
	}
	// NULL and "" are left as they were, and did not abort the delete.
	var raw struct {
		A *string `db:"a"`
		B *string `db:"b"`
	}
	if err := w.app.DB().NewQuery(`SELECT
		(SELECT original_data FROM medias WHERE media_id = '2') a,
		(SELECT original_data FROM medias WHERE media_id = '3') b`).One(&raw); err != nil {
		t.Fatal(err)
	}
	if raw.A != nil || raw.B == nil || *raw.B != "" {
		t.Errorf("NULL/empty original_data changed: %v %v", raw.A, raw.B)
	}
}

func TestDeleteLeavesOthersAndNicknameOnlyRowsAlone(t *testing.T) {
	w := newWorld(t)
	if _, err := gdpr.Delete(w.app, w.alice.Id, "alice", true); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{w.bob.Id} {
		if _, err := w.app.FindRecordById("users", id); err != nil {
			t.Errorf("bob: %v", err)
		}
	}
	// nickname-only rows are not provably alice's: untouched
	m5, _ := w.app.FindFirstRecordByData("medias", "media_id", "5")
	if m5.GetString("uploader_ign") != "alice" || m5.GetString("uploader_faction") != "RESISTANCE" {
		t.Error("nickname-only media was modified")
	}
	if n := gdprtest.Count(t, w.app, "media_uploads", "uploader_ign = 'alice' AND (player IS NULL OR player = '')"); n != 1 {
		t.Errorf("nickname-only media_uploads = %d, want 1", n)
	}
	// bob's data
	m4, _ := w.app.FindFirstRecordByData("medias", "media_id", "4")
	if m4.GetString("uploader_ign") != "bob" || m4.GetString("player") != w.bobPlayer.Id {
		t.Error("bob's media was modified")
	}
	for c, where := range map[string]string{
		"user_badges": "user = '" + w.bob.Id + "'", "iitc_tokens": "user = '" + w.bob.Id + "'",
		"iitc_plugins": "author = '" + w.bob.Id + "'", "players": "user = '" + w.bob.Id + "'",
		"media_uploads": "player = '" + w.bobPlayer.Id + "'", "user_nl_visits": "user = '" + w.bob.Id + "'", "user_nl_letters": "user = '" + w.bob.Id + "'", "bug_reports": "reporter = '" + w.bob.Id + "'",
	} {
		if n := gdprtest.Count(t, w.app, c, where); n != 1 {
			t.Errorf("bob's %s = %d, want 1", c, n)
		}
	}
}

func TestDeleteRefusesWithoutLeavingTraces(t *testing.T) {
	for _, tc := range []struct {
		name          string
		confirm       string
		deletePlugins bool
		want          error
	}{
		{"mismatch", "bob", true, gdpr.ErrConfirmMismatch},
		{"wrong case", "Alice", true, gdpr.ErrConfirmMismatch},
		{"empty", "", true, gdpr.ErrConfirmMismatch},
		{"plugins not acknowledged", "alice", false, gdpr.ErrPluginsNotAcknowledged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			before := w.counts(t)
			if _, err := gdpr.Delete(w.app, w.alice.Id, tc.confirm, tc.deletePlugins); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			equalCounts(t, w.counts(t), before)
			m, _ := w.app.FindFirstRecordByData("medias", "media_id", "1")
			if m.GetString("uploader_ign") != "alice" {
				t.Error("medias were anonymised despite the refusal")
			}
		})
	}
}

func TestDeleteConfirmFallsBackToEmail(t *testing.T) {
	app := gdprtest.NewApp(t, true)
	u := gdprtest.User(t, app, "")
	// PocketBase may auto-fill an empty username on save; force it empty.
	if _, err := app.DB().NewQuery("UPDATE users SET username = '' WHERE id = {:id}").Bind(map[string]any{"id": u.Id}).Execute(); err != nil {
		t.Fatal(err)
	}
	u, _ = app.FindRecordById("users", u.Id)
	if gdpr.ConfirmTarget(u) != "nameless@test.invalid" {
		t.Fatalf("unexpected confirm target %q", gdpr.ConfirmTarget(u))
	}
	if _, err := gdpr.Delete(app, u.Id, "", false); !errors.Is(err, gdpr.ErrConfirmMismatch) {
		t.Fatalf("empty confirm: %v", err)
	}
	if _, err := gdpr.Delete(app, u.Id, u.Email(), false); err != nil {
		t.Fatalf("email confirm: %v", err)
	}
}

// The confirmation is compared with the username as stored inside the
// transaction, not with whatever the caller loaded earlier.
func TestDeleteConfirmUsesCurrentUsername(t *testing.T) {
	w := newWorld(t)
	w.alice.Set("username", "alice2")
	if err := w.app.Save(w.alice); err != nil {
		t.Fatal(err)
	}
	if _, err := gdpr.Delete(w.app, w.alice.Id, "alice", true); !errors.Is(err, gdpr.ErrConfirmMismatch) {
		t.Fatalf("old username accepted: %v", err)
	}
	if _, err := gdpr.Delete(w.app, w.alice.Id, "alice2", true); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteWithoutPlayersSkipsMediagress(t *testing.T) {
	app := gdprtest.NewApp(t, true)
	u := gdprtest.User(t, app, "solo")
	res, err := gdpr.Delete(app, u.Id, "solo", false)
	if err != nil {
		t.Fatal(err)
	}
	if res != (gdpr.DeleteResult{}) {
		t.Errorf("result = %+v", res)
	}
}

func TestDeleteWithoutBugTracker(t *testing.T) {
	app := gdprtest.NewApp(t, false)
	u := gdprtest.User(t, app, "solo")
	if _, err := gdpr.Delete(app, u.Id, "solo", false); err != nil {
		t.Fatalf("a missing bug tracker must be skipped: %v", err)
	}
}

func TestDeleteFailsOnOtherMissingCollections(t *testing.T) {
	w := newWorld(t)
	// A cascade-free collection nothing references can be dropped.
	col, _ := w.app.FindCollectionByNameOrId("iitc_tokens")
	if err := w.app.Delete(col); err != nil {
		t.Fatal(err)
	}
	if _, err := gdpr.Delete(w.app, w.alice.Id, "alice", true); err == nil {
		t.Fatal("delete succeeded with iitc_tokens missing")
	}
	if _, err := w.app.FindRecordById("users", w.alice.Id); err != nil {
		t.Fatalf("alice vanished despite the failure: %v", err)
	}
}

// A database failure partway through rolls back every earlier step,
// including the raw-SQL medias update.
func TestDeleteRollsBackOnFailure(t *testing.T) {
	w := newWorld(t)
	before := w.counts(t)

	// Fails on the very last step, after all the others have run.
	w.app.OnRecordDelete("users").BindFunc(func(e *core.RecordEvent) error {
		return errors.New("boom")
	})
	if _, err := gdpr.Delete(w.app, w.alice.Id, "alice", true); err == nil {
		t.Fatal("expected an error")
	}

	equalCounts(t, w.counts(t), before)
	m, _ := w.app.FindFirstRecordByData("medias", "media_id", "1")
	if m.GetString("uploader_ign") != "alice" || m.GetString("player") != w.alicePlayer.Id {
		t.Error("medias update was not rolled back")
	}
	if !json.Valid([]byte(m.GetString("original_data"))) || data(m)["inInventory"] == nil {
		t.Error("original_data update was not rolled back")
	}
}

func data(m *core.Record) map[string]any {
	var out map[string]any
	_ = json.Unmarshal([]byte(m.GetString("original_data")), &out)
	return out
}

// After the commit PocketBase removes files and joins any error into the
// result. The account is gone by then, so that must not read as a failure.
func TestDeleteSucceedsWhenOnlyPostCommitCleanupFails(t *testing.T) {
	w := newWorld(t)
	w.app.OnModelAfterDeleteSuccess("iitc_plugins").BindFunc(func(e *core.ModelEvent) error {
		return errors.New("file removal failed")
	})
	if _, err := gdpr.Delete(w.app, w.alice.Id, "alice", true); err != nil {
		t.Fatalf("committed delete reported as failed: %v", err)
	}
	if _, err := w.app.FindRecordById("users", w.alice.Id); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("alice still exists: %v", err)
	}
}

// user_nl_letters may be absent (optionalCollections); the other NL-1331 and
// account deletes must still go through.
func TestDeleteWithoutLettersCollection(t *testing.T) {
	w := newWorld(t)
	col, err := w.app.FindCollectionByNameOrId("user_nl_letters")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.app.Delete(col); err != nil {
		t.Fatal(err)
	}
	res, err := gdpr.Delete(w.app, w.alice.Id, "alice", true)
	if err != nil {
		t.Fatalf("a missing user_nl_letters must be skipped: %v", err)
	}
	if res.Nl1331LettersDeleted != 0 || res.Nl1331VisitsDeleted != 1 {
		t.Errorf("result = %+v", res)
	}
}
