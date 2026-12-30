package app

import (
	"fmt"
	"slices"

	"github.com/imranbru99/courier-cod-tracker-source-code/internal/platform"
)

// Scan is the answer to one scanned code.
type Scan struct {
	OK       bool   `json:"ok"`
	Warn     bool   `json:"warn"`
	Text     string `json:"text"`
	Code     string `json:"code"`
	Next     string `json:"next"` // where the parcel goes from here, in large letters
	Zone     string `json:"zone"`
	merchant int64
	rider    int64
}

// leaveOpenBags takes a parcel out of bags that are still being packed.
func leaveOpenBags(t *tx, parcel int64) error {
	_, err := t.Exec("DELETE FROM bag_items WHERE parcel_id=? AND bag_id IN(SELECT id FROM bags WHERE status='open')", parcel)
	return err
}

// scanIn receives a parcel at a hub, wherever it comes from.
func (s *service) scanIn(p person, hub Row, raw string) (Scan, error) {
	code, err := readCode(raw, parcelPrefix)
	if err != nil {
		return Scan{}, err
	}
	if err := p.at(hub.I("id")); err != nil {
		return Scan{}, err
	}
	out, here := Scan{OK: true, Code: code}, hub.I("id")
	err = s.db.Do(func(t *tx) error {
		x, err := parcelTx(t, p.ws, code)
		if err != nil {
			return err
		}
		out.merchant, out.rider = x.I("merchant_id"), x.I("rider_id")
		st, to := x.S("status"), "at_hub"
		switch st {
		case "at_hub", "returning":
			if x.I("hub_id") == here {
				out.Warn, out.Text = true, "Already here"
				return s.direct(t, x, here, &out)
			}
			// it came without a bag: correct the place and leave a trace
			if err := leaveOpenBags(t, x.I("id")); err != nil {
				return err
			}
			if _, err := t.Exec("UPDATE parcels SET hub_id=?,missing=0,updated_at=? WHERE id=?", here, platform.Now(), x.I("id")); err != nil {
				return err
			}
			if _, err := t.Insert("timeline", Row{"workspace_id": p.ws, "parcel_id": x.I("id"), "status": st, "note": "Arrived without a transfer bag", "hub_id": here, "user_id": p.uid, "created_at": platform.Now()}); err != nil {
				return err
			}
			x["hub_id"] = here
			out.Warn, out.Text = true, "Received, but it came without a bag"
			return s.direct(t, x, here, &out)
		case "out":
			return oops("The rider has not entered a result for this parcel. Enter it first, or take the parcel off the run sheet.")
		case "back", "return_transit":
			to = "returning"
		case "lost":
			before, err := t.One("SELECT status FROM timeline WHERE parcel_id=? AND status<>'lost' ORDER BY id DESC LIMIT 1", x.I("id"))
			if err != nil {
				return err
			}
			if slices.Contains([]string{"back", "returning", "return_transit"}, before.S("status")) {
				to = "returning"
			}
			out.Warn = true
		}
		found := x.B("missing") || st == "lost"
		note := ""
		if found {
			note = "Found again"
		}
		if err := move(t, x, to, p.uid, here, note, Row{"missing": 0}); err != nil {
			return err
		}
		out.Text = map[bool]string{true: "Found again and received", false: "Received"}[found]
		b, err := t.One("SELECT i.bag_id,b.code,b.to_hub FROM bag_items i JOIN bags b ON b.id=i.bag_id WHERE i.parcel_id=? AND i.got_at=0 AND b.status<>'open' ORDER BY i.bag_id DESC LIMIT 1", x.I("id"))
		if err != nil {
			return err
		}
		if b != nil {
			if _, err := t.Exec("UPDATE bag_items SET got_at=?,missing=0 WHERE bag_id=? AND parcel_id=?", platform.Now(), b.I("bag_id"), x.I("id")); err != nil {
				return err
			}
			if b.I("to_hub") != here {
				out.Warn, out.Text = true, "Received, but its bag "+spaced(b.S("code"))+" goes to another hub"
			}
			left, err := t.Int("SELECT COUNT(*) FROM bag_items WHERE bag_id=? AND got_at=0", b.I("bag_id"))
			if err != nil {
				return err
			}
			if left == 0 {
				if _, err := t.Exec("UPDATE bags SET status='received',received_at=? WHERE id=? AND status='sent'", platform.Now(), b.I("bag_id")); err != nil {
					return err
				}
			}
		}
		return s.direct(t, x, here, &out)
	})
	if err == nil {
		s.changed(p.ws, out.merchant, out.rider)
	}
	return out, err
}

