// Package app contains the courier modules: booking, hubs, dispatch, cash and payouts.
package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/imranbru99/courier-cod-tracker-source-code/internal/platform"
)

type (
	// Row is a database record.
	Row  = platform.Row
	ctx  = platform.Ctx
	tx   = platform.Tx
	oops = platform.UserError
)

const schema = `
CREATE TABLE IF NOT EXISTS company(workspace_id INTEGER PRIMARY KEY, attempts INTEGER NOT NULL DEFAULT 3, phone TEXT NOT NULL DEFAULT '', address TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS staff(workspace_id INTEGER NOT NULL, user_id INTEGER NOT NULL, hub_id INTEGER NOT NULL DEFAULT 0, phone TEXT NOT NULL DEFAULT '', vehicle TEXT NOT NULL DEFAULT '', zones TEXT NOT NULL DEFAULT '', PRIMARY KEY(workspace_id,user_id));
CREATE TABLE IF NOT EXISTS merchants(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, name TEXT NOT NULL, contact TEXT NOT NULL DEFAULT '', phone TEXT NOT NULL DEFAULT '', active INTEGER NOT NULL DEFAULT 1, need_code INTEGER NOT NULL DEFAULT 0, pay_method TEXT NOT NULL DEFAULT 'bkash', pay_name TEXT NOT NULL DEFAULT '', pay_account TEXT NOT NULL DEFAULT '', hook_url TEXT NOT NULL DEFAULT '', hook_secret TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_merchants ON merchants(workspace_id,name);
CREATE TABLE IF NOT EXISTS merchant_logins(workspace_id INTEGER NOT NULL, email TEXT NOT NULL, merchant_id INTEGER NOT NULL REFERENCES merchants(id) ON DELETE CASCADE, PRIMARY KEY(workspace_id,email));
CREATE TABLE IF NOT EXISTS pickup_points(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, merchant_id INTEGER NOT NULL REFERENCES merchants(id) ON DELETE CASCADE, label TEXT NOT NULL, address TEXT NOT NULL, phone TEXT NOT NULL DEFAULT '', zone_id INTEGER NOT NULL, active INTEGER NOT NULL DEFAULT 1);
CREATE INDEX IF NOT EXISTS ix_points ON pickup_points(merchant_id);
CREATE TABLE IF NOT EXISTS rates(workspace_id INTEGER NOT NULL, merchant_id INTEGER NOT NULL DEFAULT 0, band TEXT NOT NULL, base_grams INTEGER NOT NULL, base_fee INTEGER NOT NULL, step_grams INTEGER NOT NULL, step_fee INTEGER NOT NULL, cod_bp INTEGER NOT NULL, return_fee INTEGER NOT NULL, PRIMARY KEY(workspace_id,merchant_id,band));
CREATE TABLE IF NOT EXISTS parcels(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, code TEXT NOT NULL UNIQUE, merchant_id INTEGER NOT NULL, ref TEXT NOT NULL DEFAULT '', point_id INTEGER NOT NULL, name TEXT NOT NULL, phone TEXT NOT NULL, address TEXT NOT NULL, zone_id INTEGER NOT NULL, note TEXT NOT NULL DEFAULT '', from_hub INTEGER NOT NULL, to_hub INTEGER NOT NULL, hub_id INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'booked', reason TEXT NOT NULL DEFAULT '', band TEXT NOT NULL, grams INTEGER NOT NULL, cod INTEGER NOT NULL DEFAULT 0, fee INTEGER NOT NULL, cod_bp INTEGER NOT NULL, return_fee INTEGER NOT NULL, collected INTEGER NOT NULL DEFAULT 0, attempts INTEGER NOT NULL DEFAULT 0, retry_day TEXT NOT NULL DEFAULT '', rider_id INTEGER NOT NULL DEFAULT 0, run_id INTEGER NOT NULL DEFAULT 0, pickup_id INTEGER NOT NULL DEFAULT 0, parent_id INTEGER NOT NULL DEFAULT 0, missing INTEGER NOT NULL DEFAULT 0, pin TEXT NOT NULL DEFAULT '', pin_tries INTEGER NOT NULL DEFAULT 0, receiver TEXT NOT NULL DEFAULT '', photo TEXT NOT NULL DEFAULT '', promised TEXT NOT NULL, created_by INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, done_at INTEGER NOT NULL DEFAULT 0, updated_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ix_parcels_status ON parcels(workspace_id,status,hub_id);
CREATE INDEX IF NOT EXISTS ix_parcels_merchant ON parcels(merchant_id,id);
CREATE INDEX IF NOT EXISTS ix_parcels_run ON parcels(run_id);
CREATE INDEX IF NOT EXISTS ix_parcels_day ON parcels(workspace_id,created_at);
CREATE TABLE IF NOT EXISTS timeline(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, parcel_id INTEGER NOT NULL REFERENCES parcels(id) ON DELETE CASCADE, status TEXT NOT NULL, note TEXT NOT NULL DEFAULT '', hub_id INTEGER NOT NULL DEFAULT 0, user_id INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_timeline ON timeline(parcel_id,id);
CREATE TABLE IF NOT EXISTS once(workspace_id INTEGER NOT NULL, key TEXT NOT NULL, result TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, PRIMARY KEY(workspace_id,key));
CREATE TABLE IF NOT EXISTS imports(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, merchant_id INTEGER NOT NULL, point_id INTEGER NOT NULL, user_id INTEGER NOT NULL, body TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'preview', created_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS pickups(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, merchant_id INTEGER NOT NULL, point_id INTEGER NOT NULL, hub_id INTEGER NOT NULL, day TEXT NOT NULL, slot TEXT NOT NULL DEFAULT '', count INTEGER NOT NULL DEFAULT 0, note TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'requested', rider_id INTEGER NOT NULL DEFAULT 0, taken INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, done_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ix_pickups ON pickups(workspace_id,status,day);
CREATE TABLE IF NOT EXISTS bags(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, code TEXT NOT NULL UNIQUE, from_hub INTEGER NOT NULL, to_hub INTEGER NOT NULL, seal TEXT NOT NULL DEFAULT '', carrier TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'open', created_by INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, sent_at INTEGER NOT NULL DEFAULT 0, received_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ix_bags ON bags(workspace_id,status);
CREATE TABLE IF NOT EXISTS bag_items(bag_id INTEGER NOT NULL REFERENCES bags(id) ON DELETE CASCADE, parcel_id INTEGER NOT NULL, put_at INTEGER NOT NULL, got_at INTEGER NOT NULL DEFAULT 0, missing INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(bag_id,parcel_id));
CREATE INDEX IF NOT EXISTS ix_bag_items ON bag_items(parcel_id);
CREATE TABLE IF NOT EXISTS runs(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, hub_id INTEGER NOT NULL, rider_id INTEGER NOT NULL, day TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'open', expected INTEGER NOT NULL DEFAULT 0, counted INTEGER NOT NULL DEFAULT 0, notes TEXT NOT NULL DEFAULT '', remark TEXT NOT NULL DEFAULT '', created_by INTEGER NOT NULL DEFAULT 0, closed_by INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, closed_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ix_runs ON runs(workspace_id,status,day);
CREATE TABLE IF NOT EXISTS run_items(run_id INTEGER NOT NULL REFERENCES runs(id) ON DELETE CASCADE, parcel_id INTEGER NOT NULL, seq INTEGER NOT NULL, cod INTEGER NOT NULL, result TEXT NOT NULL DEFAULT '', collected INTEGER NOT NULL DEFAULT 0, reason TEXT NOT NULL DEFAULT '', at INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(run_id,parcel_id));
CREATE INDEX IF NOT EXISTS ix_run_items ON run_items(parcel_id);
CREATE TABLE IF NOT EXISTS return_notes(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, merchant_id INTEGER NOT NULL, hub_id INTEGER NOT NULL, receiver TEXT NOT NULL, created_by INTEGER NOT NULL, created_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS return_items(note_id INTEGER NOT NULL REFERENCES return_notes(id) ON DELETE CASCADE, parcel_id INTEGER NOT NULL UNIQUE, PRIMARY KEY(note_id,parcel_id));
CREATE TABLE IF NOT EXISTS journal(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, kind TEXT NOT NULL, ref TEXT NOT NULL DEFAULT '', note TEXT NOT NULL DEFAULT '', user_id INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_journal ON journal(workspace_id,id);
CREATE TABLE IF NOT EXISTS entries(id INTEGER PRIMARY KEY AUTOINCREMENT, journal_id INTEGER NOT NULL REFERENCES journal(id), workspace_id INTEGER NOT NULL, account TEXT NOT NULL, amount INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ix_entries ON entries(workspace_id,account);
CREATE INDEX IF NOT EXISTS ix_entries_journal ON entries(journal_id);
CREATE TABLE IF NOT EXISTS items(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, merchant_id INTEGER NOT NULL, parcel_id INTEGER NOT NULL DEFAULT 0, run_id INTEGER NOT NULL DEFAULT 0, kind TEXT NOT NULL, note TEXT NOT NULL DEFAULT '', cod INTEGER NOT NULL DEFAULT 0, fee INTEGER NOT NULL DEFAULT 0, cod_fee INTEGER NOT NULL DEFAULT 0, return_fee INTEGER NOT NULL DEFAULT 0, net INTEGER NOT NULL, ready INTEGER NOT NULL DEFAULT 0, payout_id INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
CREATE UNIQUE INDEX IF NOT EXISTS ix_items_parcel ON items(parcel_id) WHERE parcel_id>0;
CREATE INDEX IF NOT EXISTS ix_items ON items(workspace_id,merchant_id,payout_id);
CREATE TABLE IF NOT EXISTS payouts(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, merchant_id INTEGER NOT NULL, status TEXT NOT NULL DEFAULT 'draft', cod INTEGER NOT NULL, fee INTEGER NOT NULL, cod_fee INTEGER NOT NULL, return_fee INTEGER NOT NULL, other INTEGER NOT NULL, net INTEGER NOT NULL, count INTEGER NOT NULL, method TEXT NOT NULL DEFAULT '', account TEXT NOT NULL DEFAULT '', source TEXT NOT NULL DEFAULT '', reference TEXT NOT NULL DEFAULT '', created_by INTEGER NOT NULL, approved_by INTEGER NOT NULL DEFAULT 0, paid_by INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, approved_at INTEGER NOT NULL DEFAULT 0, paid_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ix_payouts ON payouts(workspace_id,merchant_id,status);
CREATE TABLE IF NOT EXISTS hook_log(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, merchant_id INTEGER NOT NULL, event TEXT NOT NULL, code TEXT NOT NULL, body TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'pending', tries INTEGER NOT NULL DEFAULT 0, next_at INTEGER NOT NULL, answer TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, sent_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ix_hook_log ON hook_log(status,next_at);
CREATE INDEX IF NOT EXISTS ix_hook_merchant ON hook_log(merchant_id,id);
`

