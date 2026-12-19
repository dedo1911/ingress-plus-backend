package gdpr

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"strings"
	"time"
)

// The three entries of the export archive. The names are fixed so a reader (or
// a script) always knows where to look.
const (
	ReportFile     = "report.html"
	DataFile       = "data.json"
	DictionaryFile = "data-dictionary.json"
)

// DictionaryVersion is bumped when the layout of data-dictionary.json changes.
const DictionaryVersion = 1

//go:embed report.html.tmpl
var reportTemplateSource string

var reportTemplate = template.Must(template.New("report").Parse(reportTemplateSource))

// BuildArchive turns the result of Export into the downloadable ZIP:
// data.json (the machine-readable export, Art. 20), report.html (the same data
// in a form a person can read, Art. 15) and data-dictionary.json (what every
// field means and what was left out).
//
// It is built entirely in memory so a failure surfaces before any response
// byte is written and the caller can still answer with a clean JSON error.
func BuildArchive(data map[string]any, generatedAt time.Time) ([]byte, error) {
	dataJSON, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encoding data.json: %w", err)
	}

	// The report is rendered from the JSON that was just written, not from the
	// Go values: that way it shows exactly what data.json contains, and every
	// value is one of the plain JSON types.
	var generic map[string]any
	dec := json.NewDecoder(bytes.NewReader(dataJSON))
	dec.UseNumber()
	if err := dec.Decode(&generic); err != nil {
		return nil, fmt.Errorf("decoding data.json: %w", err)
	}

	dictJSON, err := json.MarshalIndent(Dictionary(), "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encoding dictionary: %w", err)
	}

	var report bytes.Buffer
	if err := reportTemplate.Execute(&report, buildReportView(generic, generatedAt)); err != nil {
		return nil, fmt.Errorf("rendering report: %w", err)
	}

	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, entry := range []struct {
		name string
		body []byte
	}{
		{ReportFile, report.Bytes()},
		{DataFile, dataJSON},
		{DictionaryFile, dictJSON},
	} {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: entry.name, Method: zip.Deflate, Modified: generatedAt})
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(entry.body); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Dictionary builds data-dictionary.json from the schema.
func Dictionary() map[string]any {
	sections := make(map[string]any, len(Sections))
	for _, s := range Sections {
		fields := make(map[string]any, len(s.Fields))
		for _, f := range s.Fields {
			fields[f.Name] = map[string]any{
				"label": f.Label, "kind": f.Kind, "sensitive": f.Sensitive, "explanation": f.Explanation,
			}
		}
		omitted := make([]map[string]string, 0, len(s.Omitted))
		for _, o := range s.Omitted {
			omitted = append(omitted, map[string]string{"field": o.Field, "label": o.Label, "reason": o.Reason})
		}
		sections[s.Key] = map[string]any{
			"label": s.Label, "explanation": s.Explanation, "single": s.Single,
			"fields": fields, "omitted": omitted,
		}
	}

	meta := make(map[string]any, len(metaFields))
	for _, m := range metaFields {
		meta[m.Name] = map[string]string{"label": m.Label, "explanation": m.Explanation}
	}
	omitted := make([]map[string]string, 0, len(outsideSections))
	for _, o := range outsideSections {
		omitted = append(omitted, map[string]string{"field": o.Field, "label": o.Label, "reason": o.Reason})
	}
	return map[string]any{
		"dictionaryVersion": DictionaryVersion,
		"format":            ExportFormat,
		"meta":              meta,
		"sections":          sections,
		"omitted":           omitted,
	}
}

// --- report view model ------------------------------------------------------

type reportView struct {
	Username, ExportedAt, GeneratedAt string
	Summary                           []summaryRow
	Sections                          []sectionView
	Omitted                           []Omission
}

type summaryRow struct {
	Label string
	Count int
}

type sectionView struct {
	Anchor, Label, Explanation string
	Single                     bool
	Count                      int
	Fields                     []Field // the legend: every field, explained once
	Columns                    []Field // list sections: the columns that hold any data
	Rows                       [][]cellView
	Omitted                    []Omission
}

// cellView is one rendered value. Everything in it is plain text for
// html/template to escape; none of it is ever marked as trusted HTML.
type cellView struct {
	Text      string // the value as shown; empty means "nothing"
	ISO       string // timestamps: the exact UTC time
	Pre       string // long JSON, shown pretty-printed inside a collapsed block
	Sensitive bool
}

