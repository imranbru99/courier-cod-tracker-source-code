package app

import (
	"fmt"
	"slices"
	"time"

	"github.com/imranbru99/courier-cod-tracker-source-code/internal/platform"
)

var slots = []string{"Morning, 10 to 1", "Afternoon, 1 to 5", "Evening, 5 to 8"}

const pickupSelect = "SELECT k.*,m.name AS merchant,a.label,a.address,a.phone,z.name AS zone,z.city,h.name AS hub,COALESCE(u.name,'') AS rider,(SELECT COUNT(*) FROM parcels x WHERE x.point_id=k.point_id AND x.status='booked') AS waiting FROM pickups k JOIN merchants m ON m.id=k.merchant_id JOIN pickup_points a ON a.id=k.point_id JOIN zones z ON z.id=a.zone_id JOIN hubs h ON h.id=k.hub_id LEFT JOIN users u ON u.id=k.rider_id "

// pickup loads one request with the parcels that wait at its address.
func (s *service) pickup(p person, id int64) (Row, []Row, error) {
	k, err := s.db.One(pickupSelect+"WHERE k.id=? AND k.workspace_id=? AND (? OR k.rider_id=? AND ? OR k.merchant_id=?)", id, p.ws, p.staff(), p.uid, p.role == "editor", p.merchant)
	if err != nil {
		return nil, nil, err
	}
	if k == nil {
		return nil, nil, platform.ErrNotFound
	}
	xs, err := s.db.All("SELECT p.code,p.name,p.ref,p.grams,z.name AS zone FROM parcels p JOIN zones z ON z.id=p.zone_id WHERE p.point_id=? AND p.status='booked' ORDER BY p.id", k.I("point_id"))
	return k, xs, err
}

// collect marks the parcels a rider took from the merchant.
func (s *service) collect(p person, id int64, codes []string) (int, error) {
	if len(codes) == 0 {
		return 0, oops("Tick the parcels you received.")
	}
	var k Row
	err := s.db.Do(func(t *tx) (err error) {
		k, err = t.One("SELECT * FROM pickups WHERE id=? AND workspace_id=? AND rider_id=?", id, p.ws, p.uid)
		if err != nil {
			return err
		}
		if k == nil {
			return platform.ErrNotFound
		}
		if k.S("status") != "assigned" {
			return oops("This pickup is already finished.")
		}
		for _, code := range codes {
			x, err := parcelTx(t, p.ws, code)
			if err != nil {
				return err
			}
			if x.I("point_id") != k.I("point_id") {
				return oops(spaced(code) + " belongs to another pickup.")
			}
			if err := move(t, x, "picked_up", p.uid, 0, "", Row{"pickup_id": id}); err != nil {
				return err
			}
		}
		_, err = t.Exec("UPDATE pickups SET status='done',taken=?,done_at=? WHERE id=?", len(codes), platform.Now(), id)
		return err
	})
	if err != nil {
		return 0, err
	}
	s.changed(p.ws, k.I("merchant_id"), p.uid)
	s.tellMerchant(p.ws, k.I("merchant_id"), fmt.Sprintf("%s picked up", count(len(codes))), "/app/pickups")
	return len(codes), nil
}

func (s *service) pickupRoutes() {
	s.page("GET /app/pickups", "oms", func(c *ctx, p person) error {
		rs, err := s.db.All(pickupSelect+"WHERE k.workspace_id=? AND (? OR k.merchant_id=?) AND (?=0 OR k.hub_id=?) ORDER BY k.status IN('done','cancelled'),CASE WHEN k.status IN('done','cancelled') THEN -k.id END,k.day,k.id LIMIT 100", p.ws, p.staff(), p.merchant, p.hub, p.hub)
		if err != nil {
			return err
		}
		pts, err := s.points(p)
		if err != nil {
			return err
		}
		var rds []Row
		if p.staff() {
			if rds, err = s.riders(p.ws); err != nil {
				return err
			}
		}
		return c.Render("pickups", Row{"Title": "Pickups", "Rows": rs, "Points": pts, "Slots": slots, "Riders": rds, "Staff": p.staff(), "Today": today()})
	})
	s.page("POST /app/pickups", "oms", func(c *ctx, p person) error {
		pt, err := s.point(p, Row{"n": c.F("point")}.I("n"))
		if err != nil {
			return err
		}
		day := c.F("day")
		if t, err := time.Parse("2006-01-02", day); err != nil || day < today() || t.After(time.Now().AddDate(0, 0, 14)) {
			return oops("Choose a day within the next two weeks.")
		}
		if !slices.Contains(slots, c.F("slot")) {
			return oops("Choose a time.")
		}
		z, err := s.a.Record("zones", p.ws, pt.I("zone_id"))
		if err != nil {
			return err
		}
		n := Row{"n": bangla.Replace(c.F("count"))}.I("n")
		if n < 0 || n > 10000 {
			return oops("Enter how many parcels wait for us.")
		}
		err = s.db.Do(func(t *tx) error {
			if n, err := t.Int("SELECT COUNT(*) FROM pickups WHERE point_id=? AND day=? AND status IN('requested','assigned')", pt.I("id"), day); err != nil {
				return err
			} else if n > 0 {
				return oops("A pickup is already planned for this address and day.")
			}
			_, err := t.Insert("pickups", Row{"workspace_id": p.ws, "merchant_id": pt.I("merchant_id"), "point_id": pt.I("id"), "hub_id": z.I("hub_id"), "day": day, "slot": c.F("slot"), "count": n, "note": platform.Trunc(200, c.F("note")), "created_at": platform.Now()})
			return err
		})
		if err != nil {
			return err
		}
		s.changed(p.ws, pt.I("merchant_id"), 0)
		if !p.staff() {
			s.a.NotifyWorkspace(p.ws, "manager", pt.S("merchant")+" asks for a pickup", "/app/pickups")
		}
		return c.Go("/app/pickups", "Pickup requested.")
	})
	s.page("POST /app/pickups/{id}", "oms", func(c *ctx, p person) error {
		k, _, err := s.pickup(p, c.ID("id"))
		if err != nil {
			return err
		}
		if c.F("do") == "cancel" {
			n, err := s.db.Changed("UPDATE pickups SET status='cancelled',done_at=? WHERE id=? AND status IN('requested','assigned')", platform.Now(), k.I("id"))
			if err != nil {
				return err
			}
			if n == 0 {
				return oops("This pickup is already finished.")
			}
			s.changed(p.ws, k.I("merchant_id"), k.I("rider_id"))
			return c.Go("/app/pickups", "Pickup cancelled.")
		}
		if !p.staff() {
			return platform.ErrForbidden
		}
		if err := p.at(k.I("hub_id")); err != nil {
			return err
		}
		rider := Row{"n": c.F("rider")}.I("n")
		if s.db.Int("SELECT COUNT(*) FROM members WHERE workspace_id=? AND user_id=? AND role='editor'", p.ws, rider) == 0 {
			return oops("Choose a rider.")
		}
		n, err := s.db.Changed("UPDATE pickups SET status='assigned',rider_id=? WHERE id=? AND status IN('requested','assigned')", rider, k.I("id"))
		if err != nil {
			return err
		}
		if n == 0 {
			return oops("This pickup is already finished.")
		}
		s.a.Notify(rider, "Pickup at "+k.S("merchant")+", "+k.S("slot"), "/app")
		s.changed(p.ws, k.I("merchant_id"), rider)
		return c.Go("/app/pickups", "The rider has the pickup.")
	})
}