type service struct {
	a  *platform.App
	db *platform.DB
}

// Setup registers modules, pages and background work.
func Setup(bg context.Context, a *platform.App) error {
	s := &service{a: a, db: a.DB}
	for _, m := range s.modules() {
		if err := a.AddResource(m); err != nil {
			return err
		}
	}
	if _, err := a.DB.Exec(schema); err != nil {
		return err
	}
	// a delivery that was under way when the server stopped is tried again
	if _, err := a.DB.Exec("UPDATE hook_log SET status='pending' WHERE status='sending'"); err != nil {
		return err
	}
	s.parcelRoutes()
	s.importRoutes()
	s.merchantRoutes()
	s.pickupRoutes()
	s.scanRoutes()
	s.bagRoutes()
	s.runRoutes()
	s.riderRoutes()
	s.returnRoutes()
	s.cashRoutes()
	s.payoutRoutes()
	s.reportRoutes()
	s.trackRoutes()
	s.hookRoutes()
	s.apiRoutes()
	a.Dashboard = s.dashboard
	a.Starter = s.starter
	a.Topics = s.topics
	a.KeyPeople = func(c *ctx) bool { m, err := s.who(c); return err == nil && m.merchant > 0 }
	a.Every(bg, 2*time.Second, s.sendHooks)
	a.Every(bg, time.Hour, func(context.Context) {
		_, _ = a.DB.Run("DELETE FROM once WHERE created_at<?", platform.Now()-30*86400)
		_, _ = a.DB.Run("DELETE FROM imports WHERE created_at<?", platform.Now()-7*86400)
		_, _ = a.DB.Run("DELETE FROM hook_log WHERE status IN('sent','failed') AND created_at<?", platform.Now()-60*86400)
	})
	return nil
}

