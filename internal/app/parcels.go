package app

import (
	"encoding/csv"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/imranbru99/courier-cod-tracker-source-code/internal/platform"
)

// flow lists where a parcel may go from each state. Everything else is refused.
var flow = map[string][]string{
	"booked":         {"picked_up", "at_hub", "cancelled"},
	"picked_up":      {"at_hub", "lost"},
	"at_hub":         {"in_transit", "out", "returning", "lost"},
	"in_transit":     {"at_hub", "lost"},
	"out":            {"delivered", "partial", "attempted", "back", "at_hub", "lost"},
	"attempted":      {"at_hub", "out", "lost"},
	"back":           {"returning", "out", "lost"},
	"returning":      {"return_transit", "returned", "at_hub", "lost"},
	"return_transit": {"returning", "lost"},
	"delivered":      {"out"}, // only by a manager who takes back a wrong result
	"partial":        {"out"},
	"lost":           {"at_hub", "returning"}, // found again
	"returned":       {},
	"cancelled":      {},
}

// State describes a parcel state to people.
type State struct{ Key, Name, Bangla, Public string }

var states = []State{
	{"booked", "Booked", "বুক করা হয়েছে", "The shop has booked the parcel."},
	{"picked_up", "Picked up", "পিকআপ হয়েছে", "The parcel was picked up from the shop."},
	{"at_hub", "At hub", "হাবে আছে", "The parcel is at a sorting hub."},
	{"in_transit", "Between hubs", "এক হাব থেকে আরেক হাবে যাচ্ছে", "The parcel is on its way to the next hub."},
	{"out", "Out for delivery", "ডেলিভারির জন্য বের হয়েছে", "A rider has the parcel and is on the way."},
	{"attempted", "Tried, comes again", "চেষ্টা করা হয়েছে, আবার আসবে", "The rider could not deliver it and will come again."},
	{"back", "Refused, with rider", "ফেরত যাচ্ছে", "The parcel was not accepted."},
	{"returning", "Return at hub", "ফেরত, হাবে আছে", "The parcel goes back to the shop."},
	{"return_transit", "Return between hubs", "ফেরত, পথে আছে", "The parcel is on its way back to the shop."},
	{"returned", "Returned", "দোকানে ফেরত দেওয়া হয়েছে", "The shop has the parcel back."},
	{"delivered", "Delivered", "ডেলিভারি হয়েছে", "The parcel was delivered."},
	{"partial", "Delivered in part", "আংশিক ডেলিভারি হয়েছে", "A part of the order was accepted."},
	{"lost", "Missing", "পাওয়া যাচ্ছে না", "We are looking for this parcel."},
	{"cancelled", "Cancelled", "বাতিল", "The shop cancelled the booking."},
}

func stateOf(key string) State {
	for _, s := range states {
		if s.Key == key {
			return s
		}
	}
	return State{Key: key, Name: key}
}

const openStates = "'booked','picked_up','at_hub','in_transit','out','attempted'"

// move is the only way in which a parcel changes its state. It writes the timeline and queues the merchant’s webhook.
func move(t *tx, p Row, to string, uid, hub int64, note string, set Row) error {
	from := p.S("status")
	if !slices.Contains(flow[from], to) {
		return oops(fmt.Sprintf("%s is “%s” and cannot become “%s”.", spaced(p.S("code")), stateOf(from).Name, stateOf(to).Name))
	}
	now := platform.Now()
	cols, args := "status=?,hub_id=?,updated_at=?", []any{to, hub, now}
	for k, v := range set {
		cols, args = cols+","+k+"=?", append(args, v)
	}
	n, err := t.Changed("UPDATE parcels SET "+cols+" WHERE id=? AND workspace_id=? AND status=?", append(args, p.I("id"), p.I("workspace_id"), from)...)
	if err != nil {
		return err
	}
	if n == 0 {
		return oops(spaced(p.S("code")) + " has just changed. Open it again.")
	}
	p["status"], p["hub_id"] = to, hub
	for k, v := range set {
		p[k] = v
	}
	if _, err := t.Insert("timeline", Row{"workspace_id": p.I("workspace_id"), "parcel_id": p.I("id"), "status": to, "note": note, "hub_id": hub, "user_id": uid, "created_at": now}); err != nil {
		return err
	}
	return queueHook(t, p, "parcel."+to, note)
}

