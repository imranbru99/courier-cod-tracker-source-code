package app

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/imranbru99/courier-cod-tracker-source-code/internal/platform"
)

const seedDays = 24

type sampler struct {
	*service
	r                    *rand.Rand
	ws                   int64
	boss, clerk          person
	hubs                 []Row
	points               []Row
	riders               map[int64][]person // by hub
	names, streets, junk []string
	areas                map[string][]string // by city
}

// at moves the clock to a moment in the past.
func (s *sampler) at(unix int64) { platform.Shift(unix - time.Now().Unix()) }

func (s *sampler) pick(v []string) string { return v[s.r.IntN(len(v))] }

// Seed fills the demo company with about three weeks of work. It uses the same functions as the pages, so every sum is real.
func Seed(a *platform.App, ws, owner int64) error {
	defer platform.Shift(0)
	s := &sampler{service: &service{a: a, db: a.DB}, r: rand.New(rand.NewPCG(7, 2026)), ws: ws, riders: map[int64][]person{}}
	now := time.Now().Unix()
	uid := func(mail string) int64 { return a.DB.Int("SELECT id FROM users WHERE email=?", mail+"@demo.test") }
	s.boss, s.clerk = person{ws: ws, uid: owner, role: "owner"}, person{ws: ws, uid: uid("manager"), role: "manager"}
	for m, n := range map[string]string{"owner": "Farhana Kabir", "manager": "Nasrin Akter", "editor": "Jewel Mia", "viewer": "Tania Rahman"} {
		if _, err := a.DB.Run("UPDATE users SET name=?,timezone='Asia/Dhaka' WHERE email=?", n, m+"@demo.test"); err != nil {
			return err
		}
	}
	for _, q := range []string{
		"UPDATE workspaces SET name='Padma Line Courier' WHERE id=?1", "UPDATE tickets SET subject='Can two hubs share one van?',user_id=(SELECT user_id FROM members WHERE workspace_id=?1 AND role='manager') WHERE workspace_id=?1",
		"UPDATE ticket_messages SET body='Our van serves two hubs in one trip. Do we need one bag or two?',user_id=(SELECT user_id FROM members WHERE workspace_id=?1 AND role='manager') WHERE staff=0 AND ticket_id IN(SELECT id FROM tickets WHERE workspace_id=?1)",
		"UPDATE ticket_messages SET body='Two bags, one for each hub. Each has its own manifest, so a missing parcel is found at the right place.' WHERE staff=1 AND ticket_id IN(SELECT id FROM tickets WHERE workspace_id=?1)",
	} {
		if _, err := a.DB.Exec(q, ws); err != nil {
			return err
		}
	}
	s.names = []string{"Rina Sultana", "Imtiaz Karim", "Sharmin Jahan", "Mahbub Alam", "Lamia Hossain", "Shuvo Dey", "Nusrat Mim", "Anwar Kabir", "Puja Saha", "Tanvir Ahsan", "Rokeya Begum", "Fahim Reza", "Moumita Paul", "Sabbir Khan", "Jannat Ara", "Arif Chowdhury", "Sadia Afrin", "Kazi Rasel", "Bithi Roy", "Omar Faruk", "Tahmina Nur", "Rakib Hasan", "Maliha Zaman", "Selim Uddin"}
	s.streets = []string{"House 12, Road 3", "Flat 4B, Lake View Tower", "House 7, Lane 2, beside the school", "Shop 21, Market Road", "House 45, Block C", "Level 5, Garden Plaza", "House 3, Mosque Road", "Flat 2A, Green House", "House 88, Avenue 4", "Holding 19, Station Road"}
	s.junk = []string{"", "", "", "Call before you come", "Leave with the guard if I am at work", "Fragile", "Deliver after 4 pm"}
	if err := s.world(); err != nil {
		return err
	}
	for d := -seedDays; d < 0; d++ {
		if err := s.day(addDays(dayOf(now), d), d, func(minutes int) int64 { return dayStart(addDays(dayOf(now), d)) + int64(minutes)*60 }); err != nil {
			return fmt.Errorf("sample day %d: %w", d, err)
		}
	}
	// today ends in the middle of the work, whatever the time is
	start := max(dayStart(dayOf(now))+30, now-6*3600)
	if err := s.day(dayOf(now), 0, func(minutes int) int64 { return start + (now-start)*int64(minutes)/1140 }); err != nil {
		return fmt.Errorf("sample of today: %w", err)
	}
	s.at(now)
	return s.finish(now)
}

