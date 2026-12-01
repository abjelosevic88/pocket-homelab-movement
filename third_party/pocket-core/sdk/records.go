package sdk

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// Listed fields only (docs/records.md). An app's full export (move:export)
// carries everything, file contents and message bodies included: it is what
// Pocket Move needs. A reader that only analyses, such as Pocket Insights,
// must never receive those. Records is a route that filters at the source:
//
//	GET /api/v1/pocket/records        scope pocket:records
//
// The app lists, per kind of record, the fields it lets out (an allowlist).
// The SDK sends every record of the person, cut down to exactly those
// fields: anything not listed (a body, a file, a note, an address) never
// leaves the app, whatever the app's own structs carry. A string longer than
// MaxRecordString is left out too, and counted.
//
// The answer has the change feed's shape (a full listing: every record is
// an upsert, anything a reader holds that is not listed is gone), with the
// contract version (schema_version) and the allowlist in its meta, so a
// reader can refuse a contract it does not know instead of misreading it.
//
// The scope is its own: a person who switches on pocket:records for a reader
// lets out the listed fields and nothing else; the export stays closed.

// RecordsPath is where an app serves its listed fields.
const RecordsPath = "/api/v1/pocket/records"

// ScopeRecords reaches RecordsPath (GET) and nothing else.
const ScopeRecords = "pocket:records"

// RecordsFormat names the document format.
const RecordsFormat = "pocket-records/1"

// MaxRecordString is the longest string value sent (bytes); a longer one is
// left out of the record (a title or a name is never this long; a body is).
const MaxRecordString = 4096

// RecordKind is one kind of record and the fields it lets out.
type RecordKind struct {
	Kind string
	// Fields are the field paths sent, in the record's JSON: "title",
	// "place.name" (a field of an object), "tags[]" (a list of plain values),
	// "attachments[].mime" (a field of each object in a list). An object or
	// a list of objects is sent only through the fields listed under it.
	Fields []string
	// List returns every record of this kind the person sees, by id, each
	// as the app would write it (a struct or a map; it is encoded as JSON,
	// then cut down to Fields).
	List func(r *http.Request) (map[string]any, error)
}

// Records is an app's route of listed fields.
type Records struct {
	// Schema is the contract version (schema_version). Raise it when a
	// listed field changes its meaning or shape; a reader refuses versions
	// it does not know.
	Schema string
	// Meta are the app's top-level facts (app, version, home currency…).
	// Only plain values (text, numbers, true/false) are sent.
	Meta  func(r *http.Request) (map[string]any, error)
	Kinds []RecordKind
}

// RecordList is one answer.
type RecordList struct {
	Format   string         `json:"format"`
	Full     bool           `json:"full"`     // always: a complete inventory
	Complete bool           `json:"complete"` // every kind was listed to the end
	Cursor   string         `json:"cursor"`   // empty: there is no "since"
	Reset    bool           `json:"reset"`
	More     bool           `json:"more"`
	Filtered bool           `json:"filtered"` // cut down at the source to the listed fields
	Meta     map[string]any `json:"meta"`
	Changes  []RecordEntry  `json:"changes"`
}

// RecordEntry is one record of the listing (the change feed's entry shape:
// op is always "upsert").
type RecordEntry struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Op     string `json:"op"`
	Record any    `json:"record"`
}

// Offer is the manifest offer for pocket:records; add it to Manifest.Offers.
func (rs *Records) Offer() Offer {
	return Offer{Scope: ScopeRecords, Name: "Read the listed fields of your records",
		Description: "Only the fields this app lists for analysis; never file contents, message bodies or notes"}
}

// Contract is the allowlist: kind → fields (for the app's contract test and
// the answer's meta).
func (rs *Records) Contract() map[string][]string {
	out := map[string][]string{}
	for _, k := range rs.Kinds {
		out[k.Kind] = append([]string(nil), k.Fields...)
	}
	return out
}

// Read builds one answer for the person the request acts for.
func (rs *Records) Read(r *http.Request) (*RecordList, error) {
	if rs.Schema == "" {
		return nil, fmt.Errorf("records: no schema version")
	}
	out := &RecordList{Format: RecordsFormat, Full: true, Complete: true, Filtered: true, Meta: map[string]any{}, Changes: []RecordEntry{}}
	if rs.Meta != nil {
		m, err := rs.Meta(r)
		if err != nil {
			return nil, err
		}
		for k, v := range m {
			switch x := v.(type) {
			case string:
				if len(x) <= MaxRecordString {
					out.Meta[k] = x
				}
			case bool, int, int64, float64, json.Number:
				out.Meta[k] = x
			}
		}
	}
	out.Meta["schema_version"] = rs.Schema
	out.Meta["fields"] = rs.Contract()
	cut, n := 0, 0
	for _, k := range rs.Kinds {
		recs, err := k.List(r)
		if err != nil {
			return nil, fmt.Errorf("records: listing %s: %w", k.Kind, err)
		}
		ids := make([]string, 0, len(recs))
		for id := range recs {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return recordIDLess(ids[i], ids[j]) })
		allow := allowSet(k.Fields)
		for _, id := range ids {
			v, c, err := projectRecord(recs[id], allow)
			if err != nil {
				return nil, fmt.Errorf("records: %s %s: %w", k.Kind, id, err)
			}
			cut += c
			n++
			out.Changes = append(out.Changes, RecordEntry{Kind: k.Kind, ID: id, Op: "upsert", Record: v})
		}
	}
	out.Meta["count"] = n
	out.Meta["cut"] = cut
	return out, nil
}