// Booking is what a merchant gives for one parcel.
type Booking struct {
	Name, Phone, Address, Zone, Ref, Note string
	Grams, Cod                            int64
}

// phoneOf accepts the usual ways of writing a Bangladeshi mobile number.
func phoneOf(v string) (string, error) {
	d := strings.NewReplacer(" ", "", "-", "", "+", "", "(", "", ")", "").Replace(bangla.Replace(v))
	d = strings.TrimPrefix(d, "88")
	if len(d) == 10 && d[0] == '1' {
		d = "0" + d // spreadsheets drop the first zero
	}
	if len(d) != 11 || d[:2] != "01" || d[2] < '3' || strings.Trim(d, "0123456789") != "" {
		return "", oops("Enter a mobile number with 11 digits, such as 01712345678.")
	}
	return d, nil
}

// Quote is the price of a parcel before it is booked.
type Quote struct {
	Zone                           Row
	Rate                           Rate
	Fee, CodFee, Net, Grams, Cod   int64
	Promised, Name, Phone, Address string
}

// check validates a booking and works out its price. It writes nothing.
func (b Booking) check(q reader, point Row) (Quote, error) {
	out := Quote{Grams: b.Grams, Cod: b.Cod}
	ws := point.I("workspace_id")
	out.Name, out.Address = strings.TrimSpace(b.Name), strings.TrimSpace(b.Address)
	if out.Name == "" || len(out.Name) > 200 {
		return out, oops("Enter the name of the customer.")
	}
	var err error
	if out.Phone, err = phoneOf(b.Phone); err != nil {
		return out, err
	}
	if len([]rune(out.Address)) < 6 || len(out.Address) > 600 {
		return out, oops("Enter the full delivery address.")
	}
	if len(b.Note) > 600 || len(b.Ref) > 120 {
		return out, oops("The note or order number is too long.")
	}
	if b.Cod < 0 || b.Cod > 5e7 {
		return out, oops("The cash to collect must be between 0 and 5,00,000 taka.")
	}
	if b.Grams < 1 || b.Grams > 100000 {
		return out, oops("The weight must be above 0 and at most 100 kg.")
	}
	out.Zone, err = q.One("SELECT * FROM zones WHERE workspace_id=? AND (name=? COLLATE NOCASE OR CAST(id AS TEXT)=?)", ws, strings.TrimSpace(b.Zone), strings.TrimSpace(b.Zone))
	if err != nil {
		return out, err
	}
	if out.Zone == nil {
		return out, oops("We do not deliver to “" + platform.Trunc(40, b.Zone) + "”. Choose an area from the list.")
	}
	from, err := q.One("SELECT * FROM zones WHERE workspace_id=? AND id=?", ws, point.I("zone_id"))
	if err != nil {
		return out, err
	}
	if from == nil {
		return out, oops("The pickup address has no area.")
	}
	if out.Rate, err = rateFor(q, ws, point.I("merchant_id"), bandOf(from, out.Zone)); err != nil {
		return out, err
	}
	out.Fee, out.CodFee = out.Rate.Fee(b.Grams), codFee(b.Cod, out.Rate.CodBP)
	out.Net, out.Promised = b.Cod-out.Fee-out.CodFee, addDays(today(), int(out.Zone.I("days")))
	return out, nil
}