// direct says what to do with a parcel that lies at a hub.
func (s *service) direct(t *tx, x Row, here int64, out *Scan) error {
	to, back := x.I("to_hub"), x.S("status") == "returning"
	if back {
		to = x.I("from_hub")
	}
	z, err := t.One("SELECT z.name,h.short FROM zones z,hubs h WHERE z.id=? AND h.id=?", x.I("zone_id"), to)
	if err != nil {
		return err
	}
	switch {
	case back && to == here:
		m, err := t.One("SELECT name FROM merchants WHERE id=?", x.I("merchant_id"))
		if err != nil {
			return err
		}
		out.Next, out.Zone = "RETURN SHELF", m.S("name")
	case to != here:
		out.Next, out.Zone = "BAG "+z.S("short"), z.S("name")
		if back {
			out.Zone = "Return to the merchant"
		}
	default:
		out.Next, out.Zone = "DELIVER", z.S("name")
	}
	return nil
}

// scanBag puts a parcel into an open transfer bag.
func (s *service) scanBag(p person, bag int64, raw string) (Scan, error) {
	code, err := readCode(raw, parcelPrefix)
	if err != nil {
		return Scan{}, err
	}
	out := Scan{OK: true, Code: code, Text: "In the bag"}
	err = s.db.Do(func(t *tx) error {
		b, err := t.One("SELECT b.*,h.short FROM bags b JOIN hubs h ON h.id=b.to_hub WHERE b.id=? AND b.workspace_id=?", bag, p.ws)
		if err != nil {
			return err
		}
		if b == nil || b.S("status") != "open" {
			return oops("This bag is closed. Open a new one.")
		}
		if err := p.at(b.I("from_hub")); err != nil {
			return err
		}
		x, err := parcelTx(t, p.ws, code)
		if err != nil {
			return err
		}
		if st := x.S("status"); st != "at_hub" && st != "returning" || x.I("hub_id") != b.I("from_hub") {
			return oops("This parcel is not at this hub: " + stateOf(st).Name + ". Receive it first.")
		}
		goal := x.I("to_hub")
		if x.S("status") == "returning" {
			goal = x.I("from_hub")
		}
		if goal == b.I("from_hub") {
			return oops("This parcel stays at this hub. It does not belong in a bag.")
		}
		if n, err := t.Int("SELECT COUNT(*) FROM bag_items WHERE bag_id=? AND parcel_id=?", bag, x.I("id")); err != nil {
			return err
		} else if n > 0 {
			out.Warn, out.Text = true, "Already in this bag"
			return nil
		}
		if err := leaveOpenBags(t, x.I("id")); err != nil {
			return err
		}
		if goal != b.I("to_hub") {
			out.Warn, out.Text = true, "In the bag, but its final hub is another one"
		}
		out.Next, out.merchant = "BAG "+b.S("short"), x.I("merchant_id")
		_, err = t.Insert("bag_items", Row{"bag_id": bag, "parcel_id": x.I("id"), "put_at": platform.Now()})
		return err
	})
	if err == nil {
		s.changed(p.ws, 0, 0)
	}
	return out, err
}