func (s *sampler) world() error {
	a, ws := s.a, s.ws
	s.at(time.Now().Unix() - (seedDays+2)*86400)
	now := platform.Now()
	if _, err := a.DB.Insert("company", Row{"workspace_id": ws, "attempts": 3, "phone": "09600 000 000", "address": "12 Sample Road, Mirpur 10, Dhaka"}); err != nil {
		return err
	}
	if err := a.DB.Do(func(t *tx) error { return firstRules(t, ws) }); err != nil {
		return err
	}
	for _, h := range [][3]string{{"Mirpur hub", "MIR", "12 Sample Road, Mirpur 10, Dhaka"}, {"Banani hub", "BAN", "House 5, Example Lane, Banani, Dhaka"}, {"Chattogram hub", "CTG", "Example Tower, Agrabad, Chattogram"}} {
		id, err := a.DB.Insert("hubs", Row{"workspace_id": ws, "name": h[0], "short": h[1], "address": h[2], "phone": "09600 000 000", "created_at": now})
		if err != nil {
			return err
		}
		r, err := a.Record("hubs", ws, id)
		if err != nil {
			return err
		}
		s.hubs = append(s.hubs, r)
	}
	zone, s.areas = map[string]int64{}, map[string][]string{}
	for _, z := range []struct {
		name, city, kind string
		hub, days        int
	}{{"Mirpur", "Dhaka", "city", 0, 2}, {"Uttara", "Dhaka", "city", 0, 2}, {"Mohammadpur", "Dhaka", "city", 0, 2}, {"Savar", "Dhaka", "suburb", 0, 3}, {"Banani", "Dhaka", "city", 1, 2}, {"Gulshan", "Dhaka", "city", 1, 2}, {"Dhanmondi", "Dhaka", "city", 1, 2}, {"Motijheel", "Dhaka", "city", 1, 2}, {"Keraniganj", "Dhaka", "suburb", 1, 3}, {"Agrabad", "Chattogram", "city", 2, 4}, {"GEC Circle", "Chattogram", "city", 2, 4}, {"Halishahar", "Chattogram", "city", 2, 4}} {
		id, err := a.DB.Insert("zones", Row{"workspace_id": ws, "name": z.name, "city": z.city, "kind": z.kind, "hub_id": s.hubs[z.hub].I("id"), "days": z.days, "created_at": now})
		if err != nil {
			return err
		}
		zone[z.name] = id
		s.areas[z.city] = append(s.areas[z.city], z.name)
	}
	for i, m := range []struct{ name, contact, method, account, label, address, zone string }{
		{"Nokshi Ghor", "Tania Rahman", "bkash", "01700000101", "Showroom", "Shop 14, Example Market, Mirpur 11", "Mirpur"},
		{"Boi Bitan Online", "Hasan Mahmud", "bank", "Sample Bank 0010 2233 445", "Store room", "House 9, Book Lane, Dhanmondi", "Dhanmondi"},
		{"Tulo Baby Care", "Shirin Akhter", "nagad", "01800000102", "Warehouse", "Plot 6, Sector 7, Uttara", "Uttara"},
		{"Rongdhonu Gadgets", "Sajid Khan", "bkash", "01700000103", "Office", "Level 3, Sample Plaza, Gulshan 1", "Gulshan"},
		{"Moshla Mela", "Parvin Khatun", "cash", "", "Kitchen", "House 31, Road 8, Mohammadpur", "Mohammadpur"},
		{"Sagor Leather", "Nayeem Uddin", "bkash", "01900000104", "Workshop", "Lane 4, Port Road, Agrabad", "Agrabad"},
	} {
		id, err := a.DB.Insert("merchants", Row{"workspace_id": ws, "name": m.name, "contact": m.contact, "phone": fmt.Sprintf("0170000%04d", 200+i), "pay_method": m.method, "pay_name": m.name, "pay_account": m.account, "need_code": map[bool]int{true: 1}[i == 3], "created_at": now})
		if err != nil {
			return err
		}
		p, err := a.DB.Insert("pickup_points", Row{"workspace_id": ws, "merchant_id": id, "label": m.label, "address": m.address, "phone": fmt.Sprintf("0170000%04d", 200+i), "zone_id": zone[m.zone]})
		if err != nil {
			return err
		}
		pt, _ := a.DB.One("SELECT p.*,z.hub_id,z.city FROM pickup_points p JOIN zones z ON z.id=p.zone_id WHERE p.id=?", p)
		s.points = append(s.points, pt)
	}
	first := s.points[0].I("merchant_id")
	if _, err := a.DB.Insert("merchant_logins", Row{"workspace_id": ws, "email": "viewer@demo.test", "merchant_id": first}); err != nil {
		return err
	}
	if err := a.DB.Do(func(t *tx) error {
		for _, r := range []Rate{{"city", 1000, 5500, 1000, 1200, 100, 2500}, {"suburb", 1000, 8000, 1000, 1800, 100, 4000}, {"outside", 1000, 10000, 1000, 2200, 100, 5000}} {
			if err := saveRate(t, ws, s.points[2].I("merchant_id"), r); err != nil {
				return err
			}
		}
		return post(t, ws, s.boss.uid, "float", "", "Change for the first days", line{hubAcc(s.hubs[0].I("id")), 500000}, line{"equity", -500000})
	}); err != nil {
		return err
	}
	for i, r := range []struct {
		name, vehicle, zones string
		hub                  int
	}{{"Jewel Mia", "Motorbike", "Mirpur, Uttara", 0}, {"Sohel Rana", "Bicycle", "Mohammadpur, Savar", 0}, {"Ripon Das", "Motorbike", "Banani, Gulshan", 1}, {"Kamrul Hasan", "Bicycle", "Dhanmondi, Motijheel", 1}, {"Babul Akter", "Motorbike", "Agrabad, Halishahar", 2}} {
		id := a.DB.Int("SELECT id FROM users WHERE email='editor@demo.test'")
		if i > 0 {
			var err error
			if id, err = a.CreateUser(r.name, fmt.Sprintf("rider%d@demo.test", i+1), "demo-pass-2026", "user"); err != nil {
				return err
			}
			if err := a.AddMember(ws, id, "editor"); err != nil {
				return err
			}
		}
		hub := s.hubs[r.hub].I("id")
		if _, err := a.DB.Insert("staff", Row{"workspace_id": ws, "user_id": id, "hub_id": hub, "phone": fmt.Sprintf("0180000%04d", 300+i), "vehicle": r.vehicle, "zones": r.zones}); err != nil {
			return err
		}
		s.riders[hub] = append(s.riders[hub], person{ws: ws, uid: id, role: "editor"})
	}
	return nil
}