// book writes a checked booking.
func book(t *tx, uid int64, point Row, b Booking) (Row, error) {
	q, err := b.check(t, point)
	if err != nil {
		return nil, err
	}
	from, err := t.One("SELECT hub_id FROM zones WHERE id=?", point.I("zone_id"))
	if err != nil {
		return nil, err
	}
	p := Row{"workspace_id": point.I("workspace_id"), "code": newCode(parcelPrefix), "merchant_id": point.I("merchant_id"), "ref": strings.TrimSpace(b.Ref), "point_id": point.I("id"), "name": q.Name, "phone": q.Phone, "address": q.Address, "zone_id": q.Zone.I("id"), "note": strings.TrimSpace(b.Note),
		"from_hub": from.I("hub_id"), "to_hub": q.Zone.I("hub_id"), "status": "booked", "band": q.Rate.Band, "grams": b.Grams, "cod": b.Cod, "fee": q.Fee, "cod_bp": q.Rate.CodBP, "return_fee": q.Rate.ReturnFee, "pin": newPin(), "promised": q.Promised, "created_by": uid, "created_at": platform.Now()}
	id, err := t.Insert("parcels", p)
	if err != nil {
		return nil, err
	}
	p["id"] = id
	if _, err := t.Insert("timeline", Row{"workspace_id": p["workspace_id"], "parcel_id": id, "status": "booked", "user_id": uid, "created_at": p["created_at"]}); err != nil {
		return nil, err
	}
	return p, queueHook(t, p, "parcel.booked", "")
}

// point loads a pickup address the person may use.
func (s *service) point(p person, id int64) (Row, error) {
	r, err := s.db.One("SELECT p.*,m.name AS merchant,m.active AS shop_active FROM pickup_points p JOIN merchants m ON m.id=p.merchant_id WHERE p.id=? AND p.workspace_id=? AND p.active=1 AND (p.merchant_id=? OR ?)", id, p.ws, p.merchant, p.staff())
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, oops("Choose a pickup address first.")
	}
	if !r.B("shop_active") {
		return nil, oops("This merchant is paused and cannot book parcels.")
	}
	return r, nil
}

func (s *service) points(p person) ([]Row, error) {
	return s.db.All("SELECT p.*,m.name AS merchant,z.name AS zone,z.city FROM pickup_points p JOIN merchants m ON m.id=p.merchant_id JOIN zones z ON z.id=p.zone_id WHERE p.workspace_id=? AND p.active=1 AND m.active=1 AND (p.merchant_id=? OR ?) ORDER BY m.name,p.id", p.ws, p.merchant, p.staff())
}

func bookingOf(get func(string) string) (Booking, error) {
	b := Booking{Name: get("name"), Phone: get("phone"), Address: get("address"), Zone: get("zone"), Ref: get("ref"), Note: get("note")}
	var err error
	if b.Grams, err = parseGrams(get("weight")); err != nil {
		return b, err
	}
	b.Cod, err = parseTaka(get("cod"))
	return b, err
}

const parcelSelect = "SELECT p.*,m.name AS merchant,m.phone AS shop_phone,m.need_code,z.name AS zone,z.city,COALESCE(h.name,'') AS hub,COALESCE(h.short,'') AS hub_short,th.name AS to_name,th.short AS to_short,fh.name AS from_name,fh.short AS from_short,COALESCE(u.name,'') AS rider FROM parcels p JOIN merchants m ON m.id=p.merchant_id JOIN zones z ON z.id=p.zone_id JOIN hubs th ON th.id=p.to_hub JOIN hubs fh ON fh.id=p.from_hub LEFT JOIN hubs h ON h.id=p.hub_id LEFT JOIN users u ON u.id=p.rider_id "

// parcel loads one parcel the person may see: staff all of the company, a merchant their own.
func (s *service) parcel(p person, code string) (Row, error) {
	c, err := readCode(code, parcelPrefix)
	if err != nil {
		return nil, platform.ErrNotFound
	}
	r, err := s.db.One(parcelSelect+"WHERE p.workspace_id=? AND p.code=? AND (? OR p.merchant_id=?)", p.ws, c, p.staff(), p.merchant)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, platform.ErrNotFound
	}
	return r, nil
}