func (s *service) modules() []*platform.Resource {
	used := func(table, cols, msg string) func(*ctx, int64) error {
		return func(c *ctx, id int64) error {
			for _, col := range strings.Split(cols, ",") {
				t, f, _ := strings.Cut(col, ".")
				if s.db.Int("SELECT COUNT(*) FROM "+t+" WHERE workspace_id=? AND "+f+"=?", c.WSID(), id) > 0 {
					return oops(msg)
				}
			}
			_ = table
			return nil
		}
	}
	return []*platform.Resource{
		{Key: "hubs", Title: "Hubs", Singular: "hub", Write: "owner", Read: "manager", Order: "id", Desc: "The places where parcels are sorted, bags are closed and riders hand in cash.", Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true},
			{Name: "short", Label: "Short code", Type: "text", Required: true, List: true, Help: "Two to five letters, printed large on labels and bags."},
			{Name: "address", Label: "Address", Type: "text", List: true}, {Name: "phone", Label: "Phone", Type: "text", List: true},
		}, Check: func(c *ctx, r Row) error {
			r["short"] = strings.ToUpper(r.S("short"))
			if n := len(r.S("short")); n < 2 || n > 5 || strings.Trim(r.S("short"), "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789") != "" {
				return oops("The short code has two to five letters or digits.")
			}
			if s.db.Int("SELECT COUNT(*) FROM hubs WHERE workspace_id=? AND short=? AND id<>?", c.WSID(), r["short"], r["id"]) > 0 {
				return oops("Another hub uses this short code.")
			}
			return nil
		}, Keep: used("hubs", "zones.hub_id,parcels.from_hub,parcels.to_hub,staff.hub_id,bags.from_hub,bags.to_hub", "This hub has zones, staff or parcels, so it cannot be deleted.")},
		{Key: "zones", Title: "Zones", Singular: "zone", Write: "owner", Read: "manager", Order: "city,name", Desc: "Delivery areas. The city and the kind of area decide the price band, the hub decides where a parcel is sorted.", Fields: []platform.Field{
			{Name: "name", Label: "Area", Type: "text", Required: true, List: true, Help: "Exactly as merchants write it in their CSV files."},
			{Name: "city", Label: "City or district", Type: "text", Required: true, List: true},
			{Name: "kind", Label: "Kind", Type: "select", Options: []string{"city", "suburb"}, Default: "city", List: true, Help: "A suburb has its own price for parcels from the same city."},
			{Name: "hub_id", Label: "Delivered by hub", Type: "ref", Ref: "hubs", Required: true, List: true},
			{Name: "days", Label: "Promised days", Type: "number", Default: "2", List: true, Help: "A parcel is late when it is not finished this many days after booking."},
		}, Check: func(c *ctx, r Row) error {
			if d := r.I("days"); d < 0 || d > 30 {
				return oops("Promised days must be between 0 and 30.")
			}
			if s.db.Int("SELECT COUNT(*) FROM zones WHERE workspace_id=? AND name=? COLLATE NOCASE AND id<>?", c.WSID(), r["name"], r["id"]) > 0 {
				return oops("There is already a zone with this name.")
			}
			return nil
		}, Keep: used("zones", "parcels.zone_id,pickup_points.zone_id", "Parcels or pickup addresses use this zone, so it cannot be deleted.")},
		{Key: "reasons", Title: "Reasons", Singular: "reason", Write: "owner", Read: "manager", Order: "kind,id", Desc: "What a rider can choose when a parcel is not delivered. Reports count these.", Fields: []platform.Field{
			{Name: "name", Label: "Reason", Type: "text", Required: true, List: true}, {Name: "bangla", Label: "In Bangla", Type: "text", List: true, Help: "Shown to riders under the English text."},
			{Name: "kind", Label: "Leads to", Type: "select", Options: []string{"reschedule", "refused"}, Default: "reschedule", List: true},
		}},
	}
}

