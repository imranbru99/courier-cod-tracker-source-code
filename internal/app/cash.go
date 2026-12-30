package app

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/imranbru99/courier-cod-tracker-source-code/internal/platform"
)

func (s *service) returnRoutes() {
	s.page("GET /app/returns", "oms", func(c *ctx, p person) error {
		if !p.staff() {
			rs, err := s.db.All(parcelSelect+"WHERE p.workspace_id=? AND p.merchant_id=? AND p.status IN('back','returning','return_transit','returned') ORDER BY p.status='returned',p.updated_at DESC LIMIT 200", p.ws, p.merchant)
			if err != nil {
				return err
			}
			return c.Render("returns", Row{"Title": "Returns", "Rows": rs, "Staff": false})
		}
		hub, hubs, err := s.workHub(c, p)
		if err != nil {
			return err
		}
		rs, err := s.db.All(parcelSelect+"WHERE p.workspace_id=? AND p.status='returning' AND p.hub_id=? AND p.from_hub=p.hub_id ORDER BY m.name,p.id", p.ws, hub.I("id"))
		if err != nil {
			return err
		}
		away, err := s.db.All(parcelSelect+"WHERE p.workspace_id=? AND (p.status IN('back','return_transit') OR p.status='returning' AND p.from_hub<>p.hub_id) ORDER BY p.updated_at LIMIT 200", p.ws)
		if err != nil {
			return err
		}
		type group struct {
			Name string
			ID   int64
			Rows []Row
		}
		gs := []*group{}
		for _, r := range rs {
			if len(gs) == 0 || gs[len(gs)-1].ID != r.I("merchant_id") {
				gs = append(gs, &group{r.S("merchant"), r.I("merchant_id"), nil})
			}
			gs[len(gs)-1].Rows = append(gs[len(gs)-1].Rows, r)
		}
		ns, err := s.db.All("SELECT n.*,m.name AS merchant,(SELECT COUNT(*) FROM return_items WHERE note_id=n.id) AS n FROM return_notes n JOIN merchants m ON m.id=n.merchant_id WHERE n.workspace_id=? ORDER BY n.id DESC LIMIT 12", p.ws)
		if err != nil {
			return err
		}
		return c.Render("returns", Row{"Title": "Returns", "Staff": true, "Hub": hub, "Hubs": hubs, "Groups": gs, "Away": away, "Notes": ns})
	})
	s.page("POST /app/returns", "om", func(c *ctx, p person) error {
		_ = c.R.ParseForm()
		id, n, err := s.giveBack(p, Row{"n": c.F("hub")}.I("n"), Row{"n": c.F("merchant")}.I("n"), c.F("receiver"), c.R.Form["code"])
		if err != nil {
			return err
		}
		c.Audit("returns.handover", fmt.Sprintf("Note %d, %s", id, count(n)))
		return c.Go(fmt.Sprintf("/app/returns/%d", id), "Returned. Print the note and let the merchant sign it.")
	})
	s.page("GET /app/returns/{id}", "oms", func(c *ctx, p person) error {
		n, err := s.db.One("SELECT n.*,m.name AS merchant,h.name AS hub,u.name AS who FROM return_notes n JOIN merchants m ON m.id=n.merchant_id JOIN hubs h ON h.id=n.hub_id JOIN users u ON u.id=n.created_by WHERE n.id=? AND n.workspace_id=? AND (? OR n.merchant_id=?)", c.ID("id"), p.ws, p.staff(), p.merchant)
		if err != nil {
			return err
		}
		if n == nil {
			return platform.ErrNotFound
		}
		xs, err := s.db.All("SELECT p.* FROM return_items i JOIN parcels p ON p.id=i.parcel_id WHERE i.note_id=? ORDER BY p.id", n.I("id"))
		if err != nil {
			return err
		}
		return c.Render("returnnote", Row{"Title": fmt.Sprintf("Return note %05d", n.I("id")), "N": n, "Rows": xs, "Company": c.WS.S("name")})
	})
}