var zone map[string]int64

func (s *sampler) codes(q string, args ...any) []string {
	rs, _ := s.db.All("SELECT p.code FROM parcels p WHERE p.workspace_id=? AND "+q+" ORDER BY p.id", append([]any{s.ws}, args...)...)
	out := []string{}
	for _, r := range rs {
		out = append(out, r.S("code"))
	}
	return out
}

// day plays one working day. Minutes count from midnight.
func (s *sampler) day(day string, d int, at func(int) int64) error {
	live := d == 0
	// morning: bags of last night arrive
	s.at(at(7*60 + 40))
	bags, err := s.db.All("SELECT * FROM bags WHERE workspace_id=? AND status='sent' AND (to_hub<>? AND from_hub<>? OR sent_at<?)", s.ws, s.hubs[2]["id"], s.hubs[2]["id"], platform.Now()-20*3600)
	if err != nil {
		return err
	}
	for _, b := range bags {
		hub := s.hubs[slices.IndexFunc(s.hubs, func(h Row) bool { return h.I("id") == b.I("to_hub") })]
		in := s.codes("p.id IN(SELECT parcel_id FROM bag_items WHERE bag_id=? AND got_at=0)", b.I("id"))
		for i, c := range in {
			if d == -4 && i == 1 && b.I("to_hub") == s.hubs[1].I("id") {
				continue // this one is not in the bag
			}
			if _, err := s.scanIn(s.clerk, hub, c); err != nil {
				return err
			}
		}
		if x, _ := s.db.One("SELECT status FROM bags WHERE id=?", b.I("id")); x.S("status") == "sent" {
			if _, err := s.finishBag(s.clerk, b.I("id")); err != nil {
				return err
			}
		}
	}
	// riders leave
	s.at(at(9*60 + 30))
	type trip struct {
		run, hub int64
		who      person
		codes    []string
	}
	trips := []trip{}
	for _, h := range s.hubs {
		ready := s.codes("p.status='at_hub' AND p.hub_id=? AND p.to_hub=p.hub_id AND p.retry_day<=?", h.I("id"), day)
		team := s.riders[h.I("id")]
		if live && len(ready) > 5 {
			ready = ready[:len(ready)-4] // some are still on the shelf
		}
		rs, _ := s.db.All("SELECT p.code,z.name FROM parcels p JOIN zones z ON z.id=p.zone_id WHERE p.workspace_id=? AND p.hub_id=? AND p.status='at_hub' ORDER BY z.name,p.id", s.ws, h.I("id"))
		sorted := []string{}
		for _, r := range rs {
			if slices.Contains(ready, r.S("code")) {
				sorted = append(sorted, r.S("code"))
			}
		}
		for i, w := range team {
			mine := sorted[len(sorted)*i/len(team) : len(sorted)*(i+1)/len(team)]
			if len(mine) == 0 {
				continue
			}
			mine = mine[:min(len(mine), 16)]
			tr := trip{hub: h.I("id"), who: w, codes: mine}
			if err := s.db.Do(func(t *tx) (err error) {
				tr.run, err = addToRun(t, s.clerk, h.I("id"), w.uid, mine)
				return err
			}); err != nil {
				return err
			}
			trips = append(trips, tr)
		}
	}
	// shops book, and riders collect at noon
	for i, pt := range s.points {
		s.at(at(10*60 + i*7))
		n := []int{10, 6, 7, 8, 5, 6}[i] + s.r.IntN(4)
		for range n {
			if err := s.sampleBooking(pt); err != nil {
				return err
			}
		}
	}
	for i, tr := range trips {
		goal := len(tr.codes)
		if live {
			goal = goal * []int{55, 80, 40, 65, 30}[i%5] / 100
		}
		for j, c := range tr.codes[:goal] {
			s.at(at(10*60 + 30 + (j*440)/len(tr.codes) + i))
			if err := s.sampleVisit(tr.who, c, day, live); err != nil {
				return err
			}
		}
	}
	for i, pt := range s.points {
		if live && i != 1 && i != 4 {
			continue // today’s other pickups are still open
		}
		s.at(at(13*60 + i*20))
		team := s.riders[pt.I("hub_id")]
		k, err := s.db.Insert("pickups", Row{"workspace_id": s.ws, "merchant_id": pt["merchant_id"], "point_id": pt["id"], "hub_id": pt["hub_id"], "day": day, "slot": slots[0], "count": 5, "status": "assigned", "rider_id": team[i%len(team)].uid, "created_at": at(9 * 60)})
		if err != nil {
			return err
		}
		booked := s.codes("p.status='booked' AND p.point_id=?", pt.I("id"))
		if _, err := s.collect(team[i%len(team)], k, booked); err != nil {
			return err
		}
		s.at(at(15*60 + 30 + i))
		hub := s.hubs[slices.IndexFunc(s.hubs, func(h Row) bool { return h.I("id") == pt.I("hub_id") })]
		if live && i == 4 {
			booked = booked[:len(booked)/2]
		}
		for _, c := range booked {
			if _, err := s.scanIn(s.clerk, hub, c); err != nil {
				return err
			}
		}
	}
	if live {
		for i, h := range s.hubs {
			s.at(at(12*60 + 40 + i*25))
			if err := s.bookCash(s.clerk, h.I("id"), "expense", "expense:hub", []string{"Fuel for the van", "Packing tape and bags", "Bicycle repair"}[i], -int64(180+i*70)*100); err != nil {
				return err
			}
			s.at(at(14*60 + i*20))
			if err := s.bookCash(s.clerk, h.I("id"), "bank", "bank", fmt.Sprintf("Deposit slip %d", 4180+i), -200000); err != nil {
				return err
			}
		}
		return s.pack(at(16*60), []int{0, 1})
	}
	// evening: parcels come back, cash is counted
	for i, tr := range trips {
		s.at(at(18*60 + 20 + i*9))
		hub := s.hubs[slices.IndexFunc(s.hubs, func(h Row) bool { return h.I("id") == tr.hub })]
		for _, c := range s.codes("p.run_id=? AND p.status IN('attempted','back')", tr.run) {
			if _, err := s.scanIn(s.clerk, hub, c); err != nil {
				return err
			}
		}
		want := s.db.Int("SELECT SUM(collected) FROM run_items WHERE run_id=?", tr.run)
		got, why := want, ""
		switch {
		case d == -9 && i == 1:
			got, why = want-50000, "One 500 taka note is missing, the rider pays it back"
		case d == -5 && i == 2:
			got, why = want+2000, "A customer did not want the change"
		case d == -2 && i == 0:
			got, why = want-20000, "Gave too much change, pays it back on Thursday"
		}
		bills, left := map[string]int64{}, got/100
		for _, n := range notes {
			if q := left / n; q > 0 {
				bills[fmt.Sprint(n)], left = q, left%n
			}
		}
		if _, err := s.closeRun(s.clerk, tr.run, got, want, jsonText(bills), why); err != nil {
			return err
		}
	}
	if d == -7 {
		who := s.db.Int("SELECT rider_id FROM runs WHERE counted<expected ORDER BY id LIMIT 1")
		if err := s.db.Do(func(t *tx) error {
			return post(t, s.ws, s.clerk.uid, "repaid", "", "Shortage paid back", line{hubAcc(s.hubs[0].I("id")), 50000}, line{dueAcc(who), -50000})
		}); err != nil {
			return err
		}
	}
	for i, h := range s.hubs {
		s.at(at(19*60 + 20 + i))
		if err := s.bookCash(s.clerk, h.I("id"), "expense", "expense:hub", s.pick([]string{"Fuel for the van", "Tea and snacks", "Packing tape and bags", "Bicycle repair"}), -int64(120+s.r.IntN(40)*10)*100); err != nil {
			var few oops
			if !errors.As(err, &few) {
				return err
			}
		}
		if have := s.balance(s.ws, hubAcc(h.I("id"))) - 300000; have > 0 {
			if err := s.bookCash(s.clerk, h.I("id"), "bank", "bank", fmt.Sprintf("Deposit slip %d", 4100+(d+seedDays)*3+i), -have/100000*100000); err != nil {
				return err
			}
		}
	}
	if err := s.sampleReturns(at(17 * 60)); err != nil {
		return err
	}
	if err := s.pack(at(20*60), []int{0, 1, 2}); err != nil {
		return err
	}
	if (d+seedDays)%4 == 2 {
		return s.samplePayouts(at(20*60+30), d)
	}
	return nil
}