// person is whoever acts: a member of the company, or the merchant behind a login or key.
type person struct {
	ws, uid, hub, merchant int64
	role                   string // owner, manager, editor (rider) or viewer (merchant)
	reads                  bool   // a key that may not change anything
}

func (p person) staff() bool { return p.role == "owner" || p.role == "manager" }

// who works out the person from the membership, also for API keys, so a key never sees more than its creator.
func (s *service) who(c *ctx) (person, error) {
	p := person{ws: c.WSID(), uid: c.UID()}
	m, err := s.db.One("SELECT m.role,COALESCE(s.hub_id,0) AS hub,COALESCE(l.merchant_id,0) AS merchant FROM members m JOIN users u ON u.id=m.user_id LEFT JOIN staff s ON s.workspace_id=m.workspace_id AND s.user_id=m.user_id LEFT JOIN merchant_logins l ON l.workspace_id=m.workspace_id AND l.email=u.email WHERE m.workspace_id=? AND m.user_id=?", p.ws, p.uid)
	if err != nil {
		return p, err
	}
	if m == nil {
		return p, platform.ErrForbidden
	}
	p.role = m.S("role")
	if p.role == "manager" {
		p.hub = m.I("hub")
	}
	if p.role == "viewer" {
		p.merchant = m.I("merchant")
	}
	p.reads = p.staff() && c.Role == "viewer"
	return p, nil
}

