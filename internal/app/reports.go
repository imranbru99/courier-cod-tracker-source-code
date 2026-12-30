package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/imranbru99/courier-cod-tracker-source-code/internal/platform"
)

// dashboard is the first page: the control room, the merchant’s desk or the rider’s run.
func (s *service) dashboard(c *ctx) (string, Row, error) {
	p, err := s.who(c)
	if err != nil {
		return "", nil, err
	}
	switch {
	case p.role == "editor":
		return s.riderHome(c, p)
	case p.role == "viewer":
		return s.shopHome(p)
	}
	now := today()
	count := map[string]Row{}
	rs, err := s.db.All("SELECT status,COUNT(*) AS n,SUM(cod) AS cod FROM parcels WHERE workspace_id=? AND status NOT IN('delivered','partial','returned','cancelled') GROUP BY status", p.ws)
	if err != nil {
		return "", nil, err
	}
	for _, r := range rs {
		count[r.S("status")] = r
	}
	type step struct {
		State  State
		N, Cod int64
	}
	ahead, back := []step{}, []step{}
	for _, k := range []string{"booked", "picked_up", "in_transit", "at_hub", "out", "attempted"} {
		ahead = append(ahead, step{stateOf(k), count[k].I("n"), count[k].I("cod")})
	}
	for _, k := range []string{"back", "returning", "return_transit"} {
		back = append(back, step{stateOf(k), count[k].I("n"), 0})
	}
	late, err := s.db.All(parcelSelect+"WHERE p.workspace_id=? AND p.status IN("+openStates+") AND p.promised<? ORDER BY p.promised,p.id LIMIT 9", p.ws, now)
	if err != nil {
		return "", nil, err
	}
	for _, r := range late {
		r["days"] = (dayStart(now) - dayStart(r.S("promised"))) / 86400
	}
	runs, err := s.db.All(runSelect+"WHERE r.workspace_id=? AND r.status='open' ORDER BY h.id,u.name", p.ws)
	if err != nil {
		return "", nil, err
	}
	sum := func(prefix string) int64 {
		return s.db.Int("SELECT SUM(amount) FROM entries WHERE workspace_id=? AND account LIKE ?", p.ws, prefix+":%")
	}
	day := dayStart(now)
	n := func(q string, a ...any) int64 { return s.db.Int(q, append([]any{p.ws}, a...)...) }
	return "dash", Row{"Title": "Control room", "Ahead": ahead, "Back": back, "Late": late, "LateN": n("SELECT COUNT(*) FROM parcels WHERE workspace_id=? AND status IN("+openStates+") AND promised<?", now), "Runs": runs, "Today": now,
		"HubCash": sum("hub"), "RiderCash": sum("rider"), "Owed": -sum("merchant"), "Due": sum("due"),
		"Booked": n("SELECT COUNT(*) FROM parcels WHERE workspace_id=? AND parent_id=0 AND created_at>=?", day), "Delivered": n("SELECT COUNT(*) FROM parcels WHERE workspace_id=? AND status IN('delivered','partial') AND done_at>=?", day), "Collected": n("SELECT SUM(collected) FROM parcels WHERE workspace_id=? AND done_at>=?", day),
		"Pickups": n("SELECT COUNT(*) FROM pickups WHERE workspace_id=? AND status='requested'"), "Bags": n("SELECT COUNT(*) FROM bags WHERE workspace_id=? AND status='sent'"), "Missing": n("SELECT COUNT(*) FROM parcels WHERE workspace_id=? AND (missing=1 OR status='lost')"), "Drafts": n("SELECT COUNT(*) FROM payouts WHERE workspace_id=? AND status='draft'"), "Approved": n("SELECT COUNT(*) FROM payouts WHERE workspace_id=? AND status='approved'"), "Owner": p.role == "owner"}, nil
}

