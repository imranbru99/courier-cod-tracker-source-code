package app

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/imranbru99/courier-cod-tracker-source-code/internal/platform"
)

// Result is what a rider reports for one parcel.
type Result struct {
	Kind, Pin, Reason, Receiver, RetryDay, Photo, Key string
	Cash                                              int64
}

const maxPinTries = 5

// deliver records the result of a visit. Repeating the same report changes nothing.
func (s *service) deliver(p person, raw string, r Result) (string, error) {
	code, err := readCode(raw, parcelPrefix)
	if err != nil {
		return "", err
	}
	limit := s.company(p.ws).I("attempts")
	var x Row
	var refused error // a wrong delivery code is counted, so that part is kept
	said, done := "", map[string]string{"delivered": "delivered", "partial": "partial", "reschedule": "attempted", "refused": "back"}[r.Kind]
	if done == "" {
		return "", oops("Choose a result.")
	}
	err = s.db.Do(func(t *tx) (err error) {
		if x, err = parcelTx(t, p.ws, code); err != nil {
			return err
		}
		if p.role == "editor" && x.I("rider_id") != p.uid {
			return oops("This parcel is not on your run sheet.")
		}
		if x.S("status") != "out" && r.Key != "" {
			// a second tap: the first one was already saved
			if n, err := t.Int("SELECT COUNT(*) FROM once WHERE workspace_id=? AND key=?", p.ws, "visit:"+r.Key); err != nil || n > 0 {
				said = "Saved."
				return err
			}
		}
		if x.S("status") != "out" && (x.S("status") == done || x.S("status") == "back" && r.Kind == "reschedule") {
			said = "This result was already saved."
			return nil
		}
		run, err := t.One("SELECT * FROM runs WHERE id=?", x.I("run_id"))
		if err != nil {
			return err
		}
		if x.S("status") != "out" || run.S("status") != "open" {
			return oops("This parcel is not out for delivery: " + stateOf(x.S("status")).Name + ".")
		}
		if p.staff() {
			if err := p.at(run.I("hub_id")); err != nil {
				return err
			}
		}
		shop, err := t.One("SELECT need_code FROM merchants WHERE id=?", x.I("merchant_id"))
		if err != nil {
			return err
		}
		good := done == "delivered" || done == "partial"
		if good && shop.B("need_code") {
			if x.I("pin_tries") >= maxPinTries {
				return oops("Too many wrong delivery codes. Call your hub.")
			}
			if bangla.Replace(r.Pin) != x.S("pin") {
				left := maxPinTries - 1 - x.I("pin_tries")
				refused = oops(fmt.Sprintf("The delivery code is wrong. %d tries left.", left))
				_, err := t.Exec("UPDATE parcels SET pin_tries=pin_tries+1 WHERE id=?", x.I("id"))
				return err
			}
		}
		_, err = once(t, p.ws, map[bool]string{true: "visit:" + r.Key}[r.Key != ""], func() (string, error) {
			said, err = s.visit(t, p, x, r, limit)
			return said, err
		})
		return err
	})
	if err == nil {
		err = refused
	}
	if err != nil {
		return "", err
	}
	if r.Photo != "" && x.S("photo") != r.Photo {
		s.dropPhoto(r.Photo) // the second copy of a double tap
	}
	s.changed(p.ws, x.I("merchant_id"), x.I("rider_id"))
	return said, nil
}