func (s *service) scanRoutes() {
	s.page("GET /app/scan", "om", func(c *ctx, p person) error {
		hub, hubs, err := s.workHub(c, p)
		if err != nil {
			return err
		}
		bags, err := s.db.All("SELECT b.id,b.code,h.short AS dest FROM bags b JOIN hubs h ON h.id=b.to_hub WHERE b.workspace_id=? AND b.from_hub=? AND b.status='open' ORDER BY b.id DESC", p.ws, hub.I("id"))
		if err != nil {
			return err
		}
		runs, err := s.db.All("SELECT r.id,u.name FROM runs r JOIN users u ON u.id=r.rider_id WHERE r.workspace_id=? AND r.hub_id=? AND r.status='open' ORDER BY u.name", p.ws, hub.I("id"))
		if err != nil {
			return err
		}
		return c.Render("scan", Row{"Title": "Scan", "Hub": hub, "Hubs": hubs, "Bags": bags, "Runs": runs, "Mode": c.F("mode")})
	})
	s.page("POST /app/scan", "om", func(c *ctx, p person) error {
		// one list of targets: in, bag:12 or run:7
		var kind string
		var id int64
		_, _ = fmt.Sscanf(c.F("mode"), "bag:%d", &id)
		if id > 0 {
			kind = "bag"
		} else if _, _ = fmt.Sscanf(c.F("mode"), "run:%d", &id); id > 0 {
			kind = "run"
		}
		var out Scan
		var err error
		switch kind {
		case "bag":
			out, err = s.scanBag(p, id, c.F("code"))
		case "run":
			out, err = s.scanRun(p, id, c.F("code"))
		default:
			var hub Row
			if hub, err = s.a.Record("hubs", p.ws, Row{"n": c.F("hub")}.I("n")); err == nil {
				out, err = s.scanIn(p, hub, c.F("code"))
			}
		}
		if err != nil {
			ue, ok := err.(oops)
			if !ok && err != platform.ErrNotFound {
				return err
			}
			out = Scan{Text: ue.Error(), Code: platform.Trunc(40, c.F("code"))}
			if !ok {
				out.Text = "Choose a hub first."
			}
		}
		if c.F("quick") == "1" {
			return c.JSON(200, out)
		}
		to := "/app/scan?hub=" + c.F("hub") + "&mode=" + c.F("mode")
		if !out.OK {
			return c.Fail(to, out.Text)
		}
		return c.Go(to, spaced(out.Code)+": "+out.Text+". "+out.Next)
	})
}

func (s *service) bag(p person, id int64) (Row, error) {
	b, err := s.db.One("SELECT b.*,f.name AS from_name,f.short AS from_short,f.address AS from_address,d.name AS to_name,d.short AS to_short,d.address AS to_address,COALESCE(u.name,'') AS who,(SELECT COUNT(*) FROM bag_items WHERE bag_id=b.id) AS n,(SELECT COUNT(*) FROM bag_items WHERE bag_id=b.id AND got_at>0) AS got,(SELECT COUNT(*) FROM bag_items WHERE bag_id=b.id AND missing=1) AS gone FROM bags b JOIN hubs f ON f.id=b.from_hub JOIN hubs d ON d.id=b.to_hub LEFT JOIN users u ON u.id=b.created_by WHERE b.id=? AND b.workspace_id=?", id, p.ws)
	if err == nil && b == nil {
		err = platform.ErrNotFound
	}
	return b, err
}

// sendBag closes a bag and puts its parcels on the road.
func (s *service) sendBag(p person, id int64, seal, carrier string) error {
	return s.db.Do(func(t *tx) error {
		b, err := t.One("SELECT * FROM bags WHERE id=? AND workspace_id=?", id, p.ws)
		if err != nil {
			return err
		}
		if b == nil || b.S("status") != "open" {
			return oops("This bag was already sent.")
		}
		if err := p.at(b.I("from_hub")); err != nil {
			return err
		}
		xs, err := t.All("SELECT p.* FROM bag_items i JOIN parcels p ON p.id=i.parcel_id WHERE i.bag_id=?", id)
		if err != nil {
			return err
		}
		if len(xs) == 0 {
			return oops("The bag is empty. Scan parcels into it first.")
		}
		for _, x := range xs {
			to := map[string]string{"at_hub": "in_transit", "returning": "return_transit"}[x.S("status")]
			if to == "" || x.I("hub_id") != b.I("from_hub") {
				return oops(spaced(x.S("code")) + " is no longer at this hub. Take it out of the bag.")
			}
			if err := move(t, x, to, p.uid, 0, "Bag "+spaced(b.S("code")), nil); err != nil {
				return err
			}
		}
		_, err = t.Exec("UPDATE bags SET status='sent',sent_at=?,seal=?,carrier=? WHERE id=?", platform.Now(), platform.Trunc(60, seal), platform.Trunc(100, carrier), id)
		return err
	})
}