func parcelTx(t *tx, ws int64, code string) (Row, error) {
	r, err := t.One("SELECT * FROM parcels WHERE workspace_id=? AND code=?", ws, code)
	if err == nil && r == nil {
		err = oops("No parcel has the code " + spaced(code) + ".")
	}
	return r, err
}

// filterOf turns the search form into a condition. The scope of the person always comes first.
func filterOf(c *ctx, p person) (string, []any) {
	w, a := "p.workspace_id=?", []any{p.ws}
	if !p.staff() {
		w, a = w+" AND p.merchant_id=?", append(a, p.merchant)
	} else if m := c.F("merchant"); m != "" {
		w, a = w+" AND p.merchant_id=?", append(a, m)
	}
	switch st := c.F("status"); st {
	case "":
	case "open":
		w += " AND p.status IN(" + openStates + ")"
	case "late":
		w, a = w+" AND p.status IN("+openStates+") AND p.promised<?", append(a, today())
	case "missing":
		w += " AND (p.missing=1 OR p.status='lost')"
	case "returns":
		w += " AND p.status IN('back','returning','return_transit')"
	default:
		w, a = w+" AND p.status=?", append(a, st)
	}
	if h := c.F("hub"); h != "" && p.staff() {
		w, a = w+" AND p.hub_id=?", append(a, h)
	}
	if v := c.F("from"); v != "" {
		w, a = w+" AND p.created_at>=?", append(a, dayStart(v))
	}
	if v := c.F("to"); v != "" {
		w, a = w+" AND p.created_at<?", append(a, dayStart(addDays(v, 1)))
	}
	if q := c.F("q"); q != "" {
		if code, err := readCode(q, parcelPrefix); err == nil {
			return w + " AND p.code=?", append(a, code)
		}
		w += " AND (p.name LIKE ? OR p.phone LIKE ? OR p.ref LIKE ? OR p.code LIKE ? OR p.address LIKE ?)"
		like := "%" + bangla.Replace(q) + "%"
		a = append(a, "%"+q+"%", like, "%"+q+"%", "%"+strings.ToUpper(strings.ReplaceAll(like, " ", ""))+"%", "%"+q+"%")
	}
	return w, a
}