// page registers a panel route for exactly the named roles: o owner, m manager, r rider, s merchant (shop).
func (s *service) page(pattern, roles string, h func(*ctx, person) error) {
	s.a.Member(pattern, "viewer", func(c *ctx) error {
		p, err := s.who(c)
		if err != nil {
			return err
		}
		if !strings.Contains(roles, map[string]string{"owner": "o", "manager": "m", "editor": "r", "viewer": "s"}[p.role]) || p.role == "viewer" && p.merchant == 0 {
			return platform.ErrForbidden
		}
		return h(c, p)
	})
}

// at refuses work at a hub other than the manager’s own.
func (p person) at(hub int64) error {
	if p.role == "owner" || p.role == "manager" && (p.hub == 0 || p.hub == hub) {
		return nil
	}
	return oops("You work at another hub. Ask the owner to change your hub under Riders and staff.")
}

// workHub picks the hub of a screen: the manager’s own, the one asked for, or the first.
func (s *service) workHub(c *ctx, p person) (Row, []Row, error) {
	hs, err := s.db.All("SELECT * FROM hubs WHERE workspace_id=? ORDER BY id", p.ws)
	if err != nil {
		return nil, nil, err
	}
	if p.hub > 0 {
		hs = slices.DeleteFunc(hs, func(h Row) bool { return h.I("id") != p.hub })
	}
	if len(hs) == 0 {
		return nil, nil, oops("Add a hub first, under Hubs.")
	}
	for _, h := range hs {
		if h.S("id") == c.F("hub") {
			return h, hs, nil
		}
	}
	return hs[0], hs, nil
}