// finishBag ends the scanning of an arrived bag. What was not scanned is missing from now on.
func (s *service) finishBag(p person, id int64) (int, error) {
	gone := []Row{}
	err := s.db.Do(func(t *tx) error {
		b, err := t.One("SELECT * FROM bags WHERE id=? AND workspace_id=?", id, p.ws)
		if err != nil {
			return err
		}
		if b == nil || b.S("status") != "sent" {
			return oops("This bag is not on its way.")
		}
		if err := p.at(b.I("to_hub")); err != nil {
			return err
		}
		if gone, err = t.All("SELECT p.* FROM bag_items i JOIN parcels p ON p.id=i.parcel_id WHERE i.bag_id=? AND i.got_at=0", id); err != nil {
			return err
		}
		for _, x := range gone {
			if _, err := t.Exec("UPDATE parcels SET missing=1,updated_at=? WHERE id=?", platform.Now(), x.I("id")); err != nil {
				return err
			}
			if _, err := t.Insert("timeline", Row{"workspace_id": p.ws, "parcel_id": x.I("id"), "status": x.S("status"), "note": "Not in bag " + spaced(b.S("code")) + " when it was opened", "hub_id": b.I("to_hub"), "user_id": p.uid, "created_at": platform.Now()}); err != nil {
				return err
			}
		}
		if _, err := t.Exec("UPDATE bag_items SET missing=1 WHERE bag_id=? AND got_at=0", id); err != nil {
			return err
		}
		_, err = t.Exec("UPDATE bags SET status='received',received_at=? WHERE id=?", platform.Now(), id)
		return err
	})
	if err == nil {
		s.changed(p.ws, 0, 0)
		if len(gone) > 0 {
			s.a.NotifyWorkspace(p.ws, "manager", fmt.Sprintf("%s missing from a transfer bag", count(len(gone))), fmt.Sprintf("/app/bags/%d", id))
		}
	}
	return len(gone), err
}

