package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/imranbru99/courier-cod-tracker-source-code/internal/platform"
)

// api registers a key route. The key acts as the person who created it: a merchant’s key sees that merchant only.
func (s *service) api(pattern string, write bool, h func(*ctx, person) error) {
	s.a.API(pattern, "viewer", func(c *ctx) error {
		p, err := s.who(c)
		if err != nil {
			return err
		}
		if !p.staff() && p.merchant == 0 || write && p.reads {
			return platform.ErrForbidden
		}
		return h(c, p)
	})
}

func taka(v any) json.Number { return json.Number(platform.Amount(v)) }

func parcelJSON(r Row) Row {
	out := Row{"tracking_code": r.S("code"), "order_number": r.S("ref"), "status": r.S("status"), "reason": r.S("reason"), "attempts": r.I("attempts"), "name": r.S("name"), "phone": r.S("phone"), "address": r.S("address"), "area": r.S("zone"), "city": r.S("city"), "weight_kg": json.Number(kilos(r.I("grams"))), "cod": taka(r["cod"]), "collected": taka(r["collected"]), "delivery_fee": taka(r["fee"]), "return_fee": taka(r["return_fee"]), "merchant_id": r.I("merchant_id"), "promised": r.S("promised"), "booked_at": time.Unix(r.I("created_at"), 0).In(platform.Zone).Format(time.RFC3339)}
	if r.B("need_code") {
		out["delivery_code"] = r.S("pin")
	}
	if r.I("done_at") > 0 {
		out["finished_at"] = time.Unix(r.I("done_at"), 0).In(platform.Zone).Format(time.RFC3339)
	}
	return out
}

// jsonForm reads a flat JSON object the way a form is read.
func jsonForm(c *ctx) (func(string) string, error) {
	d, in := json.NewDecoder(c.R.Body), map[string]any{}
	d.UseNumber()
	if d.Decode(&in) != nil {
		return nil, oops("Send a JSON object.")
	}
	return func(k string) string {
		if k == "zone" && in[k] == nil {
			k = "area"
		}
		if k == "ref" && in[k] == nil {
			k = "order_number"
		}
		switch v := in[k].(type) {
		case nil:
			return ""
		case string:
			return strings.TrimSpace(v)
		default:
			return fmt.Sprint(v)
		}
	}, nil
}

