package app

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/imranbru99/courier-cod-tracker-source-code/internal/platform"
)

const maxImport = 1000

var importHeads = map[string]string{"name": "name", "customer": "name", "recipient": "name", "phone": "phone", "mobile": "phone", "address": "address", "area": "zone", "zone": "zone", "weight": "weight", "weight_kg": "weight", "cod": "cod", "amount": "cod", "ref": "ref", "order": "ref", "order_number": "ref", "note": "note", "instructions": "note"}

// ImportRow is one line of an uploaded file with its price or its error.
type ImportRow struct {
	Line    int
	In      map[string]string
	Error   string
	Quote   Quote `json:"-"`
	booking Booking
}

// readImport checks every line of a file. It writes nothing.
func readImport(q reader, point Row, body string) ([]ImportRow, error) {
	body = strings.TrimPrefix(body, "\ufeff")
	first, _, _ := strings.Cut(body, "\n")
	r := csv.NewReader(strings.NewReader(body))
	if strings.Count(first, "\t") > strings.Count(first, ",") {
		r.Comma = '\t' // copied from a spreadsheet
	} else if strings.Count(first, ";") > strings.Count(first, ",") {
		r.Comma = ';'
	}
	r.FieldsPerRecord, r.TrimLeadingSpace, r.LazyQuotes = -1, true, true
	head, err := r.Read()
	if err != nil {
		return nil, oops("The file is empty.")
	}
	cols, seen := make([]string, len(head)), map[string]bool{}
	for i, h := range head {
		k := importHeads[strings.ReplaceAll(strings.ToLower(strings.TrimSpace(h)), " ", "_")]
		if k != "" && seen[k] {
			return nil, oops("The column “" + h + "” appears twice.")
		}
		cols[i], seen[k] = k, true
	}
	for _, k := range []string{"name", "phone", "address", "zone", "weight", "cod"} {
		if !seen[k] {
			return nil, oops("The first line needs these columns: name, phone, address, area, weight, cod. “" + map[string]string{"zone": "area"}[k] + strings.TrimPrefix(k, "zone") + "” is missing.")
		}
	}
	out, refs := []ImportRow{}, map[string]int{}
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		at, _ := r.FieldPos(0)
		row := ImportRow{Line: at, In: map[string]string{}}
		if err != nil {
			row.Error = "This line is not valid CSV."
			if pe := (*csv.ParseError)(nil); errors.As(err, &pe) {
				row.Line = pe.Line
			}
			out = append(out, row)
			if len(out) > maxImport {
				break
			}
			continue
		}
		if strings.TrimSpace(strings.Join(rec, "")) == "" {
			continue
		}
		for i, v := range rec {
			if i < len(cols) && cols[i] != "" {
				row.In[cols[i]] = strings.TrimSpace(v)
			}
		}
		b, err := bookingOf(func(k string) string { return row.In[k] })
		if err == nil {
			row.Quote, err = b.check(q, point)
		}
		if ref := b.Ref; err == nil && ref != "" {
			if refs[ref] > 0 {
				err = oops(fmt.Sprintf("Order %s is already in line %d.", ref, refs[ref]))
			} else {
				refs[ref] = row.Line
			}
		}
		if err != nil {
			if ue := oops(""); !errors.As(err, &ue) {
				return nil, err
			}
			row.Error = err.Error()
		}
		row.booking = b
		if out = append(out, row); len(out) > maxImport {
			break
		}
	}
	if len(out) > maxImport {
		return nil, oops(fmt.Sprintf("A file may have up to %d parcels. Split it.", maxImport))
	}
	if len(out) == 0 {
		return nil, oops("The file has a first line but no parcels.")
	}
	return out, nil
}

