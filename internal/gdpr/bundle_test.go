package gdpr_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dedo1911/ingress-plus-backend/internal/gdpr"
	"github.com/dedo1911/ingress-plus-backend/internal/gdpr/gdprtest"
	"github.com/pocketbase/pocketbase/core"
)

// buildFiles exports user and returns the Export map and the archive entries
// by name, in archive order.
func buildFiles(t testing.TB, app core.App, user *core.Record) (map[string]any, []string, map[string][]byte) {
	t.Helper()
	data, err := gdpr.Export(app, user)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := gdpr.BuildArchive(data, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatalf("not a valid zip: %v", err)
	}
	var names []string
	files := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, f.Name)
		files[f.Name] = body
	}
	return data, names, files
}

func TestArchiveHasTheThreeFilesAndUnchangedData(t *testing.T) {
	w := newWorld(t)
	user, _ := w.app.FindRecordById("users", w.alice.Id)
	data, names, files := buildFiles(t, w.app, user)

	if strings.Join(names, ",") != "report.html,data.json,data-dictionary.json" {
		t.Fatalf("entries = %v", names)
	}

	// data.json is the Export() map, nothing added or dropped.
	want, _ := json.Marshal(data)
	var wantV, gotV any
	_ = json.Unmarshal(want, &wantV)
	if err := json.Unmarshal(files["data.json"], &gotV); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(wantV, gotV) {
		t.Error("data.json differs from Export()")
	}
	if gotV.(map[string]any)["format"] != float64(1) {
		t.Error("format is not 1")
	}
}

func TestArchiveLeaksNothing(t *testing.T) {
	w := newWorld(t)
	user, _ := w.app.FindRecordById("users", w.alice.Id)
	_, _, files := buildFiles(t, w.app, user)

	for _, name := range []string{"data.json", "report.html", "data-dictionary.json"} {
		for _, v := range leakedValues(w) {
			if strings.Contains(string(files[name]), v) {
				t.Errorf("%s contains %q", name, v)
			}
		}
	}
	for _, k := range leakedKeys {
		if strings.Contains(string(files["data.json"]), k) {
			t.Errorf("data.json contains %q", k)
		}
	}
}

// Every key of data.json is explained, every explanation is filled in, and
// every field the schema lists reaches the dictionary.
func TestDictionaryCoversEveryExportedKey(t *testing.T) {
	w := newWorld(t)
	user, _ := w.app.FindRecordById("users", w.alice.Id)
	_, _, files := buildFiles(t, w.app, user)

	var data map[string]any
	if err := json.Unmarshal(files["data.json"], &data); err != nil {
		t.Fatal(err)
	}
	var dict struct {
		Version  int                       `json:"dictionaryVersion"`
		Format   int                       `json:"format"`
		Meta     map[string]map[string]any `json:"meta"`
		Sections map[string]struct {
			Label, Explanation string
			Fields             map[string]struct {
				Label, Kind, Explanation string
			}
			Omitted []struct{ Field, Label, Reason string }
		}
		Omitted []struct{ Field, Label, Reason string }
	}
	if err := json.Unmarshal(files["data-dictionary.json"], &dict); err != nil {
		t.Fatal(err)
	}
	if dict.Version != 1 || dict.Format != 1 {
		t.Errorf("versions = %d/%d", dict.Version, dict.Format)
	}

	// every schema field is in the dictionary with a label and an explanation
	roots := map[string]bool{}
	for _, s := range gdpr.Sections {
		roots[strings.SplitN(s.Key, ".", 2)[0]] = true
		d, ok := dict.Sections[s.Key]
		if !ok || d.Label == "" || d.Explanation == "" {
			t.Errorf("section %s missing or unexplained", s.Key)
		}
		for _, f := range s.Fields {
			df, ok := d.Fields[f.Name]
			if !ok || df.Label == "" || df.Explanation == "" || df.Kind == "" {
				t.Errorf("%s.%s missing or unexplained", s.Key, f.Name)
			}
		}
		for _, o := range d.Omitted {
			if o.Field == "" || o.Label == "" || o.Reason == "" {
				t.Errorf("%s has an incomplete omission %+v", s.Key, o)
			}
		}
	}
	for _, o := range dict.Omitted {
		if o.Label == "" || o.Reason == "" {
			t.Errorf("incomplete top-level omission %+v", o)
		}
	}

	// every key actually present in data.json has an entry
	for k := range data {
		if _, isMeta := dict.Meta[k]; !isMeta && !roots[k] {
			t.Errorf("top-level key %q is not documented", k)
		}
	}
	for _, m := range dict.Meta {
		if m["label"] == "" || m["explanation"] == "" {
			t.Errorf("meta entry incomplete: %v", m)
		}
	}
	for _, s := range gdpr.Sections {
		var rows []any
		switch v := lookupPath(data, s.Key).(type) {
		case map[string]any:
			rows = []any{v}
		case []any:
			rows = v
		default:
			t.Errorf("section %s is not in data.json", s.Key)
		}
		for _, r := range rows {
			for key := range r.(map[string]any) {
				if _, ok := dict.Sections[s.Key].Fields[key]; !ok {
					t.Errorf("data.json key %s.%s has no dictionary entry", s.Key, key)
				}
			}
		}
	}
}