func (s *service) shopHome(p person) (string, Row, error) {
	if p.merchant == 0 {
		return "closed", Row{"Title": "Not connected yet", "Text": "Your login is not connected with a merchant. Ask the courier company to add your email address to your shop."}, nil
	}
	m, err := s.a.Record("merchants", p.ws, p.merchant)
	if err != nil {
		return "", nil, err
	}
	one := func(w string, a ...any) int64 {
		return s.db.Int("SELECT COUNT(*) FROM parcels WHERE merchant_id=? AND parent_id=0 AND "+w, append([]any{p.merchant}, a...)...)
	}
	rs, err := s.db.All(parcelSelect+"WHERE p.merchant_id=? ORDER BY p.updated_at DESC,p.id DESC LIMIT 12", p.merchant)
	if err != nil {
		return "", nil, err
	}
	since := platform.Now() - 30*86400
	good, bad := one("status IN('delivered','partial') AND done_at>?", since), one("status='returned' AND done_at>?", since)
	last, _ := s.db.One("SELECT * FROM payouts WHERE merchant_id=? AND status='paid' ORDER BY id DESC LIMIT 1", p.merchant)
	return "shop", Row{"Title": m.S("name"), "M": m, "Rows": rs, "Purse": s.purse(p.ws, p.merchant), "LastPaid": last,
		"Booked": one("status='booked'"), "Moving": one("status IN('picked_up','at_hub','in_transit','attempted')"), "Out": one("status='out'"), "Late": one("status IN("+openStates+") AND promised<?", today()), "Returns": s.db.Int("SELECT COUNT(*) FROM parcels WHERE merchant_id=? AND status IN('back','returning','return_transit')", p.merchant), "Good": good, "Bad": bad, "Finished": good + bad}, nil
}

// Column is one column of a report. Kind is text, number, money or percent.
type Column struct{ Name, Kind string }

// Report is a table that can be shown and exported.
type Report struct {
	Key, Title, Note string
	Head             []Column
	Rows             [][]any
}

