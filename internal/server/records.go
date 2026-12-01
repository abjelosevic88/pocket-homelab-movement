package server

import (
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
	"github.com/abjelosevic88/pocket-homelab-movement/internal/geo"
	"github.com/abjelosevic88/pocket-homelab-movement/internal/store"
)

// Listed fields only (docs/records.md in pocket-homelab-core): what a
// reader that analyses, such as Pocket Insights, may read here through
// pocket:records. Places by name, city and country with their spot rounded
// to 3 decimals (about 100 m; left out entirely for a place inside one of
// the person's privacy zones), visits, journeys and day summaries by time,
// distance and mode. Never a recorded position, a route, an address or a
// note.
//
// records (no server) is the contract, for linkAllows and the manifest;
// s.records lists through the running server.
var records = recordsFor(nil)

func recordsFor(s *Server) *core.Records {
	return &core.Records{
		Schema: "1",
		Meta: func(r *http.Request) (map[string]any, error) {
			return map[string]any{"app": "pocket-movement", "version": Version, "distance_unit": "km"}, nil
		},
		Kinds: []core.RecordKind{
			{Kind: "place", Fields: []string{"id", "name", "kind", "category", "city", "country", "lat", "lng", "hidden",
				"visits", "total_minutes", "first_visit", "last_visit", "created_at", "updated_at"}, List: s.recordPlaces},
			{Kind: "visit", Fields: []string{"id", "place_id", "place", "city", "country", "day", "start", "end", "minutes", "status", "manual"}, List: s.recordVisits},
			{Kind: "journey", Fields: []string{"id", "day", "start", "end", "minutes", "distance_km", "mode", "countries[]", "elevation_gain_m",
				"from_place_id", "from_place", "to_place_id", "to_place"}, List: s.recordJourneys},
			{Kind: "day", Fields: []string{"date", "distance_km", "moving_minutes", "visits", "places", "countries[]"}, List: s.recordDays},
		},
	}
}

type recordPlace struct {
	ID           int64    `json:"id"`
	Name         string   `json:"name"`
	Kind         string   `json:"kind"`
	Category     string   `json:"category"`
	City         string   `json:"city"`
	Country      string   `json:"country"`
	Lat          *float64 `json:"lat"`
	Lng          *float64 `json:"lng"`
	Hidden       bool     `json:"hidden"`
	Visits       int      `json:"visits"`
	TotalMinutes int64    `json:"total_minutes"`
	FirstVisit   string   `json:"first_visit"`
	LastVisit    string   `json:"last_visit"`
	CreatedAt    string   `json:"created_at"`
	UpdatedAt    string   `json:"updated_at"`
}

type recordVisit struct {
	ID      int64  `json:"id"`
	PlaceID *int64 `json:"place_id"`
	Place   string `json:"place"`
	City    string `json:"city"`
	Country string `json:"country"`
	Day     string `json:"day"` // the local day it began (YYYY-MM-DD), for /timeline/{day}
	Start   string `json:"start"`
	End     string `json:"end"`
	Minutes int64  `json:"minutes"`
	Status  string `json:"status"`
	Manual  bool   `json:"manual"`
}

type recordJourney struct {
	ID             int64    `json:"id"`
	Day            string   `json:"day"`
	Start          string   `json:"start"`
	End            string   `json:"end"`
	Minutes        int64    `json:"minutes"`
	DistanceKm     float64  `json:"distance_km"`
	Mode           string   `json:"mode"`
	Countries      []string `json:"countries"`
	ElevationGainM float64  `json:"elevation_gain_m"`
	FromPlaceID    *int64   `json:"from_place_id"`
	FromPlace      string   `json:"from_place"`
	ToPlaceID      *int64   `json:"to_place_id"`
	ToPlace        string   `json:"to_place"`
}

type recordDaySummary struct {
	Date          string   `json:"date"`
	DistanceKm    float64  `json:"distance_km"`
	MovingMinutes int64    `json:"moving_minutes"`
	Visits        int      `json:"visits"`
	Places        int      `json:"places"`
	Countries     []string `json:"countries"`
}

// recordTime is a unix time in the person's own zone (RFC 3339); "" for 0.
func recordTime(ts int64, loc *time.Location) string {
	if ts <= 0 {
		return ""
	}
	return time.Unix(ts, 0).In(loc).Format(time.RFC3339)
}

// recordDay is the local day of a unix time (YYYY-MM-DD).
func recordDay(ts int64, loc *time.Location) string {
	return time.Unix(ts, 0).In(loc).Format("2006-01-02")
}

func round3(f float64) float64 { return math.Round(f*1000) / 1000 }