func lookupPath(m map[string]any, path string) any {
	var cur any = m
	for _, p := range strings.Split(path, ".") {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[p]
	}
	return cur
}

func TestReportIsInertAndEscapesUserText(t *testing.T) {
	app := gdprtest.NewApp(t, true)
	evil := `</td><script>alert(1)</script>`
	u := gdprtest.User(t, app, "evil")
	// Username validation would refuse this; force it in, as hostile data
	// could arrive through any path that bypassed it.
	if _, err := app.DB().NewQuery("UPDATE users SET username = {:u} WHERE id = {:id}").Bind(map[string]any{"u": evil, "id": u.Id}).Execute(); err != nil {
		t.Fatal(err)
	}
	u, _ = app.FindRecordById("users", u.Id)
	b := gdprtest.Create(t, app, "badges", map[string]any{"title": `<img src=x onerror=alert(2)>`})
	gdprtest.Create(t, app, "user_badges", map[string]any{"user": u.Id, "badge": b.Id})
	_, _, files := buildFiles(t, app, u)

	report := string(files["report.html"])
	if strings.Contains(report, "<script") || strings.Contains(report, "<img") {
		t.Error("report contains unescaped markup")
	}
	if !strings.Contains(report, "&lt;script&gt;alert(1)") || !strings.Contains(report, "&lt;img src=x") {
		t.Error("user text is missing or not escaped")
	}
	if !strings.Contains(report, `content="default-src 'none'; style-src 'unsafe-inline'"`) {
		t.Error("missing Content-Security-Policy")
	}
	for _, external := range []string{"http://", "https://"} {
		for _, link := range []string{`href="` + external, `src="` + external} {
			if strings.Contains(report, link) {
				t.Errorf("report makes an external reference: %s", link)
			}
		}
	}
}

func TestAPIKeysAreFullInDataAndMaskedInReport(t *testing.T) {
	w := newWorld(t)
	user, _ := w.app.FindRecordById("users", w.alice.Id)
	_, _, files := buildFiles(t, w.app, user)

	const key = "ALICE-AGENTSTATS-KEY"
	if !strings.Contains(string(files["data.json"]), key) {
		t.Error("data.json lacks the full API key")
	}
	report := string(files["report.html"])
	if strings.Contains(report, key) {
		t.Error("report.html shows the full API key")
	}
	if !strings.Contains(report, "••••-KEY") || !strings.Contains(report, "Sensitive") {
		t.Error("report.html lacks the masked key or the Sensitive badge")
	}
	if !strings.Contains(report, "not set") {
		t.Error("report.html does not say the unset keys are not set")
	}
}

func TestBigExportBuildsAValidArchive(t *testing.T) {
	app := gdprtest.NewApp(t, true)
	u := gdprtest.User(t, app, "heavy")
	p := gdprtest.Create(t, app, "players", map[string]any{"player_hash": "h", "user": u.Id})
	b := gdprtest.Create(t, app, "badges", map[string]any{"title": "B"})
	for i := range 400 {
		gdprtest.Create(t, app, "user_badges", map[string]any{"user": u.Id, "badge": b.Id, "tier": i % 5})
		gdprtest.Create(t, app, "media_uploads", map[string]any{"media_url_id": fmt.Sprint(i), "uploader_ign": "heavy", "player": p.Id})
	}
	_, _, files := buildFiles(t, app, u)

	var data map[string]any
	if err := json.Unmarshal(files["data.json"], &data); err != nil {
		t.Fatal(err)
	}
	if n := len(data["badges"].([]any)); n != 400 {
		t.Errorf("badges = %d", n)
	}
	// header rows + 400 + 400 data rows at least
	if n := strings.Count(string(files["report.html"]), "<tr>"); n < 800 {
		t.Errorf("report has %d rows", n)
	}
}
