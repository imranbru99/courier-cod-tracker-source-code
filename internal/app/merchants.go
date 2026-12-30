package app

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/imranbru99/courier-cod-tracker-source-code/internal/platform"
)

var payMethods = []string{"bkash", "nagad", "rocket", "bank", "cash"}

// merchant loads a merchant: staff may open all of them, a merchant only itself.
func (s *service) merchant(p person, id int64) (Row, error) {
	if !p.staff() && id != p.merchant {
		return nil, platform.ErrNotFound
	}
	return s.a.Record("merchants", p.ws, id)
}

// purse sums what a merchant is owed: ready to pay, still with riders, in unpaid statements.
func (s *service) purse(ws, merchant int64) Row {
	r, _ := s.db.One("SELECT COALESCE(SUM(CASE WHEN payout_id=0 AND ready=1 THEN net END),0) AS ready,COALESCE(SUM(CASE WHEN payout_id=0 AND ready=0 THEN net END),0) AS riding,COALESCE(SUM(CASE WHEN payout_id>0 THEN net END),0) AS stated FROM items i WHERE workspace_id=? AND merchant_id=? AND NOT EXISTS(SELECT 1 FROM payouts p WHERE p.id=i.payout_id AND p.status='paid')", ws, merchant)
	r["balance"] = -s.balance(ws, merchantAcc(merchant))
	return r
}

func (s *service) cards(ws, merchant int64) ([]Rate, bool) {
	out, own := []Rate{}, s.db.Int("SELECT COUNT(*) FROM rates WHERE workspace_id=? AND merchant_id=?", ws, merchant) > 0
	for _, b := range bands {
		if r, err := rateFor(s.db, ws, merchant, b); err == nil {
			out = append(out, r)
		} else {
			out = append(out, Rate{Band: b, BaseGrams: 500, StepGrams: 1000})
		}
	}
	return out, own
}