func (s *Server) recordPlaces(r *http.Request) (map[string]any, error) {
	ctx := r.Context()
	uid := userFrom(ctx).ID
	_, loc := s.userLoc(ctx, uid)
	places, err := s.store.ListPlaces(ctx, uid, store.PlaceQuery{IncludeHidden: true})
	if err != nil {
		return nil, err
	}
	zones, err := s.store.PrivacyZones(ctx, uid)
	if err != nil {
		return nil, err
	}
	out := make(map[string]any, len(places))
	for _, p := range places {
		rp := recordPlace{ID: p.ID, Name: p.Name, Kind: p.Kind, Category: p.Category, City: p.City, Country: p.Country, Hidden: p.Hidden,
			Visits: p.Visits, TotalMinutes: p.TotalS / 60, FirstVisit: recordTime(p.FirstVisit, loc), LastVisit: recordTime(p.LastVisit, loc),
			CreatedAt: recordTime(p.CreatedAt, loc), UpdatedAt: recordTime(p.UpdatedAt, loc)}
		inZone := false
		for _, z := range zones {
			if geo.Haversine(z.Lat, z.Lng, p.Lat, p.Lng) <= z.Radius {
				inZone = true
				break
			}
		}
		if !inZone {
			lat, lng := round3(p.Lat), round3(p.Lng)
			rp.Lat, rp.Lng = &lat, &lng
		}
		out[strconv.FormatInt(p.ID, 10)] = rp
	}
	return out, nil
}

func (s *Server) recordVisits(r *http.Request) (map[string]any, error) {
	ctx := r.Context()
	uid := userFrom(ctx).ID
	_, loc := s.userLoc(ctx, uid)
	visits, err := s.store.Visits(ctx, uid, store.VisitQuery{NoDecline: true})
	if err != nil {
		return nil, err
	}
	out := make(map[string]any, len(visits))
	for _, v := range visits {
		rv := recordVisit{ID: v.ID, PlaceID: v.PlaceID, Place: v.DisplayName(), Day: recordDay(v.StartTS, loc), Start: recordTime(v.StartTS, loc), End: recordTime(v.EndTS, loc),
			Minutes: max(v.EndTS-v.StartTS, 0) / 60, Status: v.Status, Manual: v.Manual}
		if v.Place != nil {
			rv.City, rv.Country = v.Place.City, v.Place.Country
		}
		out[strconv.FormatInt(v.ID, 10)] = rv
	}
	return out, nil
}

// journeyGap is how far apart a stay and a journey may be and still be the
// journey's start or end.
const journeyGap = 30 * 60

func (s *Server) recordJourneys(r *http.Request) (map[string]any, error) {
	ctx := r.Context()
	uid := userFrom(ctx).ID
	_, loc := s.userLoc(ctx, uid)
	tracks, err := s.store.Tracks(ctx, uid, 0, 0, false)
	if err != nil {
		return nil, err
	}
	visits, err := s.store.Visits(ctx, uid, store.VisitQuery{NoDecline: true})
	if err != nil {
		return nil, err
	}
	byEnd := append([]store.Visit(nil), visits...)
	sort.Slice(byEnd, func(i, j int) bool { return byEnd[i].EndTS < byEnd[j].EndTS })
	// visits is ordered by start already
	out := make(map[string]any, len(tracks))
	for _, t := range tracks {
		rj := recordJourney{ID: t.ID, Day: recordDay(t.StartTS, loc), Start: recordTime(t.StartTS, loc), End: recordTime(t.EndTS, loc), Minutes: max(t.EndTS-t.StartTS, 0) / 60,
			DistanceKm: math.Round(t.Distance/10) / 100, Mode: t.Mode, Countries: []string{}, ElevationGainM: math.Round(t.ElevationGain)}
		for _, c := range strings.Split(t.Countries, ",") {
			if c = strings.TrimSpace(c); c != "" {
				rj.Countries = append(rj.Countries, c)
			}
		}
		// the stay that ended last before the journey set off
		if i := sort.Search(len(byEnd), func(i int) bool { return byEnd[i].EndTS > t.StartTS+300 }) - 1; i >= 0 && t.StartTS-byEnd[i].EndTS <= journeyGap {
			rj.FromPlaceID, rj.FromPlace = byEnd[i].PlaceID, byEnd[i].DisplayName()
		}
		// the first stay that began after it arrived
		if i := sort.Search(len(visits), func(i int) bool { return visits[i].StartTS >= t.EndTS-300 }); i < len(visits) && visits[i].StartTS-t.EndTS <= journeyGap {
			rj.ToPlaceID, rj.ToPlace = visits[i].PlaceID, visits[i].DisplayName()
		}
		out[strconv.FormatInt(t.ID, 10)] = rj
	}
	return out, nil
}

func (s *Server) recordDays(r *http.Request) (map[string]any, error) {
	ctx := r.Context()
	uid := userFrom(ctx).ID
	days, err := s.store.Days(ctx, uid, "0000-01-01", "9999-12-31")
	if err != nil {
		return nil, err
	}
	out := make(map[string]any, len(days))
	for _, d := range days {
		rd := recordDaySummary{Date: d.Date, DistanceKm: math.Round(d.Distance/10) / 100, MovingMinutes: d.MovingS / 60, Visits: d.Visits,
			Places: len(d.Places), Countries: append([]string{}, d.Countries...)}
		out[d.Date] = rd
	}
	return out, nil
}