func (s *service) parcelRoutes() {
	s.page("GET /app/parcels", "oms", func(c *ctx, p person) error {
		w, a := filterOf(c, p)
		pg := max(1, Row{"n": c.F("page")}.I("n"))
		sum, err := s.db.One("SELECT COUNT(*) AS n,SUM(p.cod) AS cod FROM parcels p WHERE "+w, a...)
		if err != nil {
			return err
		}
		rs, err := s.db.All(parcelSelect+"WHERE "+w+" ORDER BY p.id DESC LIMIT 40 OFFSET ?", append(a, (pg-1)*40)...)
		if err != nil {
			return err
		}
		ms := []Row{}
		if p.staff() {
			ms, _ = s.db.All("SELECT id,name FROM merchants WHERE workspace_id=? ORDER BY name", p.ws)
		}
		q := c.R.URL.Query()
		q.Del("page")
		return c.Render("parcels", Row{"Title": "Parcels", "Rows": rs, "Sum": sum, "States": states, "Merchants": ms, "Staff": p.staff(), "Q": c.F("q"), "Status": c.F("status"), "Merchant": c.F("merchant"), "From": c.F("from"), "To": c.F("to"), "Query": q.Encode(), "Page": pg, "Prev": pg - 1, "Next": pg + 1, "More": sum.I("n") > pg*40})
	})
	s.page("GET /app/parcels/export.csv", "oms", func(c *ctx, p person) error {
		w, a := filterOf(c, p)
		rs, err := s.db.All("SELECT p.*,m.name AS merchant,z.name AS zone,z.city,i.cod AS paid_cod,i.fee AS paid_fee,i.cod_fee,i.return_fee AS paid_return,i.net,i.payout_id FROM parcels p JOIN merchants m ON m.id=p.merchant_id JOIN zones z ON z.id=p.zone_id LEFT JOIN items i ON i.parcel_id=p.id WHERE "+w+" ORDER BY p.id DESC LIMIT 100000", a...)
		if err != nil {
			return err
		}
		out := [][]string{{"tracking_code", "booked", "merchant", "order_number", "customer", "phone", "address", "area", "city", "status", "reason", "attempts", "weight_kg", "cod", "collected", "delivery_fee", "cod_fee", "return_fee", "net", "payout", "promised", "finished"}}
		for _, r := range rs {
			done := ""
			if r.I("done_at") > 0 {
				done = dayOf(r.I("done_at"))
			}
			out = append(out, []string{r.S("code"), dayOf(r.I("created_at")), r.S("merchant"), r.S("ref"), r.S("name"), r.S("phone"), r.S("address"), r.S("zone"), r.S("city"), r.S("status"), r.S("reason"), r.S("attempts"), kilos(r.I("grams")), platform.Amount(r["cod"]), platform.Amount(r["collected"]), platform.Amount(r["paid_fee"]), platform.Amount(r["cod_fee"]), platform.Amount(r["paid_return"]), platform.Amount(r["net"]), r.S("payout_id"), r.S("promised"), done})
		}
		return sendCSV(c, "parcels", out)
	})
	s.page("GET /app/book", "oms", func(c *ctx, p person) error {
		ps, err := s.points(p)
		if err != nil {
			return err
		}
		zs, err := s.db.All("SELECT * FROM zones WHERE workspace_id=? ORDER BY city,name", p.ws)
		if err != nil {
			return err
		}
		last, _ := s.db.One("SELECT code,name,cod FROM parcels WHERE workspace_id=? AND created_by=? AND code=?", p.ws, p.uid, c.F("last"))
		return c.Render("book", Row{"Title": "Book a parcel", "Points": ps, "Zones": zs, "Point": c.F("point"), "Key": platform.Token(12), "Last": last})
	})
	s.page("GET /app/quote", "oms", func(c *ctx, p person) error { // price preview of the booking form
		pt, err := s.point(p, Row{"n": c.F("point")}.I("n"))
		if err != nil {
			return c.JSON(200, Row{"error": err.Error()})
		}
		b := Booking{Name: "x", Phone: "01700000000", Address: "preview", Zone: c.F("zone")}
		if b.Grams, err = parseGrams(c.F("weight")); err == nil {
			b.Cod, err = parseTaka(c.F("cod"))
		}
		var q Quote
		if err == nil {
			q, err = b.check(s.db, pt)
		}
		if err != nil {
			return c.JSON(200, Row{"error": err.Error()})
		}
		return c.JSON(200, Row{"fee": platform.Money(q.Fee), "cod_fee": platform.Money(q.CodFee), "net": platform.Money(q.Net), "return_fee": platform.Money(q.Rate.ReturnFee), "band": bandNames[q.Rate.Band], "promised": time.Unix(dayStart(q.Promised), 0).In(platform.Zone).Format("Mon 2 Jan")})
	})
	s.page("POST /app/book", "oms", func(c *ctx, p person) error {
		pt, err := s.point(p, Row{"n": c.F("point")}.I("n"))
		if err != nil {
			return err
		}
		b, err := bookingOf(c.F)
		if err != nil {
			return err
		}
		code, err := s.bookOne(p, pt, b, c.F("key"))
		if err != nil {
			return err
		}
		return c.Go(fmt.Sprintf("/app/book?point=%d&last=%s", pt.I("id"), code), "")
	})
	s.page("GET /app/parcels/{code}", "oms", func(c *ctx, p person) error {
		r, err := s.parcel(p, c.R.PathValue("code"))
		if err != nil {
			return err
		}
		tl, err := s.db.All("SELECT t.*,COALESCE(h.name,'') AS hub,COALESCE(u.name,'') AS who FROM timeline t LEFT JOIN hubs h ON h.id=t.hub_id LEFT JOIN users u ON u.id=t.user_id WHERE t.parcel_id=? ORDER BY t.id DESC", r.I("id"))
		if err != nil {
			return err
		}
		it, _ := s.db.One("SELECT i.*,COALESCE(p.status,'') AS payout_status FROM items i LEFT JOIN payouts p ON p.id=i.payout_id WHERE i.parcel_id=?", r.I("id"))
		kin, _ := s.db.One("SELECT code,status FROM parcels WHERE workspace_id=? AND (parent_id=? OR id=?) AND id<>?", p.ws, r.I("id"), r.I("parent_id"), r.I("id"))
		zs, _ := s.db.All("SELECT * FROM zones WHERE workspace_id=? ORDER BY city,name", p.ws)
		pt, _ := s.db.One("SELECT * FROM pickup_points WHERE id=?", r.I("point_id"))
		run, _ := s.db.One("SELECT id,status FROM runs WHERE id=?", r.I("run_id"))
		st := r.S("status")
		late := r.S("promised") < today() && strings.Contains(openStates, "'"+st+"'")
		return c.Render("parcel", Row{"Title": spaced(r.S("code")), "P": r, "Timeline": tl, "Item": it, "Kin": kin, "Zones": zs, "Point": pt, "Staff": p.staff(), "Late": late, "Edit": mayEdit(p, st), "EditCod": mayEditCod(p, st) && r.I("parent_id") == 0,
			"Undo": p.staff() && run.S("status") == "open" && slices.Contains([]string{"delivered", "partial", "attempted", "back"}, st), "Base": s.a.Cfg.BaseURL})
	})
	s.page("GET /app/parcels/{code}/photo", "oms", func(c *ctx, p person) error {
		r, err := s.parcel(p, c.R.PathValue("code"))
		if err != nil {
			return err
		}
		return s.sendPhoto(c, r)
	})
	s.page("POST /app/parcels/{code}/edit", "oms", s.editParcel)
	s.page("POST /app/parcels/{code}/cancel", "oms", func(c *ctx, p person) error {
		r, err := s.cancel(p, c.R.PathValue("code"))
		if err != nil {
			return err
		}
		return c.Go("/app/parcels/"+r.S("code"), "The booking is cancelled. Nothing is charged.")
	})
	s.page("POST /app/parcels/{code}/move", "om", func(c *ctx, p person) error {
		r, err := s.parcel(p, c.R.PathValue("code"))
		if err != nil {
			return err
		}
		if h := r.I("hub_id"); h > 0 {
			if err := p.at(h); err != nil {
				return err
			}
		}
		to, note := c.F("to"), platform.Trunc(300, c.F("note"))
		if !slices.Contains([]string{"returning", "at_hub", "lost"}, to) || to == "at_hub" && r.S("status") != "returning" {
			return oops("Choose what happens with the parcel.")
		}
		if note == "" {
			return oops("Write a short reason. The merchant sees it in the timeline.")
		}
		if to != "at_hub" && r.S("status") == "at_hub" && to == "returning" {
			note = "Goes back: " + note
		}
		err = s.db.Do(func(t *tx) error {
			x, err := parcelTx(t, p.ws, r.S("code"))
			if err != nil {
				return err
			}
			if x.S("status") == "lost" && to == "returning" {
				return oops("Scan the parcel at a hub when it is found.")
			}
			if to == "at_hub" && x.I("parent_id") > 0 {
				return oops("These are the goods a customer sent back. They can only return to the merchant.")
			}
			set := Row{}
			if to == "at_hub" {
				set["attempts"], set["promised"] = 0, addDays(today(), 2)
			}
			if x.S("status") == "out" && to == "lost" {
				if _, err := t.Exec("UPDATE run_items SET result='lost',at=? WHERE run_id=? AND parcel_id=?", platform.Now(), x.I("run_id"), x.I("id")); err != nil {
					return err
				}
			}
			return move(t, x, to, p.uid, x.I("hub_id"), note, set)
		})
		if err != nil {
			return err
		}
		c.Audit("parcel."+to, r.S("code")+": "+note)
		s.changed(p.ws, r.I("merchant_id"), r.I("rider_id"))
		s.tellMerchant(p.ws, r.I("merchant_id"), spaced(r.S("code"))+": "+stateOf(to).Name, "/app/parcels/"+r.S("code"))
		return c.Go("/app/parcels/"+r.S("code"), "Saved.")
	})
	s.page("POST /app/parcels/{code}/undo", "om", func(c *ctx, p person) error {
		r, err := s.parcel(p, c.R.PathValue("code"))
		if err != nil {
			return err
		}
		if err := s.undo(p, r.S("code")); err != nil {
			return err
		}
		c.Audit("parcel.undo", r.S("code"))
		s.changed(p.ws, r.I("merchant_id"), r.I("rider_id"))
		return c.Go("/app/parcels/"+r.S("code"), "The result is taken back. The parcel is out for delivery again.")
	})
	s.page("GET /app/labels", "oms", func(c *ctx, p person) error {
		w, a := "p.workspace_id=? AND (? OR p.merchant_id=?)", []any{p.ws, p.staff(), p.merchant}
		codes := c.R.URL.Query()["code"]
		if len(codes) == 0 {
			return oops("Tick the parcels whose labels you want to print.")
		}
		marks := []string{}
		for _, x := range codes[:min(len(codes), 200)] {
			marks, a = append(marks, "?"), append(a, x)
		}
		rs, err := s.db.All(parcelSelect+"WHERE "+w+" AND p.code IN("+strings.Join(marks, ",")+") ORDER BY p.id", a...)
		if err != nil {
			return err
		}
		for _, r := range rs {
			r["qr"], r["bar"] = QR(s.a.Cfg.BaseURL+"/t/"+r.S("code")), Barcode(r.S("code"))
		}
		size := c.F("size")
		if !slices.Contains([]string{"a6", "a4x4", "a4x8"}, size) {
			size = "a6"
		}
		per := map[string]int{"a6": 1, "a4x4": 4, "a4x8": 8}[size]
		co := s.company(p.ws)
		return c.Render("labels", Row{"Title": "Labels", "Pages": slices.Collect(slices.Chunk(rs, per)), "Size": size, "Count": len(rs), "Company": c.WS.S("name"), "Phone": co.S("phone"), "Codes": codes})
	})
}

