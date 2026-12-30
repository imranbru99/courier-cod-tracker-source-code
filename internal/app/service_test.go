package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/imranbru99/courier-cod-tracker-source-code/internal/platform"
)

// firm is a small courier company with two hubs and two merchants.
type firm struct {
	*service
	t                                *testing.T
	ws, hubA, hubB, shop, shop2      int64
	owner, manager, rider, sam, sam2 person
	point, point2, hubRow, hubRowB   Row
}

func newFirm(t *testing.T) *firm {
	t.Helper()
	web := os.DirFS("../../web") // the real pages, so a broken template fails here
	a, err := platform.New(platform.Config{DataDir: t.TempDir(), Secret: "test", BaseURL: "http://x", AllowPrivateNet: true}, Brand, web)
	if err != nil {
		t.Fatal(err)
	}
	x, cancel := context.WithCancel(context.Background())
	cancel() // no background work
	if err := Setup(x, a); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.DB.Close() })
	f := &firm{service: &service{a: a, db: a.DB}, t: t}
	ids := map[string]int64{}
	for _, n := range []string{"owner", "manager", "rider", "sam", "sam2"} {
		// the slow password hash is not what these tests are about
		ids[n] = f.add("users", Row{"name": n, "email": n + "@x.test", "pass": "x"})
	}
	if f.ws, err = a.CreateWorkspace("Firm", ids["owner"]); err != nil {
		t.Fatal(err)
	}
	for n, r := range map[string]string{"manager": "manager", "rider": "editor", "sam": "viewer", "sam2": "viewer"} {
		if err := a.AddMember(f.ws, ids[n], r); err != nil {
			t.Fatal(err)
		}
	}
	f.hubA = a.DB.Int("SELECT id FROM hubs WHERE workspace_id=?", f.ws)
	f.hubB = f.add("hubs", Row{"workspace_id": f.ws, "name": "Hub B", "short": "HBB"})
	f.add("zones", Row{"workspace_id": f.ws, "name": "Savar", "city": "Dhaka", "kind": "suburb", "hub_id": f.hubA, "days": 2})
	f.add("zones", Row{"workspace_id": f.ws, "name": "Agrabad", "city": "Chattogram", "kind": "city", "hub_id": f.hubB, "days": 3})
	f.shop = f.add("merchants", Row{"workspace_id": f.ws, "name": "Shop One"})
	f.shop2 = f.add("merchants", Row{"workspace_id": f.ws, "name": "Shop Two"})
	for m, e := range map[int64]string{f.shop: "sam@x.test", f.shop2: "sam2@x.test"} {
		if _, err := a.DB.Run("INSERT INTO merchant_logins VALUES(?,?,?)", f.ws, e, m); err != nil {
			t.Fatal(err)
		}
	}
	z := a.DB.Int("SELECT id FROM zones WHERE workspace_id=? AND name='City centre'", f.ws)
	mk := func(shop int64) Row {
		id, err := a.DB.Insert("pickup_points", Row{"workspace_id": f.ws, "merchant_id": shop, "label": "Shop", "address": "Somewhere 1", "zone_id": z})
		if err != nil {
			t.Fatal(err)
		}
		r, _ := a.DB.One("SELECT * FROM pickup_points WHERE id=?", id)
		return r
	}
	f.point, f.point2 = mk(f.shop), mk(f.shop2)
	f.owner = person{ws: f.ws, uid: ids["owner"], role: "owner"}
	f.manager = person{ws: f.ws, uid: ids["manager"], role: "manager"}
	f.rider = person{ws: f.ws, uid: ids["rider"], role: "editor"}
	f.sam = person{ws: f.ws, uid: ids["sam"], role: "viewer", merchant: f.shop}
	f.sam2 = person{ws: f.ws, uid: ids["sam2"], role: "viewer", merchant: f.shop2}
	f.hubRow, _ = a.Record("hubs", f.ws, f.hubA)
	f.hubRowB, _ = a.Record("hubs", f.ws, f.hubB)
	return f
}

func (f *firm) add(table string, r Row) int64 {
	f.t.Helper()
	r["created_at"] = platform.Now()
	id, err := f.db.Insert(table, r)
	if err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *firm) ok(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *firm) no(err error, what string) {
	f.t.Helper()
	if err == nil {
		f.t.Fatalf("allowed: %s", what)
	}
}

func (f *firm) book(p person, pt Row, zone string, cod int64) string {
	f.t.Helper()
	c, err := f.bookOne(p, pt, Booking{Name: "Customer", Phone: "01712345678", Address: "House 1, Road 2", Zone: zone, Grams: 500, Cod: cod}, "")
	f.ok(err)
	return c
}

