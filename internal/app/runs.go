package app

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"

	"github.com/imranbru99/courier-cod-tracker-source-code/internal/platform"
)

// addToRun hands parcels to a rider. It uses the rider’s open run sheet or starts one.
func addToRun(t *tx, p person, hub, rider int64, codes []string) (int64, error) {
	if err := p.at(hub); err != nil {
		return 0, err
	}
	if n, err := t.Int("SELECT COUNT(*) FROM members WHERE workspace_id=? AND user_id=? AND role='editor'", p.ws, rider); err != nil || n == 0 {
		return 0, oops("Choose a rider.")
	}
	run, err := t.One("SELECT * FROM runs WHERE workspace_id=? AND rider_id=? AND status='open'", p.ws, rider)
	if err != nil {
		return 0, err
	}
	id := run.I("id")
	if run != nil && run.I("hub_id") != hub {
		return 0, oops("This rider still has an open run sheet at another hub.")
	}
	if run == nil {
		if id, err = t.Insert("runs", Row{"workspace_id": p.ws, "hub_id": hub, "rider_id": rider, "day": today(), "created_by": p.uid, "created_at": platform.Now()}); err != nil {
			return 0, err
		}
	}
	name, err := t.One("SELECT name FROM users WHERE id=?", rider)
	if err != nil {
		return 0, err
	}
	for _, code := range codes {
		x, err := parcelTx(t, p.ws, code)
		if err != nil {
			return 0, err
		}
		if x.S("status") != "at_hub" || x.I("hub_id") != hub {
			return 0, oops(spaced(code) + " is not at this hub: " + stateOf(x.S("status")).Name + ".")
		}
		if x.I("to_hub") != hub {
			return 0, oops(spaced(code) + " is delivered by another hub. Put it into a transfer bag.")
		}
		if err := leaveOpenBags(t, x.I("id")); err != nil {
			return 0, err
		}
		if err := move(t, x, "out", p.uid, 0, "With "+name.S("name"), Row{"rider_id": rider, "run_id": id, "retry_day": "", "pin_tries": 0}); err != nil {
			return 0, err
		}
		if _, err := t.Exec("INSERT INTO run_items(run_id,parcel_id,seq,cod) VALUES(?1,?2,(SELECT COALESCE(MAX(seq),0)+1 FROM run_items WHERE run_id=?1),?3) ON CONFLICT DO UPDATE SET result='',collected=0,reason='',at=0,cod=excluded.cod", id, x.I("id"), x.I("cod")); err != nil {
			return 0, err
		}
	}
	return id, nil
}

// scanRun hands one scanned parcel to the rider of a run sheet.
func (s *service) scanRun(p person, run int64, raw string) (Scan, error) {
	code, err := readCode(raw, parcelPrefix)
	if err != nil {
		return Scan{}, err
	}
	out := Scan{OK: true, Code: code, Text: "On the run sheet"}
	err = s.db.Do(func(t *tx) error {
		r, err := t.One("SELECT r.*,u.name FROM runs r JOIN users u ON u.id=r.rider_id WHERE r.id=? AND r.workspace_id=? AND r.status='open'", run, p.ws)
		if err != nil {
			return err
		}
		if r == nil {
			return oops("This run sheet is closed.")
		}
		x, err := parcelTx(t, p.ws, code)
		if err != nil {
			return err
		}
		out.Next, out.merchant, out.rider = r.S("name"), x.I("merchant_id"), r.I("rider_id")
		if x.S("status") == "out" && x.I("run_id") == run {
			out.Warn, out.Text = true, "Already on this run sheet"
			return nil
		}
		_, err = addToRun(t, p, r.I("hub_id"), r.I("rider_id"), []string{code})
		return err
	})
	if err == nil {
		s.changed(p.ws, out.merchant, out.rider)
	}
	return out, err
}