func (s *service) bagRoutes() {
	s.page("GET /app/bags", "om", func(c *ctx, p person) error {
		hub, hubs, err := s.workHub(c, p)
		if err != nil {
			return err
		}
		all, err := s.db.All("SELECT * FROM hubs WHERE workspace_id=? ORDER BY id", p.ws)
		if err != nil {
			return err
		}
		rs, err := s.db.All("SELECT b.*,f.short AS from_short,d.short AS to_short,d.name AS to_name,f.name AS from_name,(SELECT COUNT(*) FROM bag_items WHERE bag_id=b.id) AS n,(SELECT COUNT(*) FROM bag_items WHERE bag_id=b.id AND got_at>0) AS got,(SELECT COUNT(*) FROM bag_items WHERE bag_id=b.id AND missing=1) AS gone FROM bags b JOIN hubs f ON f.id=b.from_hub JOIN hubs d ON d.id=b.to_hub WHERE b.workspace_id=? AND (b.from_hub=? OR b.to_hub=?) ORDER BY b.status='received',b.id DESC LIMIT 80", p.ws, hub.I("id"), hub.I("id"))
		if err != nil {
			return err
		}
		wait, err := s.db.All("SELECT h.id,h.name,h.short,COUNT(*) AS n FROM parcels p JOIN hubs h ON h.id=CASE p.status WHEN 'returning' THEN p.from_hub ELSE p.to_hub END WHERE p.workspace_id=? AND p.hub_id=? AND p.status IN('at_hub','returning') AND h.id<>p.hub_id AND NOT EXISTS(SELECT 1 FROM bag_items i JOIN bags b ON b.id=i.bag_id WHERE i.parcel_id=p.id AND b.status='open') GROUP BY h.id ORDER BY n DESC", p.ws, hub.I("id"))
		if err != nil {
			return err
		}
		lost, err := s.db.All(parcelSelect+"WHERE p.workspace_id=? AND (p.missing=1 OR p.status='lost') ORDER BY p.updated_at LIMIT 50", p.ws)
		if err != nil {
			return err
		}
		return c.Render("bags", Row{"Title": "Transfer bags", "Hub": hub, "Hubs": hubs, "All": all, "Rows": rs, "Waiting": wait, "Lost": lost})
	})
	s.page("POST /app/bags", "om", func(c *ctx, p person) error {
		from, err := s.a.Record("hubs", p.ws, Row{"n": c.F("from")}.I("n"))
		if err != nil {
			return err
		}
		to, err := s.a.Record("hubs", p.ws, Row{"n": c.F("to")}.I("n"))
		if err != nil {
			return err
		}
		if err := p.at(from.I("id")); err != nil {
			return err
		}
		if from.I("id") == to.I("id") {
			return oops("Choose another hub as the destination.")
		}
		var id int64
		err = s.db.Do(func(t *tx) error {
			if id, err = t.Insert("bags", Row{"workspace_id": p.ws, "code": newCode(bagPrefix), "from_hub": from.I("id"), "to_hub": to.I("id"), "created_by": p.uid, "created_at": platform.Now()}); err != nil || c.F("fill") != "1" {
				return err
			}
			_, err = t.Exec("INSERT INTO bag_items(bag_id,parcel_id,put_at) SELECT ?1,p.id,?2 FROM parcels p WHERE p.workspace_id=?3 AND p.hub_id=?4 AND (p.status='at_hub' AND p.to_hub=?5 OR p.status='returning' AND p.from_hub=?5) AND NOT EXISTS(SELECT 1 FROM bag_items i JOIN bags b ON b.id=i.bag_id WHERE i.parcel_id=p.id AND b.status='open')", id, platform.Now(), p.ws, from.I("id"), to.I("id"))
			return err
		})
		if err != nil {
			return err
		}
		return c.Go(fmt.Sprintf("/app/bags/%d", id), "Bag opened.")
	})
	s.page("GET /app/bags/{id}", "om", func(c *ctx, p person) error {
		b, err := s.bag(p, c.ID("id"))
		if err != nil {
			return err
		}
		xs, err := s.db.All(parcelSelect+"JOIN bag_items i ON i.parcel_id=p.id WHERE i.bag_id=? ORDER BY i.got_at>0,p.code", b.I("id"))
		if err != nil {
			return err
		}
		got, _ := s.db.All("SELECT parcel_id,got_at,missing FROM bag_items WHERE bag_id=?", b.I("id"))
		grams := int64(0)
		for _, x := range xs {
			grams += x.I("grams")
			for _, g := range got {
				if g.I("parcel_id") == x.I("id") {
					x["got_at"], x["gone"] = g["got_at"], g["missing"]
				}
			}
		}
		return c.Render("bag", Row{"Title": "Bag " + spaced(b.S("code")), "Bag": b, "Rows": xs, "Grams": grams, "Bar": Barcode(b.S("code")), "Sends": p.at(b.I("from_hub")) == nil, "Gets": p.at(b.I("to_hub")) == nil, "Company": c.WS.S("name")})
	})
	s.page("POST /app/bags/{id}", "om", func(c *ctx, p person) error {
		b, err := s.bag(p, c.ID("id"))
		if err != nil {
			return err
		}
		here := fmt.Sprintf("/app/bags/%d", b.I("id"))
		switch c.F("do") {
		case "add":
			r, err := s.scanBag(p, b.I("id"), c.F("code"))
			if err != nil {
				return err
			}
			return c.Go(here, spaced(r.Code)+": "+r.Text+".")
		case "take":
			if err := p.at(b.I("from_hub")); err != nil {
				return err
			}
			_, err := s.db.Run("DELETE FROM bag_items WHERE bag_id=? AND parcel_id=? AND EXISTS(SELECT 1 FROM bags WHERE id=bag_id AND status='open')", b.I("id"), c.F("parcel"))
			if err != nil {
				return err
			}
			return c.Go(here, "Taken out of the bag.")
		case "send":
			if err := s.sendBag(p, b.I("id"), c.F("seal"), c.F("carrier")); err != nil {
				return err
			}
			c.Audit("bag.send", b.S("code"))
			s.changed(p.ws, 0, 0)
			return c.Go(here, "The bag is on its way. Print the manifest and put it inside.")
		case "receive":
			hub, err := s.a.Record("hubs", p.ws, b.I("to_hub"))
			if err != nil {
				return err
			}
			r, err := s.scanIn(p, hub, c.F("code"))
			if err != nil {
				return err
			}
			return c.Go(here, spaced(r.Code)+": "+r.Text+". "+r.Next)
		case "finish":
			n, err := s.finishBag(p, b.I("id"))
			if err != nil {
				return err
			}
			c.Audit("bag.receive", b.S("code"))
			if n > 0 {
				return c.Fail(here, fmt.Sprintf("Bag closed. %s did not arrive and are marked missing.", count(n)))
			}
			return c.Go(here, "Bag received in full.")
		case "drop":
			if err := p.at(b.I("from_hub")); err != nil {
				return err
			}
			if n, err := s.db.Changed("DELETE FROM bags WHERE id=? AND status='open'", b.I("id")); err != nil || n == 0 {
				return oops("Only an open bag can be deleted.")
			}
			return c.Go("/app/bags", "Bag deleted. Its parcels are still at the hub.")
		}
		return oops("Unknown action.")
	})
}