func ratesFromForm(c *ctx) ([]Rate, error) {
	out := []Rate{}
	for _, b := range bands {
		r := Rate{Band: b}
		for _, f := range []struct {
			k  string
			to *int64
		}{{"base_fee", &r.BaseFee}, {"step_fee", &r.StepFee}, {"return_fee", &r.ReturnFee}} {
			v, err := parseTaka(c.F(b + "_" + f.k))
			if err != nil {
				return nil, err
			}
			*f.to = v
		}
		var err error
		if r.BaseGrams, err = parseGrams(c.F(b + "_base")); err != nil {
			return nil, err
		}
		if r.StepGrams, err = parseGrams(c.F(b + "_step")); err != nil {
			return nil, err
		}
		if r.CodBP, err = parseTaka(strings.TrimSuffix(c.F(b+"_cod"), "%")); err != nil {
			return nil, oops("Enter the COD fee in percent, such as 1 or 0.5.")
		}
		if err := r.check(); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

func (s *service) merchantRoutes() {
	s.page("GET /app/merchants", "om", func(c *ctx, p person) error {
		rs, err := s.db.All("SELECT m.*,(SELECT COUNT(*) FROM parcels WHERE merchant_id=m.id AND parent_id=0 AND created_at>?) AS month,(SELECT COUNT(*) FROM parcels WHERE merchant_id=m.id AND status IN("+openStates+")) AS moving,(SELECT COALESCE(SUM(net),0) FROM items WHERE merchant_id=m.id AND payout_id=0 AND ready=1) AS ready,-(SELECT COALESCE(SUM(amount),0) FROM entries WHERE workspace_id=m.workspace_id AND account='merchant:'||m.id) AS balance FROM merchants m WHERE m.workspace_id=? AND (?='' OR m.name LIKE ? OR m.phone LIKE ?) ORDER BY m.active DESC,m.name", platform.Now()-30*86400, p.ws, c.F("q"), "%"+c.F("q")+"%", "%"+c.F("q")+"%")
		if err != nil {
			return err
		}
		return c.Render("merchants", Row{"Title": "Merchants", "Rows": rs, "Q": c.F("q"), "Methods": payMethods})
	})
	s.page("POST /app/merchants", "om", func(c *ctx, p person) error {
		r, err := merchantForm(c)
		if err != nil {
			return err
		}
		r["workspace_id"], r["created_at"], r["active"] = p.ws, platform.Now(), 1
		id, err := s.db.Insert("merchants", r)
		if err != nil {
			return err
		}
		c.Audit("merchant.create", r.S("name"))
		return c.Go(fmt.Sprintf("/app/merchants/%d", id), "Merchant added. Add a pickup address next.")
	})
	page := func(c *ctx, p person, id int64) error {
		m, err := s.merchant(p, id)
		if err != nil {
			return err
		}
		pts, err := s.db.All("SELECT a.*,z.name AS zone,z.city FROM pickup_points a JOIN zones z ON z.id=a.zone_id WHERE a.merchant_id=? ORDER BY a.active DESC,a.id", id)
		if err != nil {
			return err
		}
		zs, _ := s.db.All("SELECT * FROM zones WHERE workspace_id=? ORDER BY city,name", p.ws)
		cards, own := s.cards(p.ws, id)
		logins, _ := s.db.All("SELECT l.email,u.name,m.role,(SELECT token FROM invites i WHERE i.workspace_id=l.workspace_id AND i.email=l.email AND i.accepted_at IS NULL ORDER BY i.id DESC LIMIT 1) AS token FROM merchant_logins l LEFT JOIN users u ON u.email=l.email LEFT JOIN members m ON m.user_id=u.id AND m.workspace_id=l.workspace_id WHERE l.workspace_id=? AND l.merchant_id=? ORDER BY l.email", p.ws, id)
		adj, _ := s.db.All("SELECT * FROM items WHERE merchant_id=? AND kind='adjust' ORDER BY id DESC LIMIT 20", id)
		return c.Render("merchant", Row{"Title": m.S("name"), "M": m, "Points": pts, "Zones": zs, "Cards": cards, "Own": own, "BandNames": bandNames, "Purse": s.purse(p.ws, id), "Logins": logins, "Adjust": adj, "Methods": payMethods, "Staff": p.staff(), "Owner": p.role == "owner", "Base": s.a.Cfg.BaseURL})
	}
	s.page("GET /app/merchants/{id}", "om", func(c *ctx, p person) error { return page(c, p, c.ID("id")) })
	s.page("GET /app/shop", "s", func(c *ctx, p person) error { return page(c, p, p.merchant) })
	// both the hub and the merchant keep the profile and the pickup addresses up to date
	s.page("POST /app/merchants/{id}", "oms", func(c *ctx, p person) error {
		m, err := s.merchant(p, c.ID("id"))
		if err != nil {
			return err
		}
		back := fmt.Sprintf("/app/merchants/%d", m.I("id"))
		if !p.staff() {
			back = "/app/shop"
		}
		do := c.F("do")
		if !p.staff() && !slices.Contains([]string{"profile", "point", "hide"}, do) || do == "adjust" && p.role != "owner" {
			return platform.ErrForbidden
		}
		switch do {
		case "profile":
			r, err := merchantForm(c)
			if err != nil {
				return err
			}
			if p.role != "owner" && m.S("pay_method")+m.S("pay_account") != r.S("pay_method")+r.S("pay_account") {
				s.a.NotifyWorkspace(p.ws, "owner", m.S("name")+" changed the payout account", back) // a changed account is a known way to steal payouts
			}
			active := m.I("active")
			if p.staff() {
				active = map[bool]int64{true: 1}[c.F("active") == "1"]
			}
			if _, err := s.db.Run("UPDATE merchants SET name=?,contact=?,phone=?,need_code=?,pay_method=?,pay_name=?,pay_account=?,active=? WHERE id=?", r["name"], r["contact"], r["phone"], r["need_code"], r["pay_method"], r["pay_name"], r["pay_account"], active, m.I("id")); err != nil {
				return err
			}
			c.Audit("merchant.update", fmt.Sprintf("%s, payout by %s to %s", r.S("name"), r.S("pay_method"), r.S("pay_account")))
		case "point":
			ph, err := phoneOf(c.F("phone"))
			if err != nil {
				return err
			}
			z, err := s.a.Record("zones", p.ws, Row{"n": c.F("zone")}.I("n"))
			if err != nil {
				return oops("Choose the area of the pickup address.")
			}
			if c.F("label") == "" || len([]rune(c.F("address"))) < 6 {
				return oops("Enter a name and the full address.")
			}
			if _, err := s.db.Insert("pickup_points", Row{"workspace_id": p.ws, "merchant_id": m.I("id"), "label": platform.Trunc(60, c.F("label")), "address": platform.Trunc(300, c.F("address")), "phone": ph, "zone_id": z.I("id")}); err != nil {
				return err
			}
		case "hide":
			if _, err := s.db.Run("UPDATE pickup_points SET active=1-active WHERE id=? AND merchant_id=?", c.F("point"), m.I("id")); err != nil {
				return err
			}
		case "rates":
			rs, err := ratesFromForm(c)
			if err != nil {
				return err
			}
			if err := s.db.Do(func(t *tx) error {
				for _, r := range rs {
					if err := saveRate(t, p.ws, m.I("id"), r); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				return err
			}
			c.Audit("rates.merchant", m.S("name"))
		case "standard":
			if _, err := s.db.Run("DELETE FROM rates WHERE workspace_id=? AND merchant_id=?", p.ws, m.I("id")); err != nil {
				return err
			}
			c.Audit("rates.standard", m.S("name"))
		case "login":
			return s.inviteMerchant(c, p, m, back)
		case "unlogin":
			if _, err := s.db.Run("DELETE FROM merchant_logins WHERE workspace_id=? AND merchant_id=? AND email=?", p.ws, m.I("id"), c.F("email")); err != nil {
				return err
			}
			_, _ = s.db.Run("DELETE FROM invites WHERE workspace_id=? AND email=? AND role='viewer' AND accepted_at IS NULL", p.ws, c.F("email"))
			c.Audit("merchant.login.remove", c.F("email"))
		case "adjust":
			v, err := parseTaka(c.F("amount"))
			if err != nil {
				return err
			}
			if v == 0 || c.F("note") == "" {
				return oops("Enter an amount and the reason.")
			}
			other := "expense:claims"
			if c.F("sign") == "minus" {
				v, other = -v, "income:other"
			}
			note := platform.Trunc(200, c.F("note"))
			if err := s.db.Do(func(t *tx) error {
				if _, err := t.Insert("items", Row{"workspace_id": p.ws, "merchant_id": m.I("id"), "kind": "adjust", "note": note, "net": v, "ready": 1, "created_at": platform.Now()}); err != nil {
					return err
				}
				return post(t, p.ws, p.uid, "adjust", m.S("name"), note, line{merchantAcc(m.I("id")), -v}, line{other, v})
			}); err != nil {
				return err
			}
			c.Audit("merchant.adjust", m.S("name")+" "+platform.Money(v)+": "+note)
			s.changed(p.ws, m.I("id"), 0)
		default:
			return oops("Unknown action.")
		}
		return c.Go(back, "Saved.")
	})
	s.page("GET /app/rates", "om", func(c *ctx, p person) error {
		cards, _ := s.cards(p.ws, 0)
		own, _ := s.db.All("SELECT DISTINCT m.id,m.name FROM rates r JOIN merchants m ON m.id=r.merchant_id WHERE r.workspace_id=? ORDER BY m.name", p.ws)
		return c.Render("rates", Row{"Title": "Rates and rules", "Cards": cards, "BandNames": bandNames, "Company": s.company(p.ws), "Own": own, "Owner": p.role == "owner"})
	})
	s.page("POST /app/rates", "o", func(c *ctx, p person) error {
		rs, err := ratesFromForm(c)
		if err != nil {
			return err
		}
		if err := s.db.Do(func(t *tx) error {
			for _, r := range rs {
				if err := saveRate(t, p.ws, 0, r); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
		c.Audit("rates.company", "")
		return c.Go("/app/rates", "Rates saved. Parcels booked earlier keep their price.")
	})
	s.page("POST /app/rules", "o", func(c *ctx, p person) error {
		n, err := strconv.ParseInt(bangla.Replace(c.F("attempts")), 10, 64)
		if err != nil || n < 1 || n > 10 {
			return oops("The attempt limit must be between 1 and 10.")
		}
		if _, err := s.db.Run("INSERT INTO company(workspace_id,attempts,phone,address) VALUES(?,?,?,?) ON CONFLICT DO UPDATE SET attempts=excluded.attempts,phone=excluded.phone,address=excluded.address", p.ws, n, platform.Trunc(40, c.F("phone")), platform.Trunc(200, c.F("address"))); err != nil {
			return err
		}
		c.Audit("company.rules", fmt.Sprintf("%d attempts", n))
		return c.Go("/app/rates", "Saved.")
	})
	s.page("GET /app/people", "om", func(c *ctx, p person) error {
		rs, err := s.db.All("SELECT u.id,u.name,m.role,COALESCE(st.phone,'') AS phone,COALESCE(st.vehicle,'') AS vehicle,COALESCE(st.zones,'') AS zones,COALESCE(st.hub_id,0) AS hub_id,COALESCE(h.name,'') AS hub,(SELECT COALESCE(SUM(amount),0) FROM entries WHERE workspace_id=m.workspace_id AND account='rider:'||u.id) AS cash,(SELECT COALESCE(SUM(amount),0) FROM entries WHERE workspace_id=m.workspace_id AND account='due:'||u.id) AS due FROM members m JOIN users u ON u.id=m.user_id LEFT JOIN staff st ON st.workspace_id=m.workspace_id AND st.user_id=m.user_id LEFT JOIN hubs h ON h.id=st.hub_id WHERE m.workspace_id=? AND m.role<>'viewer' ORDER BY m.role,u.name", p.ws)
		if err != nil {
			return err
		}
		hs, _ := s.db.All("SELECT id,name FROM hubs WHERE workspace_id=? ORDER BY id", p.ws)
		return c.Render("people", Row{"Title": "Riders and staff", "Rows": rs, "Hubs": hs, "Owner": p.role == "owner"})
	})
	s.page("POST /app/people/{id}", "om", func(c *ctx, p person) error {
		m, err := s.db.One("SELECT role FROM members WHERE workspace_id=? AND user_id=? AND role<>'viewer'", p.ws, c.ID("id"))
		if err != nil {
			return err
		}
		if m == nil {
			return platform.ErrNotFound
		}
		if p.role != "owner" && m.S("role") != "editor" {
			return platform.ErrForbidden // a manager cannot move themselves to another hub
		}
		hub := Row{"n": c.F("hub")}.I("n")
		if hub > 0 {
			if _, err := s.a.Record("hubs", p.ws, hub); err != nil {
				return err
			}
		}
		ph := c.F("phone")
		if ph != "" {
			if ph, err = phoneOf(ph); err != nil {
				return err
			}
		}
		if _, err := s.db.Run("INSERT INTO staff(workspace_id,user_id,hub_id,phone,vehicle,zones) VALUES(?,?,?,?,?,?) ON CONFLICT DO UPDATE SET hub_id=excluded.hub_id,phone=excluded.phone,vehicle=excluded.vehicle,zones=excluded.zones", p.ws, c.ID("id"), hub, ph, platform.Trunc(60, c.F("vehicle")), platform.Trunc(200, c.F("zones"))); err != nil {
			return err
		}
		c.Audit("staff.update", c.R.PathValue("id"))
		return c.Go("/app/people", "Saved.")
	})
}

func merchantForm(c *ctx) (Row, error) {
	r := Row{"name": platform.Trunc(100, c.F("name")), "contact": platform.Trunc(100, c.F("contact")), "pay_name": platform.Trunc(100, c.F("pay_name")), "pay_account": platform.Trunc(120, c.F("pay_account")), "pay_method": c.F("pay_method"), "need_code": map[bool]int64{true: 1}[c.F("need_code") == "1"]}
	if r.S("name") == "" {
		return nil, oops("Enter the name of the shop.")
	}
	ph, err := phoneOf(c.F("phone"))
	if err != nil {
		return nil, err
	}
	r["phone"] = ph
	if !slices.Contains(payMethods, r.S("pay_method")) {
		return nil, oops("Choose how the merchant is paid.")
	}
	return r, nil
}

// inviteMerchant connects an email address with a merchant. The person joins through the usual invitation.
func (s *service) inviteMerchant(c *ctx, p person, m Row, back string) error {
	email := strings.ToLower(c.F("email"))
	if len(email) > 200 || !strings.Contains(email, "@") || strings.ContainsAny(email, " <>,;\r\n") {
		return oops("Enter a valid email address.")
	}
	if x, _ := s.db.One("SELECT m.role FROM members m JOIN users u ON u.id=m.user_id WHERE m.workspace_id=? AND u.email=?", p.ws, email); x != nil && x.S("role") != "viewer" {
		return oops("This person works for the company and cannot be a merchant login.")
	}
	tok := platform.Token(20)
	err := s.db.Do(func(t *tx) error {
		n, err := t.Changed("INSERT INTO merchant_logins(workspace_id,email,merchant_id) VALUES(?,?,?) ON CONFLICT DO NOTHING", p.ws, email, m.I("id"))
		if err != nil {
			return err
		}
		if n == 0 {
			return oops("This address already belongs to a merchant.")
		}
		if n, err = t.Int("SELECT COUNT(*) FROM members m JOIN users u ON u.id=m.user_id WHERE m.workspace_id=? AND u.email=?", p.ws, email); err != nil || n > 0 {
			tok = ""
			return err
		}
		_, err = t.Insert("invites", Row{"workspace_id": p.ws, "email": email, "role": "viewer", "token": tok, "created_at": platform.Now()})
		return err
	})
	if err != nil {
		return err
	}
	c.Audit("merchant.login", email+" for "+m.S("name"))
	if tok == "" {
		return c.Go(back, "The login is connected.")
	}
	s.a.Mail(email, "Your parcels with "+c.WS.S("name"), c.WS.S("name")+" invites you to book parcels and follow your cash on delivery. Accept here: "+s.a.Cfg.BaseURL+"/invite/"+tok)
	return c.Go(back, "Invitation created. Copy the link below if email is not configured.")
}