const runSelect = "SELECT r.*,u.name AS rider,h.name AS hub,h.short,COALESCE(st.phone,'') AS phone,COALESCE(st.vehicle,'') AS vehicle,(SELECT COUNT(*) FROM run_items WHERE run_id=r.id) AS n,(SELECT COUNT(*) FROM run_items WHERE run_id=r.id AND result<>'') AS did,(SELECT COUNT(*) FROM run_items WHERE run_id=r.id AND result IN('delivered','partial')) AS good,(SELECT COALESCE(SUM(collected),0) FROM run_items WHERE run_id=r.id) AS cash,(SELECT COALESCE(SUM(cod),0) FROM run_items WHERE run_id=r.id) AS cod,(SELECT COALESCE(MAX(at),0) FROM run_items WHERE run_id=r.id) AS last_at FROM runs r JOIN users u ON u.id=r.rider_id JOIN hubs h ON h.id=r.hub_id LEFT JOIN staff st ON st.workspace_id=r.workspace_id AND st.user_id=r.rider_id "

func (s *service) run(p person, id int64) (Row, error) {
	r, err := s.db.One(runSelect+"WHERE r.id=? AND r.workspace_id=?", id, p.ws)
	if err == nil && r == nil {
		err = platform.ErrNotFound
	}
	return r, err
}

func (s *service) riders(ws int64) ([]Row, error) {
	return s.db.All("SELECT u.id,u.name,u.email,COALESCE(st.phone,'') AS phone,COALESCE(st.vehicle,'') AS vehicle,COALESCE(st.zones,'') AS zones,COALESCE(st.hub_id,0) AS hub_id,(SELECT id FROM runs r WHERE r.workspace_id=m.workspace_id AND r.rider_id=u.id AND r.status='open') AS run_id FROM members m JOIN users u ON u.id=m.user_id LEFT JOIN staff st ON st.workspace_id=m.workspace_id AND st.user_id=m.user_id WHERE m.workspace_id=? AND m.role='editor' ORDER BY u.name", ws)
}

var notes = []int64{1000, 500, 200, 100, 50, 20, 10, 5, 2, 1}

