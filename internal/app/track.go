package app

import (
	"time"

	"github.com/imranbru99/courier-cod-tracker-source-code/internal/platform"
)

// publicView is all that strangers may learn from a tracking code: no names, phone numbers, addresses or amounts.
func (s *service) publicView(code string) (Row, []Row, error) {
	r, err := s.db.One("SELECT p.id,p.code,p.status,p.promised,p.retry_day,p.attempts,p.parent_id,z.name AS zone,z.city,m.name AS shop,w.name AS company,COALESCE(c.phone,'') AS phone FROM parcels p JOIN zones z ON z.id=p.zone_id JOIN merchants m ON m.id=p.merchant_id JOIN workspaces w ON w.id=p.workspace_id AND w.status='active' LEFT JOIN company c ON c.workspace_id=p.workspace_id WHERE p.code=?", code)
	if err != nil || r == nil {
		return nil, nil, err
	}
	tl, err := s.db.All("SELECT t.status,t.created_at,COALESCE(h.name,'') AS hub FROM timeline t LEFT JOIN hubs h ON h.id=t.hub_id WHERE t.parcel_id=? ORDER BY t.id", r.I("id"))
	if err != nil {
		return nil, nil, err
	}
	steps := []Row{}
	for _, t := range tl {
		if n := len(steps); n > 0 && steps[n-1].S("status") == t.S("status") && steps[n-1].S("hub") == t.S("hub") {
			continue // an internal note, nothing new for the customer
		}
		t["state"] = stateOf(t.S("status"))
		steps = append(steps, t)
	}
	for i, j := 0, len(steps)-1; i < j; i, j = i+1, j-1 {
		steps[i], steps[j] = steps[j], steps[i]
	}
	delete(r, "id")
	return r, steps, nil
}

// stage places a state on the four steps of the public page.
func stage(status string) int {
	switch status {
	case "booked", "cancelled":
		return 1
	case "picked_up", "at_hub", "in_transit", "lost":
		return 2
	case "out", "attempted":
		return 3
	}
	return 4
}

func (s *service) trackRoutes() {
	show := func(c *ctx, raw string) error {
		d := Row{"Title": "Track a parcel", "Code": raw}
		if raw == "" {
			return c.Render("track", d)
		}
		if !s.a.Allow("track:"+c.IP(), 30, time.Minute) {
			c.W.WriteHeader(429)
			d["Error"] = "Too many requests. Wait a minute and try again."
			return c.Render("track", d)
		}
		code, err := readCode(raw, parcelPrefix)
		if err != nil {
			d["Error"] = err.Error()
			return c.Render("track", d)
		}
		r, steps, err := s.publicView(code)
		if err != nil {
			return err
		}
		if r == nil {
			d["Error"] = "We do not know this code. Compare it with the message from your shop."
			return c.Render("track", d)
		}
		d["P"], d["Steps"], d["State"], d["Stage"], d["Code"] = r, steps, stateOf(r.S("status")), stage(r.S("status")), spaced(code)
		return c.Render("track", d)
	}
	s.a.Public("GET /track", func(c *ctx) error { return show(c, platform.Trunc(200, c.F("code"))) })
	s.a.Public("GET /t/{code}", func(c *ctx) error { return show(c, platform.Trunc(200, c.R.PathValue("code"))) })
}
