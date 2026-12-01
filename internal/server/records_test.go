package server

import (
	"encoding/json"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
	"github.com/abjelosevic88/pocket-homelab-movement/internal/store"
)

// newRecordsBox gives alice (in Sarajevo) places, a privacy zone round her
// home, stays, journeys with a route, a day summary and a raw point, each
// with an address, a note or a route that must never be listed; bob has his
// own of each.
func newRecordsBox(t *testing.T) *moveBox {
	t.Helper()
	b := newMoveBox(t)
	ctx := t.Context()
	st := b.s.store
	loc, _ := time.LoadLocation("Europe/Sarajevo")
	set, _ := st.GetSettings(ctx, b.alice.ID)
	set.Timezone = "Europe/Sarajevo"
	if err := st.SaveUserSettings(ctx, b.alice.ID, set); err != nil {
		t.Fatal(err)
	}
	at := func(s string) int64 {
		tm, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
		if err != nil {
			t.Fatal(err)
		}
		return tm.Unix()
	}
	place := func(uid int64, p store.Place) int64 {
		p.UserID = uid
		if err := st.CreatePlace(ctx, &p); err != nil {
			t.Fatal(err)
		}
		return p.ID
	}
	home := place(b.alice.ID, store.Place{Name: "Home", Kind: store.PlaceSaved, Category: "home", Lat: 43.851234, Lng: 18.392187, Radius: 80,
		Address: "Ferhadija 12", City: "Sarajevo", Country: "BA", Notes: "spare key under the mat"})
	cafe := place(b.alice.ID, store.Place{Name: "Cafe Tito", Kind: store.PlaceDiscovered, Category: "food", Lat: 43.856321, Lng: 18.401187, Radius: 40,
		Address: "Titova 7", City: "Sarajevo", Country: "BA", Notes: "the best burek"})
	place(b.alice.ID, store.Place{Name: "Clinic Vita", Kind: store.PlaceSaved, Category: "health", Lat: 43.860111, Lng: 18.410222, City: "Sarajevo", Country: "BA", Hidden: true})
	if err := st.SavePrivacyZone(ctx, &store.PrivacyZone{UserID: b.alice.ID, Name: "home", Lat: 43.8512, Lng: 18.3921, Radius: 200}); err != nil {
		t.Fatal(err)
	}
	if err := st.ApplyRebuild(ctx, b.alice.ID, store.Rebuild{From: at("2026-11-19 00:00"), To: at("2026-11-22 00:00"), Tracks: []store.Track{
		{StartTS: at("2026-11-20 08:00"), EndTS: at("2026-11-20 08:20"), Distance: 5432, Mode: "driving", ElevationGain: 41.4, Countries: "BA",
			StartLat: 43.851234, StartLng: 18.392187, EndLat: 43.856321, EndLng: 18.401187, Polyline: "_p~iF~ps|U_ulLnnqC"},
		{StartTS: at("2026-11-20 09:35"), EndTS: at("2026-11-20 09:50"), Distance: 1200, Mode: "walking", Countries: "BA"},
	}}); err != nil {
		t.Fatal(err)
	}
	visit := func(uid int64, place *int64, from, to int64, status, name, notes string) {
		v := store.Visit{UserID: uid, PlaceID: place, StartTS: from, EndTS: to, Status: status, Name: name, Notes: notes, Lat: 43.851234, Lng: 18.392187, Manual: true}
		if err := st.CreateVisit(ctx, &v); err != nil {
			t.Fatal(err)
		}
	}
	visit(b.alice.ID, &home, at("2026-11-19 22:00"), at("2026-11-20 07:58"), store.VisitConfirmed, "", "")
	visit(b.alice.ID, &cafe, at("2026-11-20 08:22"), at("2026-11-20 09:35"), store.VisitSuggested, "", "with Amar, talked about the move")
	visit(b.alice.ID, nil, at("2026-11-20 12:00"), at("2026-11-20 12:30"), store.VisitConfirmed, "Bench by the river", "")
	visit(b.alice.ID, &cafe, at("2026-11-20 13:00"), at("2026-11-20 13:30"), store.VisitDeclined, "", "")
	if err := st.SaveDays(ctx, b.alice.ID, []store.Day{{Date: "2026-11-20", Points: 40, Distance: 6632, MovingS: 2100, Visits: 3,
		Countries: []string{"BA"}, Places: []int64{home, cafe}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertPoints(ctx, b.alice.ID, []store.Point{{TS: at("2026-11-20 08:10"), Lat: 43.853377, Lng: 18.395511, Source: "test"}}); err != nil {
		t.Fatal(err)
	}

	bobs := place(b.bob.ID, store.Place{Name: "Bob's Garage", Kind: store.PlaceSaved, Lat: 44.1, Lng: 17.9, City: "Zenica"})
	visit(b.bob.ID, &bobs, at("2026-11-21 10:00"), at("2026-11-21 11:00"), store.VisitConfirmed, "", "bob's own note")
	if err := st.ApplyRebuild(ctx, b.bob.ID, store.Rebuild{From: at("2026-11-21 00:00"), To: at("2026-11-22 00:00"), Tracks: []store.Track{
		{StartTS: at("2026-11-21 09:00"), EndTS: at("2026-11-21 09:40"), Distance: 77777, Mode: "train"},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveDays(ctx, b.bob.ID, []store.Day{{Date: "2026-11-21", Points: 3, Distance: 77777, Visits: 1}}); err != nil {
		t.Fatal(err)
	}
	return b
}

// TestRecordsContract: pocket:records lists alice's places, stays,
// journeys and days, cut down to the listed fields, and nothing of bob's,
// no address, note, route or position.
func TestRecordsContract(t *testing.T) {
	b := newRecordsBox(t)
	code, body := b.do("pcx_alice_records", "GET", core.RecordsPath, "", nil)
	if code != 200 {
		t.Fatalf("records → %d %s", code, body)
	}
	if path := os.Getenv("MOVEMENT_RECORDS_FIXTURE"); path != "" {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var out struct {
		Format   string         `json:"format"`
		Filtered bool           `json:"filtered"`
		Full     bool           `json:"full"`
		Meta     map[string]any `json:"meta"`
		Changes  []struct {
			Kind   string         `json:"kind"`
			ID     string         `json:"id"`
			Record map[string]any `json:"record"`
		} `json:"changes"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if out.Format != "pocket-records/1" || !out.Filtered || !out.Full || out.Meta["schema_version"] != "1" || out.Meta["app"] != "pocket-movement" {
		t.Fatalf("head: %s", body)
	}
	// every listed field is filled by the test data
	seen := map[string]map[string]bool{}
	count := map[string]int{}
	byKey := map[string]map[string]any{}
	for _, c := range out.Changes {
		if seen[c.Kind] == nil {
			seen[c.Kind] = map[string]bool{}
		}
		for _, p := range core.RecordPaths(c.Record) {
			seen[c.Kind][p] = true
		}
		count[c.Kind]++
		byKey[c.Kind+":"+c.ID] = c.Record
	}
	for kind, fields := range records.Contract() {
		for _, f := range fields {
			if !seen[kind][f] {
				t.Errorf("%s.%s is listed but in no record", kind, f)
			}
		}
	}
	if count["place"] != 3 || count["visit"] != 3 || count["journey"] != 2 || count["day"] != 1 {
		t.Fatalf("counts %v", count)
	}
	// nothing of bob's, nothing private
	for _, bad := range []string{"Bob's Garage", "Zenica", "77.78", "bob's own note", "Ferhadija", "Titova", "spare key", "burek", "with Amar",
		"_p~iF", "43.851234", "43.856321", "43.853377", "18.395511", "polyline", "address", "notes", "radius"} {
		if strings.Contains(body, bad) {
			t.Errorf("the answer holds %q", bad)
		}
	}
	// the café's spot is rounded; home is in a privacy zone and has none
	var cafe, home map[string]any
	for k, r := range byKey {
		if strings.HasPrefix(k, "place:") {
			switch r["name"] {
			case "Cafe Tito":
				cafe = r
			case "Home":
				home = r
			}
		}
	}
	if cafe["lat"] != 43.856 || cafe["lng"] != 18.401 || cafe["city"] != "Sarajevo" || cafe["visits"] != float64(1) {
		t.Errorf("cafe %v", cafe)
	}
	if home["lat"] != nil || home["lng"] != nil {
		t.Errorf("home in a privacy zone has a spot: %v", home)
	}
	// the drive went from home to the café
	var drive map[string]any
	for k, r := range byKey {
		if strings.HasPrefix(k, "journey:") && r["mode"] == "driving" {
			drive = r
		}
	}
	if drive["from_place"] != "Home" || drive["to_place"] != "Cafe Tito" || drive["distance_km"] != 5.43 || drive["minutes"] != float64(20) ||
		drive["start"] != "2026-11-20T08:00:00+01:00" || drive["day"] != "2026-11-20" || drive["elevation_gain_m"] != float64(41) {
		t.Errorf("drive %v", drive)
	}
	if d := byKey["day:2026-11-20"]; d["distance_km"] != 6.63 || d["moving_minutes"] != float64(35) || d["places"] != float64(2) {
		t.Errorf("day %v", d)
	}
	// bob sees his own only
	_, bobBody := b.do("pcx_bob_records", "GET", core.RecordsPath, "", nil)
	if !strings.Contains(bobBody, "Bob's Garage") || strings.Contains(bobBody, "Cafe Tito") {
		t.Errorf("bob's answer: %s", bobBody)
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	t.Logf("records: %v", keys)
}

// TestRecordsLinkScopes: pocket:records reaches the route and nothing else;
// move:export does not reach it.
func TestRecordsLinkScopes(t *testing.T) {
	b := newRecordsBox(t)
	for _, c := range []struct {
		tok, method, path string
		want              int
	}{
		{"pcx_alice_records", "GET", core.RecordsPath, 200},
		{"pcx_alice_records", "GET", "/api/v1/export.geojson", 403},
		{"pcx_alice_records", "GET", "/api/v1/export.csv", 403},
		{"pcx_alice_records", "GET", core.PortablePath, 403},
		{"pcx_alice_records", "GET", "/api/v1/places", 403},
		{"pcx_alice_records", "GET", "/api/v1/timeline", 403},
		{"pcx_alice_records", "GET", "/api/v1/points", 403},
		{"pcx_alice_records", "POST", core.RecordsPath, 405}, // GET only
		{"pcx_alice_export", "GET", core.RecordsPath, 403},
		{"pcx_alice_read", "GET", core.RecordsPath, 403},
		{"pcx_alice_export", "GET", "/api/v1/export.geojson", 200},
	} {
		if code, body := b.do(c.tok, c.method, c.path, "", nil); code != c.want {
			t.Errorf("%s %s %s → %d, want %d (%.200s)", c.tok, c.method, c.path, code, c.want, body)
		}
	}
}