func (f *firm) status(code string) string {
	r, _ := f.db.One("SELECT status FROM parcels WHERE code=?", code)
	return r.S("status")
}

// ride books parcels and hands them to the rider.
func (f *firm) ride(cods ...int64) (int64, []string) {
	f.t.Helper()
	codes := []string{}
	for _, c := range cods {
		code := f.book(f.sam, f.point, "City centre", c)
		_, err := f.scanIn(f.manager, f.hubRow, code)
		f.ok(err)
		codes = append(codes, code)
	}
	var run int64
	f.ok(f.db.Do(func(t *tx) (err error) {
		run, err = addToRun(t, f.manager, f.hubA, f.rider.uid, codes)
		return err
	}))
	return run, codes
}

// books checks the ledger: every entry and the whole adds up to zero, and the merchants’ balances match the parcels.
func (f *firm) books() {
	f.t.Helper()
	if n := f.db.Int("SELECT COUNT(*) FROM (SELECT journal_id FROM entries GROUP BY journal_id HAVING SUM(amount)<>0)"); n > 0 {
		f.t.Errorf("%d journal entries are out of balance", n)
	}
	for _, m := range []int64{f.shop, f.shop2} {
		p := f.purse(f.ws, m)
		if p.I("balance") != p.I("ready")+p.I("riding")+p.I("stated") {
			f.t.Errorf("merchant %d: ledger %d, items %d + %d + %d", m, p.I("balance"), p.I("ready"), p.I("riding"), p.I("stated"))
		}
	}
}