func (s *service) topics(c *ctx) []string {
	p, err := s.who(c)
	switch {
	case err != nil:
		return nil
	case p.staff():
		return []string{fmt.Sprintf("ws:%d", p.ws)}
	case p.role == "editor":
		return []string{fmt.Sprintf("rider:%d:%d", p.ws, p.uid)}
	case p.merchant > 0:
		return []string{fmt.Sprintf("merchant:%d:%d", p.ws, p.merchant)}
	}
	return nil
}

// changed tells open pages to load again. The event has no content: each page fetches only what its reader may see.
func (s *service) changed(ws, merchant, rider int64) {
	s.a.Hub.Publish(fmt.Sprintf("ws:%d", ws), "board", Row{})
	if merchant > 0 {
		s.a.Hub.Publish(fmt.Sprintf("merchant:%d:%d", ws, merchant), "board", Row{})
	}
	if rider > 0 {
		s.a.Hub.Publish(fmt.Sprintf("rider:%d:%d", ws, rider), "board", Row{})
	}
}

// tellMerchant notifies every login of a merchant.
func (s *service) tellMerchant(ws, merchant int64, title, href string) {
	rs, _ := s.db.All("SELECT m.user_id FROM members m JOIN users u ON u.id=m.user_id JOIN merchant_logins l ON l.workspace_id=m.workspace_id AND l.email=u.email WHERE m.workspace_id=? AND l.merchant_id=? AND m.role='viewer'", ws, merchant)
	for _, r := range rs {
		s.a.Notify(r.I("user_id"), title, href)
	}
}

func today() string           { return dayOf(platform.Now()) }
func dayOf(unix int64) string { return time.Unix(unix, 0).In(platform.Zone).Format("2006-01-02") }

// dayStart is the first second of a day such as 2027-01-31 in Dhaka.
func dayStart(day string) int64 {
	t, err := time.ParseInLocation("2006-01-02", day, platform.Zone)
	if err != nil {
		return 0
	}
	return t.Unix()
}

func addDays(day string, n int) string {
	t, err := time.Parse("2006-01-02", day)
	if err != nil {
		return day
	}
	return t.AddDate(0, 0, n).Format("2006-01-02")
}

// once runs fn a single time for a key. A repeated request gets the first result back.
func once(t *tx, ws int64, key string, fn func() (string, error)) (string, error) {
	if key == "" {
		return fn()
	}
	key = platform.Trunc(120, key)
	n, err := t.Changed("INSERT INTO once(workspace_id,key,created_at) VALUES(?,?,?) ON CONFLICT DO NOTHING", ws, key, platform.Now())
	if err != nil {
		return "", err
	}
	if n == 0 {
		r, err := t.One("SELECT result FROM once WHERE workspace_id=? AND key=?", ws, key)
		return r.S("result"), err
	}
	res, err := fn()
	if err == nil {
		_, err = t.Exec("UPDATE once SET result=? WHERE workspace_id=? AND key=?", res, ws, key)
	}
	return res, err
}

// starter gives a new company a working set-up that can be changed.
func (s *service) starter(ws, _ int64) error {
	return s.db.Do(func(t *tx) error {
		now := platform.Now()
		if _, err := t.Insert("company", Row{"workspace_id": ws}); err != nil {
			return err
		}
		hub, err := t.Insert("hubs", Row{"workspace_id": ws, "name": "Main hub", "short": "HUB", "created_at": now})
		if err != nil {
			return err
		}
		if _, err := t.Insert("zones", Row{"workspace_id": ws, "name": "City centre", "city": "Dhaka", "kind": "city", "hub_id": hub, "days": 2, "created_at": now}); err != nil {
			return err
		}
		return firstRules(t, ws)
	})
}