func (s *service) importRoutes() {
	show := func(c *ctx, p person, im Row) error {
		pts, err := s.points(p)
		if err != nil {
			return err
		}
		d := Row{"Title": "Import parcels", "Points": pts, "Point": c.F("point")}
		if im != nil {
			pt, err := s.point(p, im.I("point_id"))
			if err != nil {
				return err
			}
			rows, err := readImport(s.db, pt, im.S("body"))
			if err != nil {
				return err
			}
			good, cod, fee := 0, int64(0), int64(0)
			for _, r := range rows {
				if r.Error == "" {
					good++
					cod += r.Quote.Cod
					fee += r.Quote.Fee + r.Quote.CodFee
				}
			}
			d["Import"], d["Rows"], d["Good"], d["Bad"], d["Cod"], d["Fee"], d["From"] = im, rows, good, len(rows)-good, cod, fee, pt
		}
		return c.Render("import", d)
	}
	s.page("GET /app/import", "oms", func(c *ctx, p person) error { return show(c, p, nil) })
	s.page("GET /app/import/sample.csv", "oms", func(c *ctx, p person) error {
		z, _ := s.db.All("SELECT name FROM zones WHERE workspace_id=? ORDER BY id LIMIT 2", p.ws)
		a := []string{"City centre", "City centre"}
		for i, r := range z {
			a[i] = r.S("name")
		}
		return sendCSV(c, "sample", [][]string{{"name", "phone", "address", "area", "weight", "cod", "ref", "note"}, {"Sample Customer", "01700000001", "House 12, Road 3", a[0], "0.5", "1250", "ORD-1001", "Call before you come"}, {"Second Customer", "01800000002", "Flat 4B, Lake View", a[1], "1.2", "0", "ORD-1002", "Already paid"}})
	})
	s.page("POST /app/import", "oms", func(c *ctx, p person) error {
		pt, err := s.point(p, Row{"n": c.F("point")}.I("n"))
		if err != nil {
			return err
		}
		body := c.R.FormValue("text")
		if f, _, err := c.R.FormFile("file"); err == nil {
			b, err := io.ReadAll(io.LimitReader(f, 2<<20))
			_ = f.Close()
			if err != nil {
				return err
			}
			if len(b) > 0 {
				body = string(b)
			}
		}
		body = strings.ToValidUTF8(body, "")
		if strings.TrimSpace(body) == "" {
			return oops("Choose a CSV file or paste rows.")
		}
		if len(body) >= 2<<20 {
			return oops("The file is larger than 2 MB. Split it.")
		}
		if _, err := readImport(s.db, pt, body); err != nil {
			return err
		}
		id, err := s.db.Insert("imports", Row{"workspace_id": p.ws, "merchant_id": pt.I("merchant_id"), "point_id": pt.I("id"), "user_id": p.uid, "body": body, "created_at": platform.Now()})
		if err != nil {
			return err
		}
		return c.Go(fmt.Sprintf("/app/import/%d", id), "")
	})
	load := func(c *ctx, p person) (Row, error) {
		im, err := s.db.One("SELECT * FROM imports WHERE id=? AND workspace_id=? AND user_id=?", c.ID("id"), p.ws, p.uid)
		if err == nil && im == nil {
			err = platform.ErrNotFound
		}
		return im, err
	}
	s.page("GET /app/import/{id}", "oms", func(c *ctx, p person) error {
		im, err := load(c, p)
		if err != nil {
			return err
		}
		if im.S("status") == "done" {
			return c.Go("/app/parcels", "")
		}
		return show(c, p, im)
	})
	s.page("POST /app/import/{id}", "oms", func(c *ctx, p person) error {
		im, err := load(c, p)
		if err != nil {
			return err
		}
		pt, err := s.point(p, im.I("point_id"))
		if err != nil {
			return err
		}
		n, err := s.runImport(p, im, pt)
		if err != nil {
			return err
		}
		c.Audit("parcels.import", fmt.Sprintf("%s for %s", count(n), pt.S("merchant")))
		return c.Go("/app/parcels?status=booked", fmt.Sprintf("%s booked. Tick them to print labels.", count(n)))
	})
}

// runImport books the good lines of a file, all of them or none, and only once.
func (s *service) runImport(p person, im, pt Row) (int, error) {
	rows, err := readImport(s.db, pt, im.S("body"))
	if err != nil {
		return 0, err
	}
	good := []Booking{}
	for _, r := range rows {
		if r.Error == "" {
			good = append(good, r.booking)
		}
	}
	if len(good) == 0 {
		return 0, oops("No line can be booked. Correct the file first.")
	}
	n, err := s.db.Changed("UPDATE imports SET status='running' WHERE id=? AND status='preview'", im.I("id"))
	if err != nil {
		return 0, err
	}
	if n == 0 {
		return 0, oops("This file is already booked.")
	}
	if err = s.a.Spend(p.ws, "parcels", int64(len(good))); err == nil {
		err = s.db.Do(func(t *tx) error {
			for _, b := range good {
				if _, err := book(t, p.uid, pt, b); err != nil {
					return err
				}
			}
			_, err := t.Exec("UPDATE imports SET status='done',body='' WHERE id=?", im.I("id"))
			return err
		})
	}
	if err != nil {
		_, _ = s.db.Run("UPDATE imports SET status='preview' WHERE id=? AND status='running'", im.I("id"))
		return 0, err
	}
	s.changed(p.ws, pt.I("merchant_id"), 0)
	return len(good), nil
}

func jsonText(v any) string { b, _ := json.Marshal(v); return string(b) }