func (s *sampler) sampleBooking(pt Row) error {
	city := pt.S("city")
	if s.r.IntN(100) < 24 {
		city = map[string]string{"Dhaka": "Chattogram", "Chattogram": "Dhaka"}[city]
	}
	cod := int64(s.r.IntN(46)+5) * 5000
	if s.r.IntN(100) < 12 {
		cod = 0
	}
	b := Booking{Name: s.pick(s.names), Phone: fmt.Sprintf("0170000%04d", 1000+s.r.IntN(8999)), Address: s.pick(s.streets), Zone: s.pick(s.areas[city]), Ref: fmt.Sprintf("ORD-%d", 1000+s.db.Int("SELECT COUNT(*) FROM parcels")), Note: s.pick(s.junk), Grams: int64(s.r.IntN(9)+1) * 250, Cod: cod}
	return s.db.Do(func(t *tx) error {
		_, err := book(t, s.boss.uid, pt, b)
		return err
	})
}

func (s *sampler) sampleVisit(who person, code, day string, live bool) error {
	x, err := s.db.One("SELECT * FROM parcels WHERE code=?", code)
	if err != nil {
		return err
	}
	r, n := Result{Kind: "delivered", Cash: x.I("cod"), Receiver: x.S("name"), Pin: x.S("pin")}, s.r.IntN(100)
	if n%5 == 0 {
		r.Receiver = s.pick([]string{"Brother of the customer", "Guard at the gate", "Office reception"})
	}
	switch {
	case n < 4 && x.I("cod") > 60000:
		r.Kind, r.Cash, r.Reason = "partial", x.I("cod")/200*100, s.pick([]string{"One shirt, wrong size", "One of two books", "The charger, does not fit"})
	case n < 15:
		r.Kind, r.Cash, r.RetryDay = "reschedule", 0, addDays(day, 1+s.r.IntN(2))
		r.Reason = s.pick([]string{"Customer did not answer the phone", "Customer did not answer the phone", "Customer asked for another day", "Address not found", "Customer has no cash today"})
	case n < 23:
		r.Kind, r.Cash = "refused", 0
		r.Reason = s.pick([]string{"Customer changed their mind", "Customer changed their mind", "Wrong or damaged product", "Price is different from the order", "Never ordered"})
	}
	_, err = s.deliver(who, code, r)
	return err
}