// giveBack hands returned parcels to their merchant and books the return fees.
func (s *service) giveBack(p person, hub, merchant int64, receiver string, codes []string) (int64, int, error) {
	if err := p.at(hub); err != nil {
		return 0, 0, err
	}
	if receiver = platform.Trunc(100, receiver); receiver == "" {
		return 0, 0, oops("Write down who takes the parcels.")
	}
	if len(codes) == 0 {
		return 0, 0, oops("Tick the parcels you hand over.")
	}
	var id int64
	err := s.db.Do(func(t *tx) (err error) {
		if id, err = t.Insert("return_notes", Row{"workspace_id": p.ws, "merchant_id": merchant, "hub_id": hub, "receiver": receiver, "created_by": p.uid, "created_at": platform.Now()}); err != nil {
			return err
		}
		for _, code := range codes {
			x, err := parcelTx(t, p.ws, code)
			if err != nil {
				return err
			}
			if x.I("merchant_id") != merchant || x.S("status") != "returning" || x.I("hub_id") != hub || x.I("from_hub") != hub {
				return oops(spaced(code) + " cannot be handed over here: " + stateOf(x.S("status")).Name + ".")
			}
			if err := move(t, x, "returned", p.uid, 0, "Handed to "+receiver, Row{"done_at": platform.Now()}); err != nil {
				return err
			}
			if _, err := t.Insert("return_items", Row{"note_id": id, "parcel_id": x.I("id")}); err != nil {
				return err
			}
			if x.I("parent_id") > 0 {
				continue // the delivered part already paid its fees
			}
			if err := charge(t, x, p.uid, "returned", 0); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.changed(p.ws, merchant, 0)
		s.tellMerchant(p.ws, merchant, fmt.Sprintf("%s returned to %s", count(len(codes)), receiver), fmt.Sprintf("/app/returns/%d", id))
	}
	return id, len(codes), err
}

// accountName turns an account key into words.
func (s *service) accountNames(ws int64) func(string) string {
	names := map[string]string{"bank": "Bank and mobile wallets", "excess": "Cash excess", "income:delivery": "Delivery fees", "income:cod": "COD fees", "income:return": "Return fees", "income:other": "Other income", "expense:claims": "Claims paid", "expense:hub": "Hub expenses", "equity": "Owner’s money"}
	for k, q := range map[string]string{"hub": "SELECT id,name FROM hubs WHERE workspace_id=?", "merchant": "SELECT id,name FROM merchants WHERE workspace_id=?", "rider": "SELECT u.id,u.name FROM entries e JOIN users u ON e.account IN('rider:'||u.id,'due:'||u.id) WHERE e.workspace_id=? GROUP BY u.id"} {
		rs, _ := s.db.All(q, ws)
		for _, r := range rs {
			switch k {
			case "hub":
				names["hub:"+r.S("id")] = "Cash at " + r.S("name")
			case "merchant":
				names["merchant:"+r.S("id")] = "Owed to " + r.S("name")
			default:
				names["rider:"+r.S("id")], names["due:"+r.S("id")] = "Cash with "+r.S("name"), "Shortage of "+r.S("name")
			}
		}
	}
	return func(a string) string {
		if n := names[a]; n != "" {
			return n
		}
		return a
	}
}

var cashKinds = map[string]struct{ Name, Other string }{
	"expense": {"Expense", "expense:hub"}, "bank": {"Deposit to bank or wallet", "bank"}, "draw": {"Cash from bank or wallet", "bank"}, "float": {"Money from the owner", "equity"},
}

func (s *service) cashRoutes() {
	s.page("GET /app/cash", "om", func(c *ctx, p person) error {
		hub, hubs, err := s.workHub(c, p)
		if err != nil {
			return err
		}
		day := c.F("day")
		if dayStart(day) == 0 {
			day = today()
		}
		acc := hubAcc(hub.I("id"))
		from, to := dayStart(day), dayStart(addDays(day, 1))
		open := s.db.Int("SELECT SUM(e.amount) FROM entries e JOIN journal j ON j.id=e.journal_id WHERE e.workspace_id=? AND e.account=? AND j.created_at<?", p.ws, acc, from)
		rs, err := s.db.All("SELECT j.*,e.amount,COALESCE(u.name,'') AS who FROM entries e JOIN journal j ON j.id=e.journal_id LEFT JOIN users u ON u.id=j.user_id WHERE e.workspace_id=? AND e.account=? AND j.created_at>=? AND j.created_at<? ORDER BY j.id", p.ws, acc, from, to)
		if err != nil {
			return err
		}
		sum, in, out := open, int64(0), int64(0)
		for _, r := range rs {
			v := r.I("amount")
			if sum += v; v > 0 {
				in += v
			} else {
				out -= v
			}
			r["sum"] = sum
		}
		slices.Reverse(rs)
		riders, err := s.db.All("SELECT u.id,u.name,COALESCE(SUM(CASE WHEN e.account='rider:'||u.id THEN e.amount END),0) AS cash,COALESCE(SUM(CASE WHEN e.account='due:'||u.id THEN e.amount END),0) AS due,(SELECT id FROM runs r WHERE r.rider_id=u.id AND r.workspace_id=m.workspace_id AND r.status='open') AS run_id FROM members m JOIN users u ON u.id=m.user_id LEFT JOIN entries e ON e.workspace_id=m.workspace_id AND e.account IN('rider:'||u.id,'due:'||u.id) LEFT JOIN staff st ON st.workspace_id=m.workspace_id AND st.user_id=u.id WHERE m.workspace_id=? AND (COALESCE(st.hub_id,0) IN(0,?)) GROUP BY u.id HAVING cash<>0 OR due<>0 ORDER BY cash DESC,due DESC", p.ws, hub.I("id"))
		if err != nil {
			return err
		}
		return c.Render("cash", Row{"Title": "Hub cash book", "Hub": hub, "Hubs": hubs, "Day": day, "Yesterday": addDays(day, -1), "Tomorrow": addDays(day, 1), "Today": today(), "Rows": rs, "Open": open, "In": in, "Out": out, "Close": sum, "Riders": riders, "Kinds": kindNames, "Owner": p.role == "owner"})
	})
	s.page("POST /app/cash", "om", func(c *ctx, p person) error {
		hub, err := s.a.Record("hubs", p.ws, Row{"n": c.F("hub")}.I("n"))
		if err != nil {
			return err
		}
		if err := p.at(hub.I("id")); err != nil {
			return err
		}
		v, err := parseTaka(c.F("amount"))
		if err != nil {
			return err
		}
		k, ok := cashKinds[c.F("kind")]
		note := platform.Trunc(200, c.F("note"))
		if !ok || v == 0 || note == "" {
			return oops("Choose what it is, and enter an amount and a note.")
		}
		if c.F("kind") == "float" && p.role != "owner" {
			return platform.ErrForbidden
		}
		if c.F("kind") == "expense" || c.F("kind") == "bank" {
			v = -v
		}
		if err := s.bookCash(p, hub.I("id"), c.F("kind"), k.Other, note, v); err != nil {
			return err
		}
		c.Audit("cash."+c.F("kind"), platform.Money(v)+" "+note)
		s.changed(p.ws, 0, 0)
		return c.Go(fmt.Sprintf("/app/cash?hub=%d", hub.I("id")), "Booked.")
	})
	s.page("POST /app/cash/due", "om", func(c *ctx, p person) error {
		hub, rider := Row{"n": c.F("hub")}.I("n"), Row{"n": c.F("rider")}.I("n")
		if _, err := s.a.Record("hubs", p.ws, hub); err != nil {
			return err
		}
		if err := p.at(hub); err != nil {
			return err
		}
		v, err := parseTaka(c.F("amount"))
		if err != nil {
			return err
		}
		if err := s.db.Do(func(t *tx) error {
			due, err := balance(t, p.ws, dueAcc(rider))
			if err != nil {
				return err
			}
			if v <= 0 || v > due {
				return oops("Enter an amount up to " + platform.Money(due) + ".")
			}
			return post(t, p.ws, p.uid, "repaid", "", "Shortage paid back", line{hubAcc(hub), v}, line{dueAcc(rider), -v})
		}); err != nil {
			return err
		}
		c.Audit("cash.repaid", platform.Money(v))
		return c.Go(fmt.Sprintf("/app/cash?hub=%d", hub), "Booked.")
	})
	s.page("GET /app/ledger", "o", func(c *ctx, p person) error {
		name := s.accountNames(p.ws)
		acs, err := s.db.All("SELECT account,SUM(amount) AS amount FROM entries WHERE workspace_id=? GROUP BY account ORDER BY account", p.ws)
		if err != nil {
			return err
		}
		order := []string{"hub", "bank", "rider", "due", "merchant", "income", "excess", "expense", "equity"}
		rank := func(r Row) int { return slices.Index(order, strings.Split(r.S("account"), ":")[0]) }
		slices.SortStableFunc(acs, func(a, b Row) int { return rank(a) - rank(b) })
		dr, cr := int64(0), int64(0)
		for _, r := range acs {
			r["name"] = name(r.S("account"))
			if v := r.I("amount"); v > 0 {
				dr += v
			} else {
				cr -= v
			}
		}
		acs = slices.DeleteFunc(acs, func(r Row) bool { return r.I("amount") == 0 })
		pg := max(1, Row{"n": c.F("page")}.I("n"))
		w, a := "j.workspace_id=?", []any{p.ws}
		if v := c.F("account"); v != "" {
			w, a = w+" AND EXISTS(SELECT 1 FROM entries e WHERE e.journal_id=j.id AND e.account=?)", append(a, v)
		}
		js, err := s.db.All("SELECT j.*,COALESCE(u.name,'') AS who FROM journal j LEFT JOIN users u ON u.id=j.user_id WHERE "+w+" ORDER BY j.id DESC LIMIT 30 OFFSET ?", append(a, (pg-1)*30)...)
		if err != nil {
			return err
		}
		for _, j := range js {
			es, err := s.db.All("SELECT * FROM entries WHERE journal_id=? ORDER BY amount<0,id", j.I("id"))
			if err != nil {
				return err
			}
			for _, e := range es {
				e["name"] = name(e.S("account"))
			}
			j["lines"], j["kind"] = es, kindNames[j.S("kind")]
		}
		return c.Render("ledger", Row{"Title": "Ledger", "Accounts": acs, "Debit": dr, "Credit": cr, "Rows": js, "Account": c.F("account"), "AccountName": name(c.F("account")), "Page": pg, "Prev": pg - 1, "Next": pg + 1, "More": len(js) == 30})
	})
}

var kindNames = map[string]string{"handover": "Rider handover", "expense": "Expense", "bank": "Deposit to bank or wallet", "draw": "Cash from bank or wallet", "float": "Money from the owner", "repaid": "Shortage paid back", "payout": "Merchant payout", "delivered": "Delivered", "partial": "Delivered in part", "returned": "Returned", "adjust": "Adjustment", "undo": "Result taken back"}

func (s *service) bookCash(p person, hub int64, kind, other, note string, v int64) error {
	return s.db.Do(func(t *tx) error {
		if have, err := balance(t, p.ws, hubAcc(hub)); err != nil {
			return err
		} else if have+v < 0 {
			return oops("There is only " + platform.Money(have) + " in this cash box.")
		}
		return post(t, p.ws, p.uid, kind, "", note, line{hubAcc(hub), v}, line{other, -v})
	})
}

// draftPayout collects everything that is ready for a merchant into one statement.
func (s *service) draftPayout(p person, merchant int64) (int64, error) {
	var id int64
	err := s.db.Do(func(t *tx) error {
		m, err := t.One("SELECT * FROM merchants WHERE id=? AND workspace_id=?", merchant, p.ws)
		if err != nil {
			return err
		}
		if m == nil {
			return platform.ErrNotFound
		}
		sum, err := t.One("SELECT COUNT(*) AS n,COALESCE(SUM(cod),0) AS cod,COALESCE(SUM(fee),0) AS fee,COALESCE(SUM(cod_fee),0) AS cod_fee,COALESCE(SUM(return_fee),0) AS return_fee,COALESCE(SUM(net),0) AS net,COALESCE(SUM(CASE WHEN kind='adjust' THEN net END),0) AS other FROM items WHERE workspace_id=? AND merchant_id=? AND payout_id=0 AND ready=1", p.ws, merchant)
		if err != nil {
			return err
		}
		if sum.I("n") == 0 {
			return oops("Nothing is ready for " + m.S("name") + ".")
		}
		if sum.I("net") <= 0 {
			return oops(fmt.Sprintf("The fees of %s are higher than the cash collected (%s). The balance is carried forward.", m.S("name"), platform.Money(sum["net"])))
		}
		if id, err = t.Insert("payouts", Row{"workspace_id": p.ws, "merchant_id": merchant, "cod": sum["cod"], "fee": sum["fee"], "cod_fee": sum["cod_fee"], "return_fee": sum["return_fee"], "other": sum["other"], "net": sum["net"], "count": sum["n"], "method": m["pay_method"], "account": strings.TrimSpace(m.S("pay_account") + " " + m.S("pay_name")), "created_by": p.uid, "created_at": platform.Now()}); err != nil {
			return err
		}
		n, err := t.Changed("UPDATE items SET payout_id=? WHERE workspace_id=? AND merchant_id=? AND payout_id=0 AND ready=1", id, p.ws, merchant)
		if err == nil && n != sum.I("n") {
			err = fmt.Errorf("payout %d claimed %d of %d items", id, n, sum.I("n"))
		}
		return err
	})
	return id, err
}

// payPayout books an approved statement as paid. The second click finds nothing left to pay.
func (s *service) payPayout(p person, id int64, source, reference string) error {
	if p.role != "owner" {
		return platform.ErrForbidden
	}
	if reference = platform.Trunc(120, reference); reference == "" {
		return oops("Enter the transaction ID or receipt number.")
	}
	var x Row
	err := s.db.Do(func(t *tx) (err error) {
		if x, err = t.One("SELECT * FROM payouts WHERE id=? AND workspace_id=?", id, p.ws); err != nil {
			return err
		}
		if x == nil {
			return platform.ErrNotFound
		}
		if x.S("status") != "approved" {
			return oops("Only an approved statement can be paid. This one is " + x.S("status") + ".")
		}
		if source != "bank" {
			hub, err := strconv.ParseInt(strings.TrimPrefix(source, "hub:"), 10, 64)
			if err != nil {
				return oops("Choose where the money comes from.")
			}
			if n, err := t.Int("SELECT COUNT(*) FROM hubs WHERE id=? AND workspace_id=?", hub, p.ws); err != nil || n == 0 {
				return oops("Choose where the money comes from.")
			}
			source = hubAcc(hub)
			if have, err := balance(t, p.ws, source); err != nil {
				return err
			} else if have < x.I("net") {
				return oops("There is only " + platform.Money(have) + " in this cash box.")
			}
		}
		n, err := t.Changed("UPDATE payouts SET status='paid',paid_by=?,paid_at=?,reference=?,source=? WHERE id=? AND status='approved'", p.uid, platform.Now(), reference, source, id)
		if err != nil || n == 0 {
			return oops("This statement was just paid.")
		}
		if err := post(t, p.ws, p.uid, "payout", fmt.Sprintf("P%05d", id), reference, line{merchantAcc(x.I("merchant_id")), x.I("net")}, line{source, -x.I("net")}); err != nil {
			return err
		}
		return queueHook(t, Row{"workspace_id": p.ws, "merchant_id": x.I("merchant_id"), "code": fmt.Sprintf("P%05d", id), "cod": x["net"], "status": "paid"}, "payout.paid", reference)
	})
	if err != nil {
		return err
	}
	s.changed(p.ws, x.I("merchant_id"), 0)
	s.tellMerchant(p.ws, x.I("merchant_id"), platform.Money(x["net"])+" was paid to you", fmt.Sprintf("/app/payouts/%d", id))
	return nil
}

func (s *service) payout(p person, id int64) (Row, error) {
	r, err := s.db.One("SELECT x.*,m.name AS merchant,m.contact,m.phone,cu.name AS made_by,COALESCE(au.name,'') AS ok_by,COALESCE(pu.name,'') AS payer FROM payouts x JOIN merchants m ON m.id=x.merchant_id JOIN users cu ON cu.id=x.created_by LEFT JOIN users au ON au.id=x.approved_by LEFT JOIN users pu ON pu.id=x.paid_by WHERE x.id=? AND x.workspace_id=? AND (? OR x.merchant_id=? AND x.status<>'draft')", id, p.ws, p.staff(), p.merchant)
	if err == nil && r == nil {
		err = platform.ErrNotFound
	}
	return r, err
}

func (s *service) payoutItems(id int64) ([]Row, error) {
	return s.db.All("SELECT i.*,COALESCE(p.code,'') AS code,COALESCE(p.name,'') AS name,COALESCE(p.ref,'') AS ref,COALESCE(p.done_at,i.created_at) AS done_at FROM items i LEFT JOIN parcels p ON p.id=i.parcel_id WHERE i.payout_id=? ORDER BY i.id", id)
}

func (s *service) payoutRoutes() {
	s.page("GET /app/payouts", "oms", func(c *ctx, p person) error {
		rs, err := s.db.All("SELECT x.*,m.name AS merchant FROM payouts x JOIN merchants m ON m.id=x.merchant_id WHERE x.workspace_id=? AND (? OR x.merchant_id=? AND x.status<>'draft') ORDER BY CASE x.status WHEN 'draft' THEN 0 WHEN 'approved' THEN 1 ELSE 2 END,x.id DESC LIMIT 200", p.ws, p.staff(), p.merchant)
		if err != nil {
			return err
		}
		d := Row{"Title": "Payouts", "Rows": rs, "Staff": p.staff()}
		if p.staff() {
			d["Ready"], err = s.db.All("SELECT m.id,m.name,m.pay_method,COUNT(*) AS n,SUM(i.cod) AS cod,SUM(i.fee+i.cod_fee+i.return_fee) AS fees,SUM(i.net) AS net,MIN(i.created_at) AS since FROM items i JOIN merchants m ON m.id=i.merchant_id WHERE i.workspace_id=? AND i.payout_id=0 AND i.ready=1 GROUP BY m.id ORDER BY net DESC", p.ws)
		} else {
			d["Purse"] = s.purse(p.ws, p.merchant)
			d["Items"], err = s.db.All("SELECT i.*,COALESCE(p.code,'') AS code,COALESCE(p.name,'') AS name FROM items i LEFT JOIN parcels p ON p.id=i.parcel_id WHERE i.merchant_id=? AND i.payout_id=0 ORDER BY i.id DESC LIMIT 200", p.merchant)
		}
		if err != nil {
			return err
		}
		return c.Render("payouts", d)
	})
	s.page("POST /app/payouts", "om", func(c *ctx, p person) error {
		if c.F("merchant") != "all" {
			id, err := s.draftPayout(p, Row{"n": c.F("merchant")}.I("n"))
			if err != nil {
				return err
			}
			c.Audit("payout.draft", fmt.Sprintf("P%05d", id))
			s.changed(p.ws, 0, 0)
			return c.Go(fmt.Sprintf("/app/payouts/%d", id), "Statement prepared.")
		}
		ms, err := s.db.All("SELECT merchant_id FROM items WHERE workspace_id=? AND payout_id=0 AND ready=1 GROUP BY merchant_id HAVING SUM(net)>0", p.ws)
		if err != nil {
			return err
		}
		n := 0
		for _, m := range ms {
			if _, err := s.draftPayout(p, m.I("merchant_id")); err == nil {
				n++
			}
		}
		c.Audit("payout.draft", fmt.Sprintf("%d statements", n))
		s.changed(p.ws, 0, 0)
		return c.Go("/app/payouts", fmt.Sprintf("%d statements prepared.", n))
	})
	s.page("GET /app/payouts/{id}", "oms", func(c *ctx, p person) error {
		x, err := s.payout(p, c.ID("id"))
		if err != nil {
			return err
		}
		its, err := s.payoutItems(x.I("id"))
		if err != nil {
			return err
		}
		hs := []Row{}
		if p.role == "owner" && x.S("status") == "approved" {
			hs, _ = s.db.All("SELECT h.id,h.name,COALESCE((SELECT SUM(amount) FROM entries WHERE workspace_id=h.workspace_id AND account='hub:'||h.id),0) AS cash FROM hubs h WHERE h.workspace_id=? ORDER BY h.id", p.ws)
		}
		return c.Render("payout", Row{"Title": fmt.Sprintf("Statement P%05d", x.I("id")), "X": x, "Rows": its, "Hubs": hs, "Staff": p.staff(), "Owner": p.role == "owner", "Company": c.WS.S("name"), "Info": s.company(p.ws)})
	})
	s.page("GET /app/payouts/{id}/statement.csv", "oms", func(c *ctx, p person) error {
		x, err := s.payout(p, c.ID("id"))
		if err != nil {
			return err
		}
		its, err := s.payoutItems(x.I("id"))
		if err != nil {
			return err
		}
		out := [][]string{{"tracking_code", "order_number", "customer", "result", "date", "cod", "delivery_fee", "cod_fee", "return_fee", "net", "note"}}
		for _, i := range its {
			out = append(out, []string{i.S("code"), i.S("ref"), i.S("name"), i.S("kind"), dayOf(i.I("done_at")), platform.Amount(i["cod"]), platform.Amount(i["fee"]), platform.Amount(i["cod_fee"]), platform.Amount(i["return_fee"]), platform.Amount(i["net"]), i.S("note")})
		}
		return sendCSV(c, fmt.Sprintf("statement-P%05d", x.I("id")), out)
	})
	s.page("POST /app/payouts/{id}", "om", func(c *ctx, p person) error {
		id := c.ID("id")
		here, said := fmt.Sprintf("/app/payouts/%d", id), ""
		switch c.F("do") {
		case "approve":
			if p.role != "owner" {
				return platform.ErrForbidden
			}
			n, err := s.db.Changed("UPDATE payouts SET status='approved',approved_by=?,approved_at=? WHERE id=? AND workspace_id=? AND status='draft'", p.uid, platform.Now(), id, p.ws)
			if err != nil {
				return err
			}
			if n == 0 {
				return oops("This statement is no longer a draft.")
			}
			said = "Approved. Pay the merchant and enter the reference."
		case "pay":
			if err := s.payPayout(p, id, c.F("source"), c.F("reference")); err != nil {
				return err
			}
			said = "Paid and booked."
		case "drop":
			if err := s.db.Do(func(t *tx) error {
				n, err := t.Changed("DELETE FROM payouts WHERE id=? AND workspace_id=? AND (status='draft' OR status='approved' AND ?)", id, p.ws, p.role == "owner")
				if err != nil {
					return err
				}
				if n == 0 {
					return oops("This statement can no longer be dissolved.")
				}
				_, err = t.Exec("UPDATE items SET payout_id=0 WHERE payout_id=? AND workspace_id=?", id, p.ws)
				return err
			}); err != nil {
				return err
			}
			here, said = "/app/payouts", "The statement is dissolved. Its parcels are ready for the next one."
		default:
			return oops("Unknown action.")
		}
		c.Audit("payout."+c.F("do"), fmt.Sprintf("P%05d", id))
		s.changed(p.ws, 0, 0)
		return c.Go(here, said)
	})
}