var bandNames = map[string]string{"city": "Inside the city", "suburb": "Suburb", "outside": "Outside the city"}

func (s *service) bookOne(p person, pt Row, b Booking, key string) (string, error) {
	if _, err := b.check(s.db, pt); err != nil {
		return "", err // before the monthly allowance is touched
	}
	if key != "" {
		key = fmt.Sprintf("book:%d:%s", p.uid, key)
		if r, _ := s.db.One("SELECT result FROM once WHERE workspace_id=? AND key=?", p.ws, platform.Trunc(120, key)); r != nil {
			return r.S("result"), nil
		}
	}
	if err := s.a.Spend(p.ws, "parcels", 1); err != nil {
		return "", err
	}
	code := ""
	err := s.db.Do(func(t *tx) (err error) {
		code, err = once(t, p.ws, key, func() (string, error) {
			r, err := book(t, p.uid, pt, b)
			return r.S("code"), err
		})
		return err
	})
	if err != nil {
		return "", err
	}
	s.changed(p.ws, pt.I("merchant_id"), 0)
	return code, nil
}

// cancel ends a booking that nobody has picked up yet.
func (s *service) cancel(p person, code string) (Row, error) {
	r, err := s.parcel(p, code)
	if err != nil {
		return nil, err
	}
	err = s.db.Do(func(t *tx) error {
		x, err := parcelTx(t, p.ws, r.S("code"))
		if err != nil {
			return err
		}
		return move(t, x, "cancelled", p.uid, 0, "", Row{"done_at": platform.Now()})
	})
	if err == nil {
		s.changed(p.ws, r.I("merchant_id"), 0)
	}
	return r, err
}