func buildReportView(data map[string]any, generatedAt time.Time) reportView {
	v := reportView{
		ExportedAt:  asString(data["exportedAt"]),
		GeneratedAt: generatedAt.UTC().Format("2 Jan 2006, 15:04 UTC"),
		Omitted:     outsideSections,
	}
	if account, ok := data["account"].(map[string]any); ok {
		v.Username = asString(account["username"])
		if v.Username == "" {
			v.Username = asString(account["email"])
		}
	}

	for _, s := range Sections {
		raw := lookup(data, s.Key)
		var records []map[string]any
		switch t := raw.(type) {
		case map[string]any:
			records = []map[string]any{t}
		case []any:
			for _, item := range t {
				if m, ok := item.(map[string]any); ok {
					records = append(records, m)
				}
			}
		}

		sv := sectionView{
			Anchor: strings.ReplaceAll(s.Key, ".", "-"), Label: s.Label, Explanation: s.Explanation,
			Single: s.Single, Count: len(records), Fields: s.Fields, Omitted: s.Omitted,
		}
		if s.Single {
			// One object: a row per field, so the value sits next to its explanation.
			sv.Count = 1
		} else {
			v.Summary = append(v.Summary, summaryRow{s.Label, len(records)})
			sv.Columns = usedColumns(s, records)
			for _, rec := range records {
				row := make([]cellView, len(sv.Columns))
				for i, f := range sv.Columns {
					row[i] = renderCell(f, rec[f.Name])
				}
				sv.Rows = append(sv.Rows, row)
			}
		}
		if s.Single && len(records) == 1 {
			for _, f := range s.Fields {
				sv.Rows = append(sv.Rows, []cellView{renderCell(f, records[0][f.Name])})
			}
		}
		v.Sections = append(v.Sections, sv)
	}
	return v
}

// usedColumns drops columns that are empty in every row, so a table is not
// padded with fields that never hold anything for this person. The legend
// still lists them.
func usedColumns(s *Section, records []map[string]any) []Field {
	if len(records) == 0 {
		return s.Fields
	}
	var cols []Field
	for _, f := range s.Fields {
		for _, rec := range records {
			if renderCell(f, rec[f.Name]).Text != "" || renderCell(f, rec[f.Name]).Pre != "" {
				cols = append(cols, f)
				break
			}
		}
	}
	return cols
}

func lookup(data map[string]any, path string) any {
	var cur any = data
	for _, part := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[part]
	}
	return cur
}

func asString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case json.Number:
		return t.String()
	case bool:
		if t {
			return "true"
		}
		return "false"
	default:
		b, _ := json.Marshal(t)
		return string(b)
	}
}

var timestampLayouts = []string{"2006-01-02 15:04:05.000Z", time.RFC3339Nano, "2006-01-02 15:04:05Z"}

func renderCell(f Field, v any) cellView {
	if v == nil {
		return cellView{}
	}
	switch f.Kind {
	case KindBoolean:
		if b, ok := v.(bool); ok {
			if b {
				return cellView{Text: "Yes"}
			}
			return cellView{Text: "No"}
		}
	case KindCredential:
		s := asString(v)
		if s == "" {
			return cellView{Text: "not set", Sensitive: true}
		}
		return cellView{Text: maskSecret(s), Sensitive: true}
	case KindTimestamp:
		s := asString(v)
		if s == "" {
			return cellView{}
		}
		for _, layout := range timestampLayouts {
			if t, err := time.Parse(layout, s); err == nil {
				return cellView{Text: t.UTC().Format("2 Jan 2006, 15:04 UTC"), ISO: t.UTC().Format(time.RFC3339)}
			}
		}
		return cellView{Text: s}
	case KindJSON:
		if s, ok := v.(string); ok && s == "" {
			return cellView{}
		}
		pretty, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return cellView{Text: asString(v)}
		}
		return cellView{Pre: string(pretty)}
	}

	if list, ok := v.([]any); ok {
		parts := make([]string, 0, len(list))
		for _, item := range list {
			parts = append(parts, asString(item))
		}
		return cellView{Text: strings.Join(parts, ", ")}
	}
	return cellView{Text: asString(v)}
}

// maskSecret hides all but the last four characters. A value too short for that
// to be safe is hidden entirely.
func maskSecret(s string) string {
	r := []rune(s)
	if len(r) < 8 {
		return "••••"
	}
	return "••••" + string(r[len(r)-4:])
}