func (s *service) visit(t *tx, p person, x Row, r Result, limit int64) (string, error) {
	now, note, set := platform.Now(), r.Reason, Row{}
	to, said := "", ""
	switch r.Kind {
	case "delivered", "partial":
		if r.Receiver == "" {
			return "", oops("Write down who received the parcel.")
		}
		to = r.Kind
		if to == "delivered" && r.Cash != x.I("cod") {
			return "", oops(fmt.Sprintf("Collect %s. If the customer keeps only a part, choose “Delivered in part”.", platform.Money(x["cod"])))
		}
		if to == "partial" && (r.Cash < 0 || r.Cash >= x.I("cod")) {
			return "", oops(fmt.Sprintf("For a partial delivery the cash must be below %s.", platform.Money(x["cod"])))
		}
		if to == "partial" && note == "" {
			return "", oops("Write down what comes back.")
		}
		set = Row{"collected": r.Cash, "receiver": r.Receiver, "photo": r.Photo, "done_at": now, "attempts": x.I("attempts") + 1}
		note, said = "Received by "+r.Receiver, "Delivered. "+platform.Money(r.Cash)+" collected."
		if to == "partial" {
			note += ". Comes back: " + r.Reason
		}
	default:
		ok, err := t.Int("SELECT COUNT(*) FROM reasons WHERE workspace_id=? AND name=? AND kind=?", p.ws, r.Reason, r.Kind)
		if err != nil {
			return "", err
		}
		if ok == 0 {
			return "", oops("Choose a reason.")
		}
		n := x.I("attempts") + 1
		set = Row{"attempts": n, "reason": r.Reason, "photo": r.Photo}
		to, said = "back", "Saved. Bring the parcel back to the hub."
		if r.Kind == "reschedule" && n < limit {
			day := r.RetryDay
			if day == "" {
				day = addDays(today(), 1)
			}
			if _, err := time.Parse("2006-01-02", day); err != nil || day <= today() || day > addDays(today(), 14) {
				return "", oops("Choose a new day within the next two weeks.")
			}
			to, set["retry_day"] = "attempted", day
			said = "Saved. We try again on " + day + "."
		} else if r.Kind == "reschedule" {
			note = fmt.Sprintf("%s. Attempt %d of %d, so it goes back to the shop", r.Reason, n, limit)
			said = fmt.Sprintf("Saved. That was attempt %d of %d, the parcel goes back to the shop.", n, limit)
		}
	}
	if err := move(t, x, to, p.uid, 0, note, set); err != nil {
		return "", err
	}
	if _, err := t.Exec("UPDATE run_items SET result=?,collected=?,reason=?,at=? WHERE run_id=? AND parcel_id=?", to, r.Cash, r.Reason, now, x.I("run_id"), x.I("id")); err != nil {
		return "", err
	}
	if to != "delivered" && to != "partial" {
		return said, nil
	}
	if err := charge(t, x, p.uid, to, r.Cash); err != nil {
		return "", err
	}
	if to == "partial" { // the goods that come back travel as a parcel of their own, without any charge
		c := Row{"code": newCode(parcelPrefix), "note": r.Reason, "status": "back", "reason": "Part of " + x.S("code"), "parent_id": x.I("id"), "created_at": now, "updated_at": now, "created_by": p.uid, "cod": 0, "fee": 0, "cod_bp": 0, "return_fee": 0, "pin": newPin()}
		for _, k := range []string{"workspace_id", "merchant_id", "ref", "point_id", "name", "phone", "address", "zone_id", "from_hub", "to_hub", "band", "grams", "rider_id", "run_id", "promised"} {
			c[k] = x[k]
		}
		id, err := t.Insert("parcels", c)
		if err != nil {
			return "", err
		}
		c["id"] = id
		if _, err := t.Insert("timeline", Row{"workspace_id": x["workspace_id"], "parcel_id": id, "status": "back", "note": "Part of " + spaced(x.S("code")) + ": " + r.Reason, "user_id": p.uid, "created_at": now}); err != nil {
			return "", err
		}
		if err := queueHook(t, c, "parcel.back", r.Reason); err != nil {
			return "", err
		}
		said += " Write " + spaced(c.S("code")) + " on the goods that come back."
	}
	return said, nil
}

// undo takes back a wrong result while the run sheet is still open.
func (s *service) undo(p person, code string) error {
	return s.db.Do(func(t *tx) error {
		x, err := parcelTx(t, p.ws, code)
		if err != nil {
			return err
		}
		run, err := t.One("SELECT * FROM runs WHERE id=?", x.I("run_id"))
		if err != nil {
			return err
		}
		if run.S("status") != "open" || x.I("parent_id") > 0 {
			return oops("The run sheet of this parcel is closed, so the result stays.")
		}
		if err := p.at(run.I("hub_id")); err != nil {
			return err
		}
		if st := x.S("status"); st == "delivered" || st == "partial" {
			if err := uncharge(t, x, p.uid); err != nil {
				return err
			}
			part, err := t.One("SELECT * FROM parcels WHERE parent_id=?", x.I("id"))
			if err != nil {
				return err
			}
			if part != nil {
				if part.S("status") != "back" {
					return oops("The goods that came back are already at the hub. The result stays.")
				}
				if _, err := t.Exec("DELETE FROM parcels WHERE id=?", part.I("id")); err != nil {
					return err
				}
			}
		}
		if _, err := t.Exec("UPDATE run_items SET result='',collected=0,reason='',at=0 WHERE run_id=? AND parcel_id=?", run.I("id"), x.I("id")); err != nil {
			return err
		}
		return move(t, x, "out", p.uid, 0, "The last result was entered by mistake", Row{"collected": 0, "done_at": 0, "receiver": "", "reason": "", "retry_day": "", "attempts": max(0, x.I("attempts")-1)})
	})
}