func TestPrice(t *testing.T) {
	r := Rate{"city", 500, 6000, 1000, 1500, 100, 3000}
	for g, want := range map[int64]int64{1: 6000, 500: 6000, 501: 7500, 1500: 7500, 1501: 9000, 10000: 21000} {
		if got := r.Fee(g); got != want {
			t.Errorf("%d g: %d, want %d", g, got, want)
		}
	}
	for _, c := range [][3]int64{{125000, 100, 1250}, {149, 100, 1}, {150, 100, 2}, {99999, 150, 1500}, {0, 100, 0}, {100000, 0, 0}} {
		if got := codFee(c[0], c[1]); got != c[2] {
			t.Errorf("cod fee of %d at %d: %d, want %d", c[0], c[1], got, c[2])
		}
	}
	z := func(city, kind string) Row { return Row{"city": city, "kind": kind} }
	if bandOf(z("Dhaka", "city"), z("dhaka", "city")) != "city" || bandOf(z("Dhaka", "city"), z("Dhaka", "suburb")) != "suburb" || bandOf(z("Dhaka", "city"), z("Khulna", "city")) != "outside" {
		t.Error("bands")
	}
	for in, want := range map[string]int64{"1,250.50": 125050, "১২৫০": 125000, "৳ 5": 500, "0.5": 50, "": 0, "7.05": 705} {
		if got, err := parseTaka(in); err != nil || got != want {
			t.Errorf("%q: %d, %v", in, got, err)
		}
	}
	for _, in := range []string{"-5", "1.234", "abc", "1.-5", "1e5", "+3", "999999999999"} {
		if v, err := parseTaka(in); err == nil {
			t.Errorf("%q was read as %d", in, v)
		}
	}
	for in, want := range map[string]int64{"0.5": 500, "2": 2000, "1.25 kg": 1250, "০.৫": 500, ".3": 300} {
		if got, err := parseGrams(in); err != nil || got != want {
			t.Errorf("%q: %d, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "0", "-1", "101", "0.1234"} {
		if _, err := parseGrams(in); err == nil {
			t.Errorf("weight %q accepted", in)
		}
	}
	for in, want := range map[string]string{"+880 1712-345678": "01712345678", "1712345678": "01712345678", "০১৭১২৩৪৫৬৭৮": "01712345678"} {
		if got, err := phoneOf(in); err != nil || got != want {
			t.Errorf("phone %q: %s, %v", in, got, err)
		}
	}
	for _, in := range []string{"0171234567", "01212345678", "hello", "017123456789"} {
		if _, err := phoneOf(in); err == nil {
			t.Errorf("phone %q accepted", in)
		}
	}
}

func TestOwnRateCard(t *testing.T) {
	f := newFirm(t)
	f.ok(f.db.Do(func(t *tx) error { return saveRate(t, f.ws, f.shop2, Rate{"city", 1000, 4500, 500, 700, 50, 0}) }))
	b := Booking{Name: "A", Phone: "01712345678", Address: "House 1, Road 2", Zone: "city CENTRE", Grams: 1200, Cod: 100000}
	q1, err := b.check(f.db, f.point)
	f.ok(err)
	q2, err := b.check(f.db, f.point2)
	f.ok(err)
	if q1.Fee != 7500 || q1.CodFee != 1000 || q1.Net != 91500 || q2.Fee != 5200 || q2.CodFee != 500 {
		t.Errorf("standard %+v, own %+v", q1, q2)
	}
	b.Zone = "Agrabad"
	if q, err := b.check(f.db, f.point2); err != nil || q.Fee != 13500 { // no own price for this route
		t.Errorf("outside: %d, %v", q.Fee, err)
	}
	code := f.book(f.sam, f.point, "City centre", 100000)
	f.ok(f.db.Do(func(t *tx) error { return saveRate(t, f.ws, 0, Rate{"city", 500, 9900, 1000, 1500, 100, 3000}) }))
	if r, _ := f.db.One("SELECT fee FROM parcels WHERE code=?", code); r.I("fee") != 6000 {
		t.Error("a new rate changed a parcel that was already booked")
	}
}

func TestFlow(t *testing.T) {
	for from, tos := range flow {
		if stateOf(from).Name == from {
			t.Errorf("state %s has no name", from)
		}
		for _, to := range tos {
			if _, ok := flow[to]; !ok {
				t.Errorf("%s leads to the unknown state %s", from, to)
			}
		}
	}
	f := newFirm(t)
	code := f.book(f.sam, f.point, "City centre", 50000)
	for _, to := range []string{"delivered", "out", "returned", "in_transit", "partial"} {
		err := f.db.Do(func(t *tx) error {
			p, _ := parcelTx(t, f.ws, code)
			return move(t, p, to, 1, 0, "", nil)
		})
		f.no(err, "booked to "+to)
	}
	_, err := f.cancel(f.sam2, code)
	f.no(err, "another merchant cancels")
	_, err = f.cancel(f.sam, code)
	f.ok(err)
	_, err = f.scanIn(f.manager, f.hubRow, code)
	f.no(err, "a cancelled parcel is received")
}

func TestDeliveryAndHandover(t *testing.T) {
	f := newFirm(t)
	run, c := f.ride(100000, 50000, 80000)
	give := func(code string, r Result) (string, error) { return f.deliver(f.rider, code, r) }
	_, err := give(c[0], Result{Kind: "delivered", Cash: 90000, Receiver: "A"})
	f.no(err, "less cash than due")
	_, err = f.deliver(person{ws: f.ws, uid: f.sam.uid, role: "editor"}, c[0], Result{Kind: "delivered", Cash: 100000, Receiver: "A"})
	f.no(err, "another rider delivers")
	_, err = give(c[0], Result{Kind: "delivered", Cash: 100000, Receiver: "A", Key: "k1"})
	f.ok(err)
	_, err = give(c[1], Result{Kind: "partial", Cash: 20000, Receiver: "B", Reason: "one shirt"})
	f.ok(err)
	_, err = give(c[2], Result{Kind: "refused", Reason: "Never ordered"})
	f.ok(err)
	// 1,000 + 200 collected, two delivery fees of 60, COD fees of 10 and 2
	if got := f.balance(f.ws, riderAcc(f.rider.uid)); got != 120000 {
		t.Errorf("rider holds %d", got)
	}
	if got := f.purse(f.ws, f.shop); got.I("riding") != 120000-12000-1200 || got.I("ready") != 0 {
		t.Errorf("purse %v", got)
	}
	f.books()
	_, err = f.closeRun(f.manager, run, 120000, 120000, "", "")
	f.no(err, "closing with parcels still outside")
	part, _ := f.db.One("SELECT code FROM parcels WHERE parent_id>0")
	for _, x := range []string{c[2], part.S("code")} {
		_, err = f.scanIn(f.manager, f.hubRow, x)
		f.ok(err)
		if f.status(x) != "returning" {
			t.Errorf("%s is %s", x, f.status(x))
		}
	}
	_, err = f.closeRun(f.manager, run, 115000, 115000, "", "note")
	f.no(err, "closing on an outdated total")
	_, err = f.closeRun(f.manager, run, 115000, 120000, "", "")
	f.no(err, "a shortage without a remark")
	_, err = f.closeRun(f.manager, run, 115000, 120000, "", "lost a note")
	f.ok(err)
	_, err = f.closeRun(f.manager, run, 115000, 120000, "", "again")
	f.no(err, "closing twice")
	for acc, want := range map[string]int64{hubAcc(f.hubA): 115000, dueAcc(f.rider.uid): 5000, riderAcc(f.rider.uid): 0, merchantAcc(f.shop): -106800} {
		if got := f.balance(f.ws, acc); got != want {
			t.Errorf("%s: %d, want %d", acc, got, want)
		}
	}
	// the returned parcel costs its return fee, the goods of the partial delivery cost nothing
	_, _, err = f.giveBack(f.manager, f.hubA, f.shop, "Sam", []string{c[2], part.S("code")})
	f.ok(err)
	if got := f.purse(f.ws, f.shop); got.I("ready") != 106800-3000 {
		t.Errorf("ready %v", got)
	}
	f.no(f.undo(f.manager, c[0]), "undo after the handover")
	f.books()
}

func TestDoubleTap(t *testing.T) {
	f := newFirm(t)
	_, c := f.ride(100000, 60000)
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if _, err := f.deliver(f.rider, c[0], Result{Kind: "delivered", Cash: 100000, Receiver: "A", Key: "same"}); err != nil {
				t.Error(err)
			}
			if _, err := f.deliver(f.rider, c[1], Result{Kind: "partial", Cash: 10000, Receiver: "A", Reason: "half", Key: "part"}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := f.balance(f.ws, riderAcc(f.rider.uid)); got != 110000 {
		t.Errorf("rider holds %d", got)
	}
	if n := f.db.Int("SELECT COUNT(*) FROM items"); n != 2 {
		t.Errorf("%d charges", n)
	}
	if n := f.db.Int("SELECT COUNT(*) FROM parcels WHERE parent_id>0"); n != 1 {
		t.Errorf("%d return parcels", n)
	}
	f.books()
	f.ok(f.undo(f.manager, c[0]))
	f.ok(f.undo(f.manager, c[1]))
	if f.balance(f.ws, riderAcc(f.rider.uid)) != 0 || f.balance(f.ws, merchantAcc(f.shop)) != 0 || f.status(c[0]) != "out" || f.db.Int("SELECT COUNT(*) FROM parcels WHERE parent_id>0") != 0 {
		t.Error("undo left something behind")
	}
	f.books()
}

func TestAttemptLimit(t *testing.T) {
	f := newFirm(t)
	_, c := f.ride(100000)
	for i := 1; i <= 3; i++ {
		_, err := f.deliver(f.rider, c[0], Result{Kind: "reschedule", Reason: "Address not found"})
		f.ok(err)
		want := map[bool]string{true: "attempted", false: "back"}[i < 3]
		if got := f.status(c[0]); got != want {
			t.Fatalf("after attempt %d: %s", i, got)
		}
		_, err = f.scanIn(f.manager, f.hubRow, c[0])
		f.ok(err)
		if i < 3 {
			f.ok(f.db.Do(func(t *tx) error {
				_, err := addToRun(t, f.manager, f.hubA, f.rider.uid, c)
				return err
			}))
		}
	}
	if f.status(c[0]) != "returning" {
		t.Error("the parcel does not go back")
	}
}

func TestDeliveryCode(t *testing.T) {
	f := newFirm(t)
	_, err := f.db.Run("UPDATE merchants SET need_code=1 WHERE id=?", f.shop)
	f.ok(err)
	_, c := f.ride(100000)
	r, _ := f.db.One("SELECT pin FROM parcels WHERE code=?", c[0])
	page := func(want bool) {
		t.Helper()
		if code, body := f.web(f.sam, "GET", "/app/parcels/"+c[0], ""); code != 200 || strings.Contains(body, r.S("pin")+"</p>") != want {
			t.Errorf("parcel page: %d, delivery code shown should be %v", code, want)
		}
	}
	page(true)
	wrong := "0000"
	if r.S("pin") == wrong {
		wrong = "1111"
	}
	for range maxPinTries {
		_, err = f.deliver(f.rider, c[0], Result{Kind: "delivered", Cash: 100000, Receiver: "A", Pin: wrong})
		f.no(err, "a wrong delivery code")
	}
	_, err = f.deliver(f.rider, c[0], Result{Kind: "delivered", Cash: 100000, Receiver: "A", Pin: r.S("pin")})
	f.no(err, "a sixth try")
	_, err = f.db.Run("UPDATE parcels SET pin_tries=0")
	f.ok(err)
	_, err = f.deliver(f.rider, c[0], Result{Kind: "delivered", Cash: 100000, Receiver: "A", Pin: r.S("pin")})
	f.ok(err)
	page(false)
}

func TestBags(t *testing.T) {
	f := newFirm(t)
	a, b, near := f.book(f.sam, f.point, "Agrabad", 1000), f.book(f.sam, f.point, "Agrabad", 2000), f.book(f.sam, f.point, "City centre", 0)
	for _, x := range []string{a, b, near} {
		_, err := f.scanIn(f.manager, f.hubRow, x)
		f.ok(err)
	}
	bag := f.add("bags", Row{"workspace_id": f.ws, "code": newCode(bagPrefix), "from_hub": f.hubA, "to_hub": f.hubB})
	_, err := f.scanBag(f.manager, bag, near)
	f.no(err, "a local parcel in a bag")
	f.no(f.sendBag(f.manager, bag, "", ""), "sending an empty bag")
	for _, x := range []string{a, b} {
		_, err := f.scanBag(f.manager, bag, x)
		f.ok(err)
	}
	if r, err := f.scanBag(f.manager, bag, a); err != nil || !r.Warn {
		t.Error("a second scan must only warn")
	}
	f.no(f.sendBag(person{ws: f.ws, role: "manager", hub: f.hubB}, bag, "", ""), "sending from another hub")
	f.ok(f.sendBag(f.manager, bag, "S-1", "Night bus"))
	if f.status(a) != "in_transit" {
		t.Error(f.status(a))
	}
	_, err = f.scanIn(f.manager, f.hubRowB, a)
	f.ok(err)
	n, err := f.finishBag(f.manager, bag)
	f.ok(err)
	if n != 1 || f.db.Int("SELECT missing FROM parcels WHERE code=?", b) != 1 {
		t.Error("the missing parcel was not found out")
	}
	if r, err := f.scanIn(f.manager, f.hubRowB, b); err != nil || !strings.HasPrefix(r.Text, "Found again") {
		t.Errorf("%+v %v", r, err)
	}
	if f.db.Int("SELECT missing FROM parcels WHERE code=?", b) != 0 || f.db.Int("SELECT SUM(missing) FROM bag_items") != 0 {
		t.Error("the parcel is still marked missing")
	}
}

func TestPayoutOnce(t *testing.T) {
	f := newFirm(t)
	run, c := f.ride(100000, 200000)
	for i, x := range c {
		_, err := f.deliver(f.rider, x, Result{Kind: "delivered", Cash: int64(i+1) * 100000, Receiver: "A"})
		f.ok(err)
	}
	_, err := f.draftPayout(f.manager, f.shop)
	f.no(err, "a statement before the cash is at the hub")
	_, err = f.closeRun(f.manager, run, 300000, 300000, "", "")
	f.ok(err)
	var wg sync.WaitGroup
	var mu sync.Mutex
	ids := []int64{}
	for range 10 {
		wg.Go(func() {
			if id, err := f.draftPayout(f.manager, f.shop); err == nil {
				mu.Lock()
				ids = append(ids, id)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if len(ids) != 1 {
		t.Fatalf("%d statements for the same parcels", len(ids))
	}
	f.no(f.payPayout(f.owner, ids[0], "bank", "TX"), "paying a draft")
	_, err = f.db.Run("UPDATE payouts SET status='approved'")
	f.ok(err)
	f.no(f.payPayout(f.manager, ids[0], "bank", "TX"), "a manager pays")
	paid := 0
	for range 10 {
		wg.Go(func() {
			if f.payPayout(f.owner, ids[0], hubAcc(f.hubA), "TX") == nil {
				mu.Lock()
				paid++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	want := int64(300000 - 12000 - 3000)
	if paid != 1 || f.balance(f.ws, hubAcc(f.hubA)) != 300000-want || f.balance(f.ws, merchantAcc(f.shop)) != 0 {
		t.Errorf("paid %d times, box %d, owed %d", paid, f.balance(f.ws, hubAcc(f.hubA)), f.balance(f.ws, merchantAcc(f.shop)))
	}
	if _, err := f.db.Run("INSERT INTO items(workspace_id,merchant_id,parcel_id,kind,net,created_at) SELECT workspace_id,merchant_id,parcel_id,kind,net,created_at FROM items LIMIT 1"); err == nil {
		t.Error("a parcel was charged twice")
	}
	f.books()
}

func TestLedgerRefusesImbalance(t *testing.T) {
	f := newFirm(t)
	f.no(f.db.Do(func(t *tx) error { return post(t, f.ws, 1, "x", "", "", line{"a", 5}, line{"b", -4}) }), "an entry out of balance")
	if f.db.Int("SELECT COUNT(*) FROM journal") != 0 {
		t.Error("something was written")
	}
	f.no(f.bookCash(f.owner, f.hubA, "expense", "expense:hub", "fuel", -100), "spending from an empty box")
}

func TestImport(t *testing.T) {
	f := newFirm(t)
	csv := "\ufeffName,Mobile,Address,Area,Weight,COD,Order\nRina,01712345678,\"House 1, Road 2\",city centre,0.5,1250.50,A1\nKarim,123,House 5 Road 6,City centre,1,0,A2\nJoy,1812345678,House 7 Road 8,Nowhere,1,10,A3\nMim,01912345678,House 9 Road 1,Savar,2,300,A1\n\nNila,01912345678,House 9 Road 1,Savar,2,300,A5\n"
	rows, err := readImport(f.db, f.point, csv)
	f.ok(err)
	bad := ""
	for _, r := range rows {
		if r.Error != "" {
			bad += fmt.Sprint(r.Line, " ")
		}
	}
	if len(rows) != 5 || bad != "3 4 5 " || rows[0].Quote.Cod != 125050 || rows[4].Quote.Fee != 13000 {
		t.Errorf("%d rows, errors in %s, %+v", len(rows), bad, rows)
	}
	_, err = readImport(f.db, f.point, "name,phone\nA,1")
	f.no(err, "a file without the needed columns")
	id := f.add("imports", Row{"workspace_id": f.ws, "merchant_id": f.shop, "point_id": f.point.I("id"), "user_id": f.sam.uid, "body": csv})
	im, _ := f.db.One("SELECT * FROM imports WHERE id=?", id)
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() { _, _ = f.runImport(f.sam, im, f.point) })
	}
	wg.Wait()
	if n := f.db.Int("SELECT COUNT(*) FROM parcels"); n != 2 {
		t.Errorf("%d parcels booked", n)
	}
}

// web opens a page or API route as a member.
func (f *firm) web(p person, method, path, body string) (int, string) {
	f.t.Helper()
	tok := platform.Token(8)
	_, err := f.db.Run("INSERT INTO sessions(token,user_id,workspace_id,created_at,expires_at) VALUES(?,?,?,0,?)", platform.Hash(tok), p.uid, f.ws, platform.Now()+999)
	f.ok(err)
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.AddCookie(&http.Cookie{Name: "sid", Value: tok})
	if method == "POST" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	w := httptest.NewRecorder()
	f.a.Handler().ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func TestRoles(t *testing.T) {
	f := newFirm(t)
	run, c := f.ride(100000)
	other := f.book(f.sam2, f.point2, "City centre", 5000)
	for _, x := range []struct {
		p      person
		m, url string
		want   int
	}{
		{f.sam, "GET", "/app/parcels/" + c[0], 200}, {f.sam, "GET", "/app/parcels/" + other, 404}, {f.sam2, "GET", "/app/parcels/" + c[0], 404}, {f.manager, "GET", "/app/parcels/" + other, 200},
		{f.sam, "GET", "/app/cash", 403}, {f.sam, "GET", "/app/reports", 403}, {f.sam, "GET", "/app/merchants", 403}, {f.sam, "GET", fmt.Sprint("/app/merchants/", f.shop2), 403}, {f.sam, "GET", "/app/runs", 403}, {f.sam, "GET", "/app/dispatch", 403}, {f.sam, "GET", "/app/hubs", 403}, {f.sam, "GET", "/app/zones/export.csv", 403}, {f.sam, "GET", "/app/reports/merchants.csv", 403}, {f.sam, "GET", "/app/team", 403}, {f.sam, "GET", "/app/ledger", 403}, {f.sam, "GET", "/app/api-keys", 200},
		{f.sam, "POST", fmt.Sprint("/app/merchants/", f.shop2), 404}, {f.sam, "POST", "/app/parcels/" + other + "/cancel", 404}, {f.sam, "POST", "/app/parcels/" + c[0] + "/undo", 403}, {f.sam, "POST", "/app/payouts", 403},
		{f.rider, "GET", "/app/parcels", 403}, {f.rider, "GET", "/app/parcels/export.csv", 403}, {f.rider, "GET", "/app/parcels/" + c[0], 403}, {f.rider, "GET", "/app/rider/" + c[0], 200}, {f.rider, "GET", "/app/rider/" + other, 404}, {f.rider, "GET", "/app/payouts", 403}, {f.rider, "GET", "/app/api-keys", 403}, {f.rider, "GET", "/app/book", 403}, {f.rider, "GET", "/app/reasons", 403}, {f.rider, "POST", fmt.Sprint("/app/runs/", run, "/close"), 403}, {f.rider, "POST", "/app/book", 403},
		{f.manager, "GET", "/app/ledger", 403}, {f.manager, "POST", "/app/rates", 403}, {f.manager, "POST", "/app/hubs", 403}, {f.manager, "GET", "/app/rider/" + c[0], 403},
	} {
		if got, _ := f.web(x.p, x.m, x.url, ""); got != x.want {
			t.Errorf("%s %s %s: %d, want %d", x.p.role, x.m, x.url, got, x.want)
		}
	}
	if _, body := f.web(f.sam, "GET", "/app/parcels/export.csv?merchant="+fmt.Sprint(f.shop2), ""); !strings.Contains(body, c[0]) || strings.Contains(body, other) {
		t.Error("the CSV shows the wrong parcels")
	}
	// another company sees nothing of this one
	uid := f.add("users", Row{"name": "o", "email": "o@x.test", "pass": "x"})
	ws, err := f.a.CreateWorkspace("Other", uid)
	f.ok(err)
	o := person{ws: ws, uid: uid, role: "owner"}
	if _, err := f.parcel(o, c[0]); err != platform.ErrNotFound {
		t.Error("a parcel of another company was found")
	}
	if _, err := f.run(o, run); err != platform.ErrNotFound {
		t.Error("a run sheet of another company was found")
	}
	if _, err := f.scanIn(o, f.hubRow, other); err == nil {
		t.Error("a parcel of another company was scanned")
	}
	if tp := f.topicsOf(f.sam); len(tp) != 1 || tp[0] != fmt.Sprintf("merchant:%d:%d", f.ws, f.shop) {
		t.Errorf("a merchant follows %v", tp)
	}
	if tp := f.topicsOf(f.rider); len(tp) != 1 || !strings.HasPrefix(tp[0], "rider:") {
		t.Errorf("a rider follows %v", tp)
	}
}

func (f *firm) topicsOf(p person) []string {
	return f.topics(&ctx{App: f.a, User: Row{"id": p.uid}, WS: Row{"id": f.ws}})
}

func TestAPI(t *testing.T) {
	f := newFirm(t)
	key := func(p person, role string) string {
		k := platform.Token(8)
		f.add("api_keys", Row{"workspace_id": f.ws, "name": "k", "prefix": "k", "hash": platform.Hash(k), "role": role, "created_by": p.uid})
		return k
	}
	call := func(k, method, path, body, once string) (int, map[string]any) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+k)
		r.Header.Set("Idempotency-Key", once)
		w := httptest.NewRecorder()
		f.a.Handler().ServeHTTP(w, r)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	sam, sam2, boss, look := key(f.sam, "viewer"), key(f.sam2, "viewer"), key(f.manager, "editor"), key(f.manager, "viewer")
	body := `{"name":"Rina","phone":"01712345678","address":"House 1, Road 2","area":"Savar","weight":0.7,"cod":"1250.50","order_number":"A-1"}`
	st, p1 := call(sam, "POST", "/api/v1/parcels", body, "x1")
	if st != 201 || p1["delivery_fee"] != 110.0 || p1["cod"] != 1250.5 {
		t.Fatalf("%d %v", st, p1)
	}
	if _, p2 := call(sam, "POST", "/api/v1/parcels", body, "x1"); p2["tracking_code"] != p1["tracking_code"] {
		t.Error("a repeated request booked again")
	}
	code := fmt.Sprint(p1["tracking_code"])
	for _, x := range []struct {
		k, m, path string
		want       int
	}{
		{sam, "GET", "/api/v1/parcels/" + code, 200}, {sam2, "GET", "/api/v1/parcels/" + code, 404}, {boss, "GET", "/api/v1/parcels/" + code, 200}, {sam2, "POST", "/api/v1/parcels/" + code + "/cancel", 404}, {look, "POST", "/api/v1/parcels/" + code + "/cancel", 403},
		{sam, "GET", "/api/v1/hubs", 403}, {boss, "GET", "/api/v1/hubs", 200}, {"nonsense", "GET", "/api/v1/parcels", 401}, {sam, "GET", "/api/v1/balance", 200}, {sam, "POST", "/api/v1/hubs", 403},
	} {
		if got, b := call(x.k, x.m, x.path, "{}", ""); got != x.want {
			t.Errorf("%s %s: %d, want %d (%v)", x.m, x.path, got, x.want, b)
		}
	}
	if _, l := call(sam2, "GET", "/api/v1/parcels?merchant="+fmt.Sprint(f.shop), "", ""); l["total"] != 0.0 {
		t.Errorf("another merchant lists %v parcels", l["total"])
	}
	if st, b := call(sam, "POST", "/api/v1/parcels", `{"name":"x","phone":"1","address":"House 1, Road 2","area":"Savar","weight":1}`, ""); st != 422 || b["error"] == "" {
		t.Errorf("%d %v", st, b)
	}
}

func TestPublicTracking(t *testing.T) {
	f := newFirm(t)
	_, c := f.ride(123400)
	seen := func() {
		t.Helper()
		if code, body := f.web(f.sam, "GET", "/t/"+c[0], ""); code != 200 || strings.Contains(body, "Secret") || strings.Contains(body, "House 1") {
			t.Errorf("tracking page: %d", code)
		}
	}
	seen()
	_, err := f.deliver(f.rider, c[0], Result{Kind: "delivered", Cash: 123400, Receiver: "Secret Person"})
	f.ok(err)
	seen()
	r, steps, err := f.publicView(c[0])
	f.ok(err)
	all := jsonText(r) + jsonText(steps)
	for _, x := range []string{"Customer", "Secret", "01712345678", "House 1", `"cod"`, "collected", `"rider`, "pin", "note"} {
		if strings.Contains(strings.ReplaceAll(all, c[0], ""), x) {
			t.Errorf("strangers can read %q in %s", x, all)
		}
	}
	if len(steps) != 4 || stage(r.S("status")) != 4 {
		t.Errorf("%d steps", len(steps))
	}
}

func TestWebhook(t *testing.T) {
	f := newFirm(t)
	var mu sync.Mutex
	got, fail := []string{}, true
	secret := "whsec_test"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		h := r.Header.Get("X-Dakkhata-Signature")
		var at int64
		_, _ = fmt.Sscanf(h, "t=%d,", &at)
		if h != sign(secret, string(b), at) {
			t.Error("the signature does not match")
		}
		if fail {
			w.WriteHeader(500)
			return
		}
		got = append(got, string(b))
	}))
	defer srv.Close()
	_, err := f.db.Run("UPDATE merchants SET hook_url=?,hook_secret=? WHERE id=?", srv.URL, f.a.Seal(secret), f.shop)
	f.ok(err)
	code := f.book(f.sam, f.point, "Savar", 1000)
	f.book(f.sam2, f.point2, "Savar", 1000) // has no webhook
	f.sendHooks(context.Background())
	r, _ := f.db.One("SELECT * FROM hook_log")
	if r.S("status") != "pending" || r.I("tries") != 1 || r.I("next_at") < platform.Now()+50 || !strings.Contains(r.S("answer"), "500") {
		t.Fatalf("after a failure: %v", r)
	}
	fail = false
	_, err = f.db.Run("UPDATE hook_log SET next_at=0")
	f.ok(err)
	f.sendHooks(context.Background())
	f.sendHooks(context.Background())
	if len(got) != 1 || !strings.Contains(got[0], code) || !strings.Contains(got[0], `"cod":10`) {
		t.Fatalf("received %v", got)
	}
	for ip, private := range map[string]bool{"127.0.0.1": true, "10.1.2.3": true, "169.254.169.254": true, "::1": true, "::ffff:192.168.1.1": true, "100.64.1.1": true, "0.0.0.0": true, "8.8.8.8": false, "2606:4700::1111": false} {
		if privateAddr(netip.MustParseAddr(ip)) != private {
			t.Errorf("%s", ip)
		}
	}
}

func TestReportsRun(t *testing.T) {
	f := newFirm(t)
	run, c := f.ride(100000, 50000)
	_, err := f.deliver(f.rider, c[0], Result{Kind: "delivered", Cash: 100000, Receiver: "A"})
	f.ok(err)
	_, err = f.deliver(f.rider, c[1], Result{Kind: "refused", Reason: "Never ordered"})
	f.ok(err)
	_, err = f.scanIn(f.manager, f.hubRow, c[1])
	f.ok(err)
	_, err = f.closeRun(f.manager, run, 100000, 100000, "", "")
	f.ok(err)
	_, _, err = f.giveBack(f.manager, f.hubA, f.shop, "Sam", c[1:])
	f.ok(err)
	rs, err := f.reports(f.ws, today(), today())
	f.ok(err)
	for _, r := range rs {
		if len(r.Rows) != 1 {
			t.Errorf("%s has %d rows", r.Key, len(r.Rows))
			continue
		}
		if r.Key == "zones" && (r.Rows[0][1] != int64(2) || r.Rows[0][5] != int64(50)) || r.Key == "ageing" && r.Rows[0][5] != int64(100000-6000-1000-3000) {
			t.Errorf("%s: %v", r.Key, r.Rows)
		}
	}
	f.books()
}