func firstRules(t *tx, ws int64) error {
	for _, r := range []Rate{{"city", 500, 6000, 1000, 1500, 100, 3000}, {"suburb", 500, 9000, 1000, 2000, 100, 4500}, {"outside", 500, 11000, 1000, 2500, 100, 5500}} {
		if err := saveRate(t, ws, 0, r); err != nil {
			return err
		}
	}
	for _, r := range [][3]string{
		{"Customer did not answer the phone", "ফোন ধরেননি", "reschedule"}, {"Customer asked for another day", "অন্য দিন নিতে চান", "reschedule"}, {"Address not found", "ঠিকানা পাওয়া যায়নি", "reschedule"}, {"Customer has no cash today", "আজ টাকা নেই", "reschedule"},
		{"Customer changed their mind", "আর নিতে চান না", "refused"}, {"Wrong or damaged product", "ভুল বা নষ্ট পণ্য", "refused"}, {"Price is different from the order", "দামে মিল নেই", "refused"}, {"Never ordered", "অর্ডার করেননি", "refused"},
	} {
		if _, err := t.Insert("reasons", Row{"workspace_id": ws, "name": r[0], "bangla": r[1], "kind": r[2], "created_at": platform.Now()}); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) company(ws int64) Row {
	r, _ := s.db.One("SELECT * FROM company WHERE workspace_id=?", ws)
	if r == nil {
		r = Row{"attempts": int64(3)}
	}
	return r
}

func init() {
	platform.Funcs["code"] = spaced
	platform.Funcs["barcode"], platform.Funcs["qr"], platform.Funcs["today"] = Barcode, QR, today
	platform.Funcs["kilos"] = func(v any) string { return kilos(Row{"n": v}.I("n")) }
	platform.Funcs["state"] = stateOf
	platform.Funcs["band"] = func(k string) string { return bandNames[k] }
	platform.Funcs["bp"] = func(v int64) string { return platform.Amount(v) }
	platform.Funcs["num"] = func(v any) int64 { return Row{"n": v}.I("n") }
	platform.Funcs["neg"] = func(v any) int64 { return -Row{"n": v}.I("n") }
	platform.Funcs["parcels"] = func(v any) string { return count(int(Row{"n": v}.I("n"))) }
	platform.Funcs["int"] = func(v any) int { return int(Row{"n": v}.I("n")) }
	platform.Funcs["add2"] = func(a, b any) int64 { r := Row{"a": a, "b": b}; return r.I("a") + r.I("b") }
	platform.Funcs["diff"] = func(a, b any) int64 { r := Row{"a": a, "b": b}; return r.I("a") - r.I("b") }
	platform.Funcs["sum3"] = func(a, b, c any) int64 { r := Row{"a": a, "b": b, "c": c}; return r.I("a") + r.I("b") + r.I("c") }
	platform.Funcs["bill"] = func(m map[string]int64, n int64) int64 { return m[fmt.Sprint(n)] }
	platform.Funcs["clock"] = func(v any) string { return time.Unix(Row{"n": v}.I("n"), 0).In(platform.Zone).Format("15:04") }
	platform.Funcs["stamp"] = func(v any) string {
		return time.Unix(Row{"n": v}.I("n"), 0).In(platform.Zone).Format("Mon 2 Jan, 15:04")
	}
	platform.Funcs["method"] = func(k string) string {
		return map[string]string{"bkash": "bKash", "nagad": "Nagad", "rocket": "Rocket", "bank": "Bank transfer", "cash": "Cash"}[k]
	}
	platform.Funcs["phoneintl"] = func(v string) string { return "+88" + v }
}

// count writes a number of parcels in words that fit it.
func count(n int) string {
	if n == 1 {
		return "1 parcel"
	}
	return fmt.Sprint(n, " parcels")
}