// pack fills one bag for each pair of hubs that has something to send.
func (s *sampler) pack(when int64, from []int) error {
	s.at(when)
	for _, i := range from {
		for j := range s.hubs {
			a, b := s.hubs[i].I("id"), s.hubs[j].I("id")
			cs := s.codes("p.hub_id=? AND (p.status='at_hub' AND p.to_hub=? OR p.status='returning' AND p.from_hub=?)", a, b, b)
			if i == j || len(cs) == 0 {
				continue
			}
			id, err := s.db.Insert("bags", Row{"workspace_id": s.ws, "code": newCode(bagPrefix), "from_hub": a, "to_hub": b, "created_by": s.clerk.uid, "created_at": when - 1200})
			if err != nil {
				return err
			}
			for _, c := range cs {
				if _, err := s.scanBag(s.clerk, id, c); err != nil {
					return err
				}
			}
			if when >= dayStart(dayOf(time.Now().Unix())) && i == 1 && j == 0 {
				continue // one bag is still being packed
			}
			carrier := "Company van"
			if i == 2 || j == 2 {
				carrier = "Night bus, counter 4"
			}
			if err := s.sendBag(s.clerk, id, fmt.Sprintf("PL-%05d", 20100+id), carrier); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *sampler) sampleReturns(when int64) error {
	s.at(when)
	for i, pt := range s.points {
		cs := s.codes("p.status='returning' AND p.merchant_id=? AND p.hub_id=? AND p.from_hub=p.hub_id", pt.I("merchant_id"), pt.I("hub_id"))
		if len(cs) < 3 {
			continue
		}
		if _, _, err := s.giveBack(s.clerk, pt.I("hub_id"), pt.I("merchant_id"), []string{"Tania Rahman", "Hasan Mahmud", "Shirin Akhter", "Sajid Khan", "Parvin Khatun", "Nayeem Uddin"}[i], cs); err != nil {
			return err
		}
	}
	return nil
}

func (s *sampler) samplePayouts(when int64, d int) error {
	s.at(when)
	for i, pt := range s.points {
		id, err := s.draftPayout(s.clerk, pt.I("merchant_id"))
		var few oops
		if errors.As(err, &few) {
			continue
		} else if err != nil {
			return err
		}
		if d >= -4 && i > 3 {
			continue // waits for the owner
		}
		if _, err := s.db.Run("UPDATE payouts SET status='approved',approved_by=?,approved_at=? WHERE id=?", s.boss.uid, platform.Now(), id); err != nil {
			return err
		}
		if d >= -4 && i == 3 {
			continue // approved, not yet paid
		}
		if err := s.payPayout(s.boss, id, "bank", fmt.Sprintf("TRX%07d", 5310200+id*937)); err != nil {
			return err
		}
	}
	return nil
}

// finish adds what waits for somebody right now.
func (s *sampler) finish(now int64) error {
	for i, k := range []struct{ point, rider int }{{0, 0}, {2, -1}, {3, -1}} {
		pt := s.points[k.point]
		r := Row{"workspace_id": s.ws, "merchant_id": pt["merchant_id"], "point_id": pt["id"], "hub_id": pt["hub_id"], "day": today(), "slot": slots[1+i%2], "count": 6 + i*3, "note": []string{"", "Ring the bell at the back", ""}[i], "created_at": now - 5000}
		if k.rider >= 0 {
			r["status"], r["rider_id"] = "assigned", s.riders[pt.I("hub_id")][k.rider].uid
		}
		if _, err := s.db.Insert("pickups", r); err != nil {
			return err
		}
	}
	m := s.points[0].I("merchant_id")
	if _, err := s.db.Run("UPDATE merchants SET hook_url='https://nokshi-ghor.example/webhooks/parcels',hook_secret=? WHERE id=?", s.a.Seal("whsec_sample"), m); err != nil {
		return err
	}
	rs, err := s.db.All("SELECT p.*,t.status AS was,t.note AS said,t.created_at AS at FROM timeline t JOIN parcels p ON p.id=t.parcel_id WHERE p.merchant_id=? ORDER BY t.id DESC LIMIT 14", m)
	if err != nil {
		return err
	}
	slices.Reverse(rs)
	for i, r := range rs {
		st, answer, tries := "sent", "HTTP 200 OK", 1
		if i == 6 {
			st, answer, tries = "failed", "HTTP 503 Service Unavailable", 6
		} else if i == 9 {
			tries = 2
		}
		if _, err := s.db.Insert("hook_log", Row{"workspace_id": s.ws, "merchant_id": m, "event": "parcel." + r.S("was"), "code": r.S("code"), "body": jsonText(Row{"event": "parcel." + r.S("was"), "parcel": Row{"tracking_code": r["code"], "status": r["was"]}}), "status": st, "tries": tries, "next_at": r["at"], "answer": answer, "created_at": r["at"], "sent_at": r["at"]}); err != nil {
			return err
		}
	}
	s.a.Meter(s.ws, "parcels", s.db.Int("SELECT COUNT(*) FROM parcels WHERE workspace_id=? AND created_at>?", s.ws, now-20*86400))
	if _, err := s.db.Run("DELETE FROM notifications WHERE id NOT IN(SELECT id FROM notifications ORDER BY id DESC LIMIT 14)"); err != nil {
		return err
	}
	_, err = s.db.Run("UPDATE notifications SET read_at=? WHERE id NOT IN(SELECT id FROM notifications ORDER BY id DESC LIMIT 4)", now)
	return err
}