// closeRun takes the counted cash of a rider and books it, with any shortage or excess.
func (s *service) closeRun(p person, id, counted, seen int64, bills, remark string) (Row, error) {
	var run Row
	err := s.db.Do(func(t *tx) (err error) {
		run, err = t.One("SELECT * FROM runs WHERE id=? AND workspace_id=?", id, p.ws)
		if err != nil {
			return err
		}
		if run == nil {
			return platform.ErrNotFound
		}
		if err := p.at(run.I("hub_id")); err != nil {
			return err
		}
		if run.S("status") != "open" {
			return oops("This run sheet is already closed.")
		}
		out, err := t.Int("SELECT COUNT(*) FROM parcels WHERE run_id=? AND status IN('out','attempted','back')", id)
		if err != nil {
			return err
		}
		if out > 0 {
			return oops(fmt.Sprintf("%s are still with the rider. Scan them in at the hub, or mark them missing.", count(int(out))))
		}
		want, err := t.Int("SELECT SUM(collected) FROM run_items WHERE run_id=?", id)
		if err != nil {
			return err
		}
		if want != seen {
			return oops("The amount changed while you were counting. Look at the new total and count again.")
		}
		if counted < 0 {
			return oops("Enter the counted cash.")
		}
		if counted != want && remark == "" {
			return oops("The counted cash differs from the run sheet. Write down why.")
		}
		rider, hub := run.I("rider_id"), run.I("hub_id")
		lines := []line{{hubAcc(hub), counted}, {riderAcc(rider), -want}}
		if counted < want {
			lines = append(lines, line{dueAcc(rider), want - counted})
		} else {
			lines = append(lines, line{"excess", want - counted})
		}
		if err := post(t, p.ws, p.uid, "handover", fmt.Sprintf("R%05d", id), remark, lines...); err != nil {
			return err
		}
		if _, err := t.Exec("UPDATE items SET ready=1 WHERE run_id=? AND ready=0", id); err != nil {
			return err
		}
		run["expected"], run["counted"] = want, counted
		_, err = t.Exec("UPDATE runs SET status='closed',expected=?,counted=?,notes=?,remark=?,closed_by=?,closed_at=? WHERE id=?", want, counted, bills, remark, p.uid, platform.Now(), id)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.changed(p.ws, 0, run.I("rider_id"))
	ms, _ := s.db.All("SELECT DISTINCT merchant_id FROM items WHERE run_id=?", id)
	for _, m := range ms {
		s.a.Hub.Publish(fmt.Sprintf("merchant:%d:%d", p.ws, m.I("merchant_id")), "board", Row{})
	}
	return run, nil
}

func (s *service) runRoutes() {
	s.page("GET /app/dispatch", "om", func(c *ctx, p person) error {
		hub, hubs, err := s.workHub(c, p)
		if err != nil {
			return err
		}
		xs, err := s.db.All(parcelSelect+"WHERE p.workspace_id=? AND p.status='at_hub' AND p.hub_id=? AND p.to_hub=p.hub_id ORDER BY z.name,p.promised,p.id LIMIT 1000", p.ws, hub.I("id"))
		if err != nil {
			return err
		}
		type group struct {
			Zone        string
			ID, Cod     int64
			Rows        []Row
			Late, Later int
		}
		gs, now := []*group{}, today()
		for _, x := range xs {
			if len(gs) == 0 || gs[len(gs)-1].ID != x.I("zone_id") {
				gs = append(gs, &group{Zone: x.S("zone"), ID: x.I("zone_id")})
			}
			g := gs[len(gs)-1]
			g.Rows, g.Cod = append(g.Rows, x), g.Cod+x.I("cod")
			if x["late"] = x.S("promised") < now; x.S("promised") < now {
				g.Late++
			}
			if x["later"] = x.S("retry_day") > now; x.S("retry_day") > now {
				g.Later++
			}
		}
		rs, err := s.riders(p.ws)
		if err != nil {
			return err
		}
		rs = slices.DeleteFunc(rs, func(r Row) bool { return r.I("hub_id") != 0 && r.I("hub_id") != hub.I("id") })
		open, err := s.db.All(runSelect+"WHERE r.workspace_id=? AND r.hub_id=? AND r.status='open' ORDER BY u.name", p.ws, hub.I("id"))
		if err != nil {
			return err
		}
		return c.Render("dispatch", Row{"Title": "Dispatch", "Hub": hub, "Hubs": hubs, "Groups": gs, "Count": len(xs), "Riders": rs, "Runs": open, "Today": now})
	})
	s.page("POST /app/dispatch", "om", func(c *ctx, p person) error {
		_ = c.R.ParseForm()
		codes := c.R.Form["code"]
		if len(codes) == 0 {
			return oops("Tick the parcels this rider takes.")
		}
		if len(codes) > 200 {
			return oops("A rider cannot take more than 200 parcels at once.")
		}
		rider := Row{"n": c.F("rider")}.I("n")
		var id int64
		err := s.db.Do(func(t *tx) (err error) {
			id, err = addToRun(t, p, Row{"n": c.F("hub")}.I("n"), rider, codes)
			return err
		})
		if err != nil {
			return err
		}
		c.Audit("run.dispatch", fmt.Sprintf("R%05d: %s", id, count(len(codes))))
		s.a.Notify(rider, fmt.Sprintf("%s added to your run", count(len(codes))), "/app")
		s.changed(p.ws, 0, rider)
		return c.Go(fmt.Sprintf("/app/runs/%d", id), fmt.Sprintf("%s handed to the rider.", count(len(codes))))
	})
	s.page("GET /app/runs", "om", func(c *ctx, p person) error {
		rs, err := s.db.All(runSelect+"WHERE r.workspace_id=? AND (?=0 OR r.hub_id=?) ORDER BY r.status='closed',r.id DESC LIMIT 120", p.ws, p.hub, p.hub)
		if err != nil {
			return err
		}
		return c.Render("runs", Row{"Title": "Run sheets", "Rows": rs, "Today": today()})
	})
	s.page("GET /app/runs/{id}", "om", func(c *ctx, p person) error {
		r, err := s.run(p, c.ID("id"))
		if err != nil {
			return err
		}
		xs, err := s.db.All("SELECT p.*,i.seq,i.cod AS due,i.result,i.collected AS got,i.reason AS why,i.at,z.name AS zone,m.name AS merchant FROM run_items i JOIN parcels p ON p.id=i.parcel_id JOIN zones z ON z.id=p.zone_id JOIN merchants m ON m.id=p.merchant_id WHERE i.run_id=? ORDER BY z.name,i.seq", r.I("id"))
		if err != nil {
			return err
		}
		still, err := s.db.All("SELECT code,status,name FROM parcels WHERE run_id=? AND status IN('out','attempted','back') ORDER BY status,id", r.I("id"))
		if err != nil {
			return err
		}
		var bills map[string]int64
		_ = json.Unmarshal([]byte(r.S("notes")), &bills)
		by, _ := s.db.One("SELECT name FROM users WHERE id=?", r.I("closed_by"))
		return c.Render("run", Row{"Title": fmt.Sprintf("Run sheet R%05d", r.I("id")), "R": r, "Rows": xs, "Still": still, "Notes": notes, "Bills": bills, "By": by.S("name"), "Diff": r.I("counted") - r.I("expected"), "Mine": p.at(r.I("hub_id")) == nil, "Company": c.WS.S("name")})
	})
	s.page("POST /app/runs/{id}/take", "om", func(c *ctx, p person) error {
		r, err := s.run(p, c.ID("id"))
		if err != nil {
			return err
		}
		if err := p.at(r.I("hub_id")); err != nil {
			return err
		}
		err = s.db.Do(func(t *tx) error {
			x, err := parcelTx(t, p.ws, c.F("code"))
			if err != nil {
				return err
			}
			if x.I("run_id") != r.I("id") || x.S("status") != "out" {
				return oops("This parcel already has a result.")
			}
			if _, err := t.Exec("DELETE FROM run_items WHERE run_id=? AND parcel_id=?", r.I("id"), x.I("id")); err != nil {
				return err
			}
			return move(t, x, "at_hub", p.uid, r.I("hub_id"), "Taken off the run sheet", Row{"rider_id": 0, "run_id": 0})
		})
		if err != nil {
			return err
		}
		s.changed(p.ws, 0, r.I("rider_id"))
		return c.Go(fmt.Sprintf("/app/runs/%d", r.I("id")), "The parcel is back at the hub.")
	})
	s.page("POST /app/runs/{id}/close", "om", func(c *ctx, p person) error {
		counted, bills, err := countNotes(c)
		if err != nil {
			return err
		}
		seen, err := strconv.ParseInt(c.F("seen"), 10, 64)
		if err != nil {
			return oops("Open the run sheet again before you count.")
		}
		r, err := s.closeRun(p, c.ID("id"), counted, seen, bills, platform.Trunc(300, c.F("remark")))
		if err != nil {
			return err
		}
		c.Audit("run.close", fmt.Sprintf("R%05d: %s of %s", c.ID("id"), platform.Money(counted), platform.Money(r["expected"])))
		d := counted - r.I("expected")
		if d != 0 {
			word := "excess"
			if d < 0 {
				word = "shortage"
			}
			s.a.NotifyWorkspace(p.ws, "owner", fmt.Sprintf("Cash %s of %s on R%05d", word, platform.Money(max(d, -d)), c.ID("id")), fmt.Sprintf("/app/runs/%d", c.ID("id")))
		}
		s.a.Notify(r.I("rider_id"), fmt.Sprintf("Your cash of %s was received", platform.Money(counted)), "/app")
		return c.Go(fmt.Sprintf("/app/runs/%d", c.ID("id")), "Cash received and booked. The merchants can now be paid.")
	})
}

// countNotes adds up the bank notes of the form, or takes the typed total when no note was entered.
func countNotes(c *ctx) (int64, string, error) {
	bills, sum := map[string]int64{}, int64(0)
	for _, n := range notes {
		k := strconv.FormatInt(n, 10)
		v := bangla.Replace(c.F("n" + k))
		if v == "" {
			continue
		}
		q, err := strconv.ParseInt(v, 10, 32)
		if err != nil || q < 0 {
			return 0, "", oops("Enter the number of notes as a whole number.")
		}
		if q > 0 {
			bills[k] = q
			sum += q * n * 100
		}
	}
	if len(bills) > 0 {
		return sum, jsonText(bills), nil
	}
	if c.F("counted") == "" {
		return 0, "", oops("Enter the counted cash.")
	}
	v, err := parseTaka(c.F("counted"))
	return v, "", err
}