func mayEdit(p person, st string) bool {
	return st == "booked" || p.staff() && slices.Contains([]string{"picked_up", "at_hub", "in_transit", "out", "attempted"}, st)
}

func mayEditCod(p person, st string) bool {
	return st == "booked" || p.staff() && slices.Contains([]string{"picked_up", "at_hub", "in_transit"}, st)
}

func (s *service) editParcel(c *ctx, p person) error {
	r, err := s.parcel(p, c.R.PathValue("code"))
	if err != nil {
		return err
	}
	b, err := bookingOf(c.F)
	if err != nil {
		return err
	}
	pt, err := s.db.One("SELECT * FROM pickup_points WHERE id=?", r.I("point_id"))
	if err != nil {
		return err
	}
	err = s.db.Do(func(t *tx) error {
		x, err := parcelTx(t, p.ws, r.S("code"))
		if err != nil {
			return err
		}
		if !mayEdit(p, x.S("status")) {
			return oops("This parcel can no longer be changed. Ask the hub.")
		}
		q, err := b.check(t, pt)
		if err != nil {
			return err
		}
		money := q.Zone.I("id") != x.I("zone_id") || b.Grams != x.I("grams") || b.Cod != x.I("cod")
		if money && !mayEditCod(p, x.S("status")) {
			return oops("The rider already has this parcel. Only the name, phone, address and note can change.")
		}
		set, args := "name=?,phone=?,address=?,note=?,ref=?,updated_at=?", []any{q.Name, q.Phone, q.Address, b.Note, b.Ref, platform.Now()}
		if money { // a new price needs the rate card of today
			set += ",zone_id=?,to_hub=?,band=?,grams=?,cod=?,fee=?,cod_bp=?,return_fee=?"
			args = append(args, q.Zone.I("id"), q.Zone.I("hub_id"), q.Rate.Band, b.Grams, b.Cod, q.Fee, q.Rate.CodBP, q.Rate.ReturnFee)
		}
		if _, err := t.Exec("UPDATE parcels SET "+set+" WHERE id=?", append(args, x.I("id"))...); err != nil {
			return err
		}
		note := "Details changed"
		if money {
			note = fmt.Sprintf("Details changed: %s kg, COD %s, fee %s", kilos(b.Grams), platform.Money(b.Cod), platform.Money(q.Fee))
		}
		_, err = t.Insert("timeline", Row{"workspace_id": p.ws, "parcel_id": x.I("id"), "status": x.S("status"), "note": note, "hub_id": x.I("hub_id"), "user_id": p.uid, "created_at": platform.Now()})
		return err
	})
	if err != nil {
		return err
	}
	c.Audit("parcel.edit", r.S("code"))
	s.changed(p.ws, r.I("merchant_id"), r.I("rider_id"))
	return c.Go("/app/parcels/"+r.S("code"), "Saved.")
}

func sendCSV(c *ctx, name string, rows [][]string) error {
	c.W.Header().Set("Content-Type", "text/csv; charset=utf-8")
	c.W.Header().Set("Content-Disposition", `attachment; filename="`+name+"-"+today()+`.csv"`)
	_, _ = c.W.Write([]byte("\ufeff")) // so that spreadsheets read Bangla correctly
	w := csv.NewWriter(c.W)
	for i, r := range rows {
		if i > 0 {
			for j := range r {
				r[j] = platform.CSVSafe(r[j])
			}
		}
		_ = w.Write(r)
	}
	w.Flush()
	return w.Error()
}