func (s *service) riderHome(c *ctx, p person) (string, Row, error) {
	run, err := s.db.One(runSelect+"WHERE r.workspace_id=? AND r.rider_id=? AND r.status='open'", p.ws, p.uid)
	if err != nil {
		return "", nil, err
	}
	xs := []Row{}
	if run != nil {
		if xs, err = s.db.All("SELECT p.code,p.name,p.address,p.phone,p.status,p.note,p.cod,p.attempts,i.result,i.collected,i.at,z.name AS zone,m.name AS merchant FROM run_items i JOIN parcels p ON p.id=i.parcel_id JOIN zones z ON z.id=p.zone_id JOIN merchants m ON m.id=p.merchant_id WHERE i.run_id=? ORDER BY i.result<>'',i.at DESC,z.name,i.seq", run.I("id")); err != nil {
			return "", nil, err
		}
	}
	todo := slices.IndexFunc(xs, func(x Row) bool { return x.S("result") != "" })
	if todo < 0 {
		todo = len(xs)
	}
	pk, err := s.db.All("SELECT k.*,m.name AS merchant,a.address,a.phone,z.name AS zone,(SELECT COUNT(*) FROM parcels x WHERE x.point_id=k.point_id AND x.status='booked') AS waiting FROM pickups k JOIN merchants m ON m.id=k.merchant_id JOIN pickup_points a ON a.id=k.point_id JOIN zones z ON z.id=a.zone_id WHERE k.workspace_id=? AND k.rider_id=? AND k.status='assigned' ORDER BY k.day,k.id", p.ws, p.uid)
	if err != nil {
		return "", nil, err
	}
	old, err := s.db.All(runSelect+"WHERE r.workspace_id=? AND r.rider_id=? AND r.status='closed' ORDER BY r.id DESC LIMIT 5", p.ws, p.uid)
	if err != nil {
		return "", nil, err
	}
	still, _ := s.db.All("SELECT code,status FROM parcels WHERE run_id=? AND status IN('attempted','back')", run.I("id"))
	left := int64(0)
	for _, x := range xs[:todo] {
		left += x.I("cod")
	}
	return "rider", Row{"Title": "My run", "Run": run, "Todo": xs[:todo], "Done": xs[todo:], "Pickups": pk, "Old": old, "Cash": s.balance(p.ws, riderAcc(p.uid)), "Due": s.balance(p.ws, dueAcc(p.uid)), "Still": still, "Left": left}, nil
}

func (s *service) riderRoutes() {
	s.page("GET /app/rider/{code}", "r", func(c *ctx, p person) error {
		code, err := readCode(c.R.PathValue("code"), parcelPrefix)
		if err != nil {
			return platform.ErrNotFound
		}
		// a rider opens only what is on their own open run sheet
		x, err := s.db.One("SELECT p.id,p.code,p.name,p.phone,p.address,p.note,p.cod,p.grams,p.status,p.attempts,p.ref,p.collected,z.name AS zone,z.city,m.name AS merchant,m.phone AS shop_phone,m.need_code,i.result FROM parcels p JOIN runs r ON r.id=p.run_id AND r.status='open' JOIN run_items i ON i.run_id=r.id AND i.parcel_id=p.id JOIN zones z ON z.id=p.zone_id JOIN merchants m ON m.id=p.merchant_id WHERE p.workspace_id=? AND p.code=? AND r.rider_id=?", p.ws, code, p.uid)
		if err != nil {
			return err
		}
		if x == nil {
			return platform.ErrNotFound
		}
		rs, err := s.db.All("SELECT * FROM reasons WHERE workspace_id=? ORDER BY id", p.ws)
		if err != nil {
			return err
		}
		next, _ := s.db.One("SELECT p.code FROM run_items i JOIN parcels p ON p.id=i.parcel_id JOIN runs r ON r.id=i.run_id JOIN zones z ON z.id=p.zone_id WHERE r.rider_id=? AND r.status='open' AND i.result='' AND p.id<>? ORDER BY z.name,i.seq LIMIT 1", p.uid, x.I("id"))
		return c.Render("stop", Row{"Title": spaced(code), "P": x, "Reasons": rs, "Key": platform.Token(12), "Limit": s.company(p.ws).I("attempts"), "Next": next.S("code"), "Tomorrow": addDays(today(), 1), "Last": addDays(today(), 14), "State": stateOf(x.S("status"))})
	})
	s.page("POST /app/rider/{code}", "r", func(c *ctx, p person) error {
		r, err := s.resultOf(c)
		if err != nil {
			return err
		}
		said, err := s.deliver(p, c.R.PathValue("code"), r)
		if err != nil {
			s.dropPhoto(r.Photo)
			return err
		}
		return c.Go("/app", said)
	})
	s.page("POST /app/parcels/{code}/result", "om", func(c *ctx, p person) error { // a manager enters it for a rider who called
		r, err := s.resultOf(c)
		if err != nil {
			return err
		}
		said, err := s.deliver(p, c.R.PathValue("code"), r)
		if err != nil {
			s.dropPhoto(r.Photo)
			return err
		}
		c.Audit("parcel.result", c.R.PathValue("code")+": "+r.Kind)
		return c.Go("/app/parcels/"+c.R.PathValue("code"), said)
	})
	s.page("GET /app/rider/pickup/{id}", "r", func(c *ctx, p person) error {
		k, xs, err := s.pickup(p, c.ID("id"))
		if err != nil {
			return err
		}
		if k.S("status") != "assigned" {
			return c.Go("/app", "This pickup is finished.")
		}
		return c.Render("collect", Row{"Title": "Pickup", "K": k, "Rows": xs})
	})
	s.page("POST /app/rider/pickup/{id}", "r", func(c *ctx, p person) error {
		_ = c.R.ParseForm()
		n, err := s.collect(p, c.ID("id"), c.R.Form["code"])
		if err != nil {
			return err
		}
		return c.Go("/app", fmt.Sprintf("%s picked up. Bring them to the hub.", count(n)))
	})
}