func (s *service) reports(ws int64, from, to string) ([]Report, error) {
	a, b := dayStart(from), dayStart(addDays(to, 1))
	var fail error
	table := func(key, title, note string, head []Column, q string, args ...any) Report {
		out := Report{Key: key, Title: title, Note: note, Head: head}
		rs, err := s.db.All(q, args...)
		if err != nil {
			fail = fmt.Errorf("report %s: %w", key, err)
			return out
		}
		for _, r := range rs {
			row := []any{}
			for i := range head {
				v := r[fmt.Sprintf("c%d", i)]
				if v == nil {
					v = int64(0)
				}
				row = append(row, v)
			}
			out.Rows = append(out.Rows, row)
		}
		return out
	}
	done := "FROM parcels p JOIN zones z ON z.id=p.zone_id JOIN merchants m ON m.id=p.merchant_id WHERE p.workspace_id=? AND p.parent_id=0 AND p.status IN('delivered','partial','returned') AND p.done_at>=? AND p.done_at<? "
	counts := "COUNT(*) AS c1,SUM(p.status='delivered') AS c2,SUM(p.status='partial') AS c3,SUM(p.status='returned') AS c4,100*SUM(p.status<>'returned')/COUNT(*) AS c5"
	heads := func(first string) []Column {
		return []Column{{first, "text"}, {"Finished", "number"}, {"Delivered", "number"}, {"In part", "number"}, {"Returned", "number"}, {"Success", "percent"}}
	}
	out := []Report{
		table("zones", "Success by zone", "Parcels that were finished in this period.", heads("Zone"), "SELECT z.name||', '||z.city AS c0,"+counts+" "+done+"GROUP BY z.id ORDER BY c1 DESC", ws, a, b),
		table("riders", "Success by rider", "Every visit counts, also those that end with a new day.", []Column{{"Rider", "text"}, {"Visits", "number"}, {"Delivered", "number"}, {"New day", "number"}, {"Refused", "number"}, {"Success", "percent"}, {"Cash collected", "money"}, {"Shortages", "money"}}, "SELECT u.name AS c0,COUNT(*) AS c1,SUM(i.result IN('delivered','partial')) AS c2,SUM(i.result='attempted') AS c3,SUM(i.result='back') AS c4,100*SUM(i.result IN('delivered','partial'))/COUNT(*) AS c5,SUM(i.collected) AS c6,(SELECT COALESCE(SUM(MAX(0,expected-counted)),0) FROM runs x WHERE x.workspace_id=r.workspace_id AND x.rider_id=r.rider_id AND x.status='closed' AND x.closed_at>=?2 AND x.closed_at<?3) AS c7 FROM run_items i JOIN runs r ON r.id=i.run_id JOIN users u ON u.id=r.rider_id WHERE r.workspace_id=?1 AND i.result<>'' AND i.at>=?2 AND i.at<?3 GROUP BY r.rider_id ORDER BY c5 DESC", ws, a, b),
		table("merchants", "Success by merchant", "A low rate is worth a call: often the shop does not confirm its orders.", append(heads("Merchant"), Column{"COD collected", "money"}, Column{"Fees earned", "money"}), "SELECT m.name AS c0,"+counts+",SUM(p.collected) AS c6,SUM((SELECT COALESCE(SUM(fee+cod_fee+return_fee),0) FROM items WHERE parcel_id=p.id)) AS c7 "+done+"GROUP BY m.id ORDER BY c1 DESC", ws, a, b),
		table("reasons", "Why parcels were not delivered", "Reasons that riders chose at the door.", []Column{{"Reason", "text"}, {"Times", "number"}, {"Tried again", "number"}, {"Went back", "number"}}, "SELECT i.reason AS c0,COUNT(*) AS c1,SUM(i.result='attempted') AS c2,SUM(i.result='back') AS c3 FROM run_items i JOIN runs r ON r.id=i.run_id WHERE r.workspace_id=? AND i.result IN('attempted','back') AND i.at>=? AND i.at<? GROUP BY i.reason ORDER BY c1 DESC", ws, a, b),
		table("time", "Time to deliver", "From booking to the door, in hours. Same day means within 24 hours.", []Column{{"Route", "text"}, {"Delivered", "number"}, {"Average hours", "number"}, {"Same day", "percent"}, {"Within 48 hours", "percent"}, {"On time", "percent"}}, "SELECT CASE p.band WHEN 'city' THEN 'Inside the city' WHEN 'suburb' THEN 'Suburb' ELSE 'Outside the city' END AS c0,COUNT(*) AS c1,CAST(AVG(p.done_at-p.created_at)/3600+0.5 AS INTEGER) AS c2,100*SUM(p.done_at-p.created_at<=86400)/COUNT(*) AS c3,100*SUM(p.done_at-p.created_at<=172800)/COUNT(*) AS c4,100*SUM(date(p.done_at+21600,'unixepoch')<=p.promised)/COUNT(*) AS c5 "+strings.Replace(done, "'returned'", "'x'", 1)+"GROUP BY p.band ORDER BY c1 DESC", ws, a, b),
		table("ageing", "Cash owed to merchants, by age", "Net amounts of today that are not yet paid, counted from the day of delivery.", []Column{{"Merchant", "text"}, {"0 to 2 days", "money"}, {"3 to 7 days", "money"}, {"8 to 14 days", "money"}, {"Over 14 days", "money"}, {"Total", "money"}}, "SELECT m.name AS c0,SUM(CASE WHEN i.created_at>?2-3*86400 THEN i.net END) AS c1,SUM(CASE WHEN i.created_at<=?2-3*86400 AND i.created_at>?2-8*86400 THEN i.net END) AS c2,SUM(CASE WHEN i.created_at<=?2-8*86400 AND i.created_at>?2-15*86400 THEN i.net END) AS c3,SUM(CASE WHEN i.created_at<=?2-15*86400 THEN i.net END) AS c4,SUM(i.net) AS c5 FROM items i JOIN merchants m ON m.id=i.merchant_id WHERE i.workspace_id=?1 AND NOT EXISTS(SELECT 1 FROM payouts x WHERE x.id=i.payout_id AND x.status='paid') GROUP BY m.id ORDER BY c5 DESC", ws, platform.Now()),
	}
	return out, fail
}