// Handler serves RecordsPath. Mount it behind the app's normal auth; a link
// token reaches it through LinkAllows (pocket:records).
func (rs *Records) Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		out, err := rs.Read(r)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "the records could not be read"})
			return
		}
		_ = json.NewEncoder(w).Encode(out)
	}
}

// LinkAllows reports whether a link token with these scopes may read the
// route: GET RecordsPath with pocket:records, nothing else.
func (rs *Records) LinkAllows(scopes []string, r *http.Request) bool {
	if rs == nil || r == nil || r.URL.Path != RecordsPath || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		return false
	}
	for _, s := range scopes {
		if s == ScopeRecords {
			return true
		}
	}
	return false
}

// allowed holds every allowed path and every prefix that leads to one.
type allowed struct {
	leaf   map[string]bool // a plain value (or a list of plain values) may be sent
	parent map[string]bool // an object or list of objects that has listed fields
}

func allowSet(fields []string) allowed {
	a := allowed{leaf: map[string]bool{}, parent: map[string]bool{}}
	for _, f := range fields {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		a.leaf[strings.TrimSuffix(f, "[]")] = true
		a.leaf[f] = true
		for i := 0; i < len(f); i++ {
			if f[i] == '.' {
				a.parent[f[:i]] = true
			}
		}
	}
	return a
}

// ProjectRecord cuts one record down to the listed fields (see
// RecordKind.Fields) and leaves out strings over MaxRecordString; cut counts
// the strings left out for length.
func ProjectRecord(v any, fields []string) (any, int, error) {
	return projectRecord(v, allowSet(fields))
}

func projectRecord(v any, allow allowed) (any, int, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, 0, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var x any
	if err := dec.Decode(&x); err != nil {
		return nil, 0, err
	}
	obj, ok := x.(map[string]any)
	if !ok {
		return nil, 0, fmt.Errorf("a record is not an object")
	}
	cut := 0
	return projectObject(obj, "", allow, &cut), cut, nil
}

func projectObject(obj map[string]any, prefix string, allow allowed, cut *int) map[string]any {
	out := map[string]any{}
	for k, v := range obj {
		p := k
		if prefix != "" {
			p = prefix + "." + k
		}
		if pv, ok := projectValue(v, p, allow, cut); ok {
			out[k] = pv
		}
	}
	return out
}

func projectValue(v any, p string, allow allowed, cut *int) (any, bool) {
	switch x := v.(type) {
	case map[string]any:
		if !allow.parent[p] {
			return nil, false
		}
		return projectObject(x, p, allow, cut), true
	case []any:
		ap := p + "[]"
		var out []any
		for _, e := range x {
			switch ev := e.(type) {
			case map[string]any:
				if allow.parent[ap] {
					out = append(out, projectObject(ev, ap, allow, cut))
				}
			case []any:
				// lists of lists are never sent
			default:
				if allow.leaf[p] || allow.leaf[ap] {
					if s, ok := ev.(string); ok && len(s) > MaxRecordString {
						*cut++
						continue
					}
					out = append(out, ev)
				}
			}
		}
		if out == nil {
			if !allow.leaf[p] && !allow.parent[ap] {
				return nil, false
			}
			out = []any{}
		}
		return out, true
	case string:
		if !allow.leaf[p] {
			return nil, false
		}
		if len(x) > MaxRecordString {
			*cut++
			return nil, false
		}
		return x, true
	default: // numbers, true/false, null
		if !allow.leaf[p] {
			return nil, false
		}
		return x, true
	}
}

// RecordPaths lists every field path present in a record as sent (for a
// contract test: every listed field should be present in the test data).
func RecordPaths(rec any) []string {
	seen := map[string]bool{}
	var walk func(v any, p string)
	walk = func(v any, p string) {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				q := k
				if p != "" {
					q = p + "." + k
				}
				walk(e, q)
			}
		case []any:
			if len(x) == 0 {
				seen[p+"[]"] = true
			}
			for _, e := range x {
				if _, ok := e.(map[string]any); ok {
					walk(e, p+"[]")
				} else {
					seen[p+"[]"] = true
				}
			}
		default:
			seen[p] = true
		}
	}
	if raw, err := json.Marshal(rec); err == nil {
		var x any
		if json.Unmarshal(raw, &x) == nil {
			walk(x, "")
		}
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// recordIDLess orders ids numerically when both are numbers.
func recordIDLess(a, b string) bool {
	x, e1 := strconv.ParseInt(a, 10, 64)
	y, e2 := strconv.ParseInt(b, 10, 64)
	if e1 == nil && e2 == nil {
		return x < y
	}
	if (e1 == nil) != (e2 == nil) {
		return e1 == nil
	}
	return a < b
}