func (s *service) resultOf(c *ctx) (Result, error) {
	r := Result{Kind: c.F("kind"), Pin: c.F("pin"), Reason: platform.Trunc(200, c.F("reason")), Receiver: platform.Trunc(100, c.F("receiver")), RetryDay: c.F("day"), Key: platform.Trunc(60, c.F("key"))}
	var err error
	if r.Kind == "delivered" || r.Kind == "partial" {
		if r.Cash, err = parseTaka(c.F("cash")); err != nil {
			return r, err
		}
	}
	r.Photo, err = s.savePhoto(c)
	return r, err
}

// savePhoto stores a small copy of the picture. Decoding it again removes hidden data such as the place where it was taken.
func (s *service) savePhoto(c *ctx) (string, error) {
	f, _, err := c.R.FormFile("photo")
	if errors.Is(err, http.ErrMissingFile) || errors.Is(err, http.ErrNotMultipart) {
		return "", nil
	}
	if err != nil {
		return "", oops("The photo is too large. Use one below 5 MB.")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 5<<20+1))
	if err != nil || len(b) > 5<<20 {
		return "", oops("The photo is too large. Use one below 5 MB.")
	}
	if len(b) == 0 {
		return "", nil
	}
	bad := oops("The photo could not be read. Use a JPEG or PNG picture.")
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width*cfg.Height > 50_000_000 {
		return "", bad
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return "", bad
	}
	small := shrink(img, 1000)
	dir := filepath.Join(s.a.Cfg.DataDir, "proofs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := platform.Token(16) + ".jpg"
	var out bytes.Buffer
	if err := jpeg.Encode(&out, small, &jpeg.Options{Quality: 78}); err != nil {
		return "", err
	}
	return name, os.WriteFile(filepath.Join(dir, name), out.Bytes(), 0o600)
}

func (s *service) dropPhoto(name string) {
	if name != "" {
		_ = os.Remove(filepath.Join(s.a.Cfg.DataDir, "proofs", name))
	}
}

// shrink scales a picture down by averaging the pixels that fall together.
func shrink(img image.Image, side int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	f := (max(w, h) + side - 1) / side
	if f < 1 {
		f = 1
	}
	nw, nh := max(1, w/f), max(1, h/f)
	out := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := range nh {
		for x := range nw {
			var r, g, bl, n uint32
			for dy := 0; dy < f; dy++ {
				for dx := 0; dx < f; dx++ {
					px, py := b.Min.X+x*f+dx, b.Min.Y+y*f+dy
					if px < b.Max.X && py < b.Max.Y {
						cr, cg, cb, _ := img.At(px, py).RGBA()
						r, g, bl, n = r+cr>>8, g+cg>>8, bl+cb>>8, n+1
					}
				}
			}
			out.SetRGBA(x, y, color.RGBA{uint8(r / n), uint8(g / n), uint8(bl / n), 255})
		}
	}
	return out
}

func (s *service) sendPhoto(c *ctx, r Row) error {
	n := r.S("photo")
	if n == "" || strings.ContainsAny(n, "/\\") {
		return platform.ErrNotFound
	}
	b, err := os.ReadFile(filepath.Join(s.a.Cfg.DataDir, "proofs", n))
	if err != nil {
		return platform.ErrNotFound
	}
	c.W.Header().Set("Content-Type", "image/jpeg")
	c.W.Header().Set("Cache-Control", "private, max-age=600")
	_, err = c.W.Write(b)
	return err
}