func (s *service) reportRoutes() {
	period := func(c *ctx) (string, string) {
		from, to := c.F("from"), c.F("to")
		if dayStart(to) == 0 {
			to = today()
		}
		if dayStart(from) == 0 || from > to {
			from = addDays(to, -29)
		}
		return from, to
	}
	s.page("GET /app/reports", "om", func(c *ctx, p person) error {
		from, to := period(c)
		rs, err := s.reports(p.ws, from, to)
		if err != nil {
			return err
		}
		a, b := dayStart(from), dayStart(addDays(to, 1))
		sum, err := s.db.One("SELECT COALESCE(SUM(status IN('delivered','partial')),0) AS good,COALESCE(SUM(status='returned'),0) AS bad,COALESCE(SUM(collected),0) AS cash FROM parcels WHERE workspace_id=? AND parent_id=0 AND done_at>=? AND done_at<?", p.ws, a, b)
		if err != nil {
			return err
		}
		sum["finished"] = sum.I("good") + sum.I("bad")
		sum["income"] = -s.db.Int("SELECT SUM(e.amount) FROM entries e JOIN journal j ON j.id=e.journal_id WHERE e.workspace_id=? AND e.account LIKE 'income:%' AND j.created_at>=? AND j.created_at<?", p.ws, a, b)
		days, err := s.db.All("SELECT date(done_at+21600,'unixepoch') AS day,SUM(status IN('delivered','partial')) AS good,SUM(status='returned') AS bad FROM parcels WHERE workspace_id=? AND parent_id=0 AND done_at>=? AND done_at<? GROUP BY day", p.ws, a, b)
		if err != nil {
			return err
		}
		return c.Render("reports", Row{"Title": "Reports", "Reports": rs, "Sum": sum, "Chart": dayChart(days, from, to), "From": from, "To": to})
	})
	s.page("GET /app/reports/{key}", "om", func(c *ctx, p person) error {
		from, to := period(c)
		rs, err := s.reports(p.ws, from, to)
		if err != nil {
			return err
		}
		for _, r := range rs {
			if r.Key+".csv" != c.R.PathValue("key") {
				continue
			}
			head := []string{}
			for _, h := range r.Head {
				head = append(head, h.Name)
			}
			out := [][]string{head}
			for _, row := range r.Rows {
				rec := []string{}
				for i, v := range row {
					if r.Head[i].Kind == "money" {
						rec = append(rec, platform.Amount(v))
					} else {
						rec = append(rec, fmt.Sprint(v))
					}
				}
				out = append(out, rec)
			}
			return sendCSV(c, r.Key, out)
		}
		return platform.ErrNotFound
	})
}

// Bar is one day of the chart. Heights are pixels.
type Bar struct {
	Day, Label           string
	Good, Bad            int64
	X, W, Yg, Hg, Yb, Hb float64
	Show                 bool
}

// Chart is a stacked column chart of finished parcels per day.
type Chart struct {
	Bars []Bar
	Top  int64
	Mid  int64
}

func dayChart(rs []Row, from, to string) Chart {
	by, top := map[string]Row{}, int64(4)
	for _, r := range rs {
		by[r.S("day")] = r
		top = max(top, r.I("good")+r.I("bad"))
	}
	n := int((dayStart(to)-dayStart(from))/86400) + 1
	if n < 1 || n > 92 {
		return Chart{}
	}
	top = (top + 3) / 4 * 4
	out, w := Chart{Top: top, Mid: top / 2}, 860/float64(n)
	for i := range n {
		d := addDays(from, i)
		r := by[d]
		t, _ := time.Parse("2006-01-02", d)
		b := Bar{Day: t.Format("2 Jan"), Label: t.Format("2 Jan"), Good: r.I("good"), Bad: r.I("bad"), X: 36 + float64(i)*w + w*.12, W: w * .76, Show: i%max(1, n/10) == 0}
		b.Hg, b.Hb = float64(b.Good)/float64(top)*150, float64(b.Bad)/float64(top)*150
		b.Yg = 160 - b.Hg
		b.Yb = b.Yg - b.Hb
		out.Bars = append(out.Bars, b)
	}
	return out
}