func (s *service) apiRoutes() {
	s.api("POST /api/v1/quote", false, func(c *ctx, p person) error {
		get, err := jsonForm(c)
		if err != nil {
			return err
		}
		pt, err := s.apiPoint(p, get("pickup_id"))
		if err != nil {
			return err
		}
		b := Booking{Name: "x", Phone: "01700000000", Address: "preview", Zone: get("zone")}
		if b.Grams, err = parseGrams(get("weight")); err != nil {
			return err
		}
		if b.Cod, err = parseTaka(get("cod")); err != nil {
			return err
		}
		q, err := b.check(s.db, pt)
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"route": q.Rate.Band, "delivery_fee": taka(q.Fee), "cod_fee": taka(q.CodFee), "return_fee": taka(q.Rate.ReturnFee), "you_receive": taka(q.Net), "promised": q.Promised})
	})
	s.api("GET /api/v1/pickup-addresses", false, func(c *ctx, p person) error {
		rs, err := s.points(p)
		if err != nil {
			return err
		}
		out := []Row{}
		for _, r := range rs {
			out = append(out, Row{"id": r.I("id"), "merchant_id": r.I("merchant_id"), "name": r.S("label"), "address": r.S("address"), "area": r.S("zone")})
		}
		return c.JSON(200, Row{"data": out})
	})
	s.api("GET /api/v1/areas", false, func(c *ctx, p person) error {
		rs, err := s.db.All("SELECT name AS area,city,kind,days AS promised_days FROM zones WHERE workspace_id=? ORDER BY city,name", p.ws)
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"data": rs})
	})
	s.api("POST /api/v1/parcels", true, func(c *ctx, p person) error {
		get, err := jsonForm(c)
		if err != nil {
			return err
		}
		pt, err := s.apiPoint(p, get("pickup_id"))
		if err != nil {
			return err
		}
		b, err := bookingOf(get)
		if err != nil {
			return err
		}
		key := c.R.Header.Get("Idempotency-Key")
		if len(key) > 80 {
			return oops("The Idempotency-Key may have up to 80 characters.")
		}
		if key != "" {
			key = "api:" + key
		}
		code, err := s.bookOne(p, pt, b, key)
		if err != nil {
			return err
		}
		r, err := s.parcel(p, code)
		if err != nil {
			return err
		}
		out := parcelJSON(r)
		out["track_url"], out["label_url"] = s.a.Cfg.BaseURL+"/t/"+code, s.a.Cfg.BaseURL+"/app/labels?code="+code
		return c.JSON(201, out)
	})
	s.api("GET /api/v1/parcels", false, func(c *ctx, p person) error {
		w, a := filterOf(c, p)
		pg := max(1, Row{"n": c.F("page")}.I("n"))
		rs, err := s.db.All(parcelSelect+"WHERE "+w+" ORDER BY p.id DESC LIMIT 50 OFFSET ?", append(a, (pg-1)*50)...)
		if err != nil {
			return err
		}
		for i, r := range rs {
			rs[i] = parcelJSON(r)
		}
		return c.JSON(200, Row{"data": rs, "page": pg, "total": s.db.Int("SELECT COUNT(*) FROM parcels p WHERE "+w, a...)})
	})
	s.api("GET /api/v1/parcels/{code}", false, func(c *ctx, p person) error {
		r, err := s.parcel(p, c.R.PathValue("code"))
		if err != nil {
			return err
		}
		tl, err := s.db.All("SELECT t.status,t.note,t.created_at,COALESCE(h.name,'') AS hub FROM timeline t LEFT JOIN hubs h ON h.id=t.hub_id WHERE t.parcel_id=? ORDER BY t.id", r.I("id"))
		if err != nil {
			return err
		}
		out := parcelJSON(r)
		for _, t := range tl {
			t["at"] = time.Unix(t.I("created_at"), 0).In(platform.Zone).Format(time.RFC3339)
			delete(t, "created_at")
		}
		out["timeline"] = tl
		return c.JSON(200, out)
	})
	s.api("POST /api/v1/parcels/{code}/cancel", true, func(c *ctx, p person) error {
		r, err := s.cancel(p, c.R.PathValue("code"))
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"tracking_code": r.S("code"), "status": "cancelled"})
	})
	s.api("GET /api/v1/payouts", false, func(c *ctx, p person) error {
		rs, err := s.db.All("SELECT * FROM payouts WHERE workspace_id=? AND (? OR merchant_id=? AND status<>'draft') ORDER BY id DESC LIMIT 100", p.ws, p.staff(), p.merchant)
		if err != nil {
			return err
		}
		for i, r := range rs {
			rs[i] = Row{"number": fmt.Sprintf("P%05d", r.I("id")), "merchant_id": r.I("merchant_id"), "status": r.S("status"), "parcels": r.I("count"), "cod": taka(r["cod"]), "delivery_fees": taka(r["fee"]), "cod_fees": taka(r["cod_fee"]), "return_fees": taka(r["return_fee"]), "adjustments": taka(r["other"]), "net": taka(r["net"]), "reference": r.S("reference")}
		}
		return c.JSON(200, Row{"data": rs})
	})
	s.api("GET /api/v1/balance", false, func(c *ctx, p person) error {
		m := p.merchant
		if p.staff() {
			x, err := s.a.Record("merchants", p.ws, Row{"n": c.F("merchant")}.I("n"))
			if err != nil {
				return err
			}
			m = x.I("id")
		}
		r := s.purse(p.ws, m)
		return c.JSON(200, Row{"ready": taka(r["ready"]), "with_riders": taka(r["riding"]), "in_statements": taka(r["stated"]), "balance": taka(r["balance"])})
	})
}

// apiPoint takes the given pickup address, or the only one there is.
func (s *service) apiPoint(p person, id string) (Row, error) {
	if id == "" {
		ps, err := s.points(p)
		if err != nil {
			return nil, err
		}
		if len(ps) != 1 {
			return nil, oops("Send pickup_id. GET /api/v1/pickup-addresses lists them.")
		}
		id = ps[0].S("id")
	}
	return s.point(p, Row{"n": id}.I("n"))
}
