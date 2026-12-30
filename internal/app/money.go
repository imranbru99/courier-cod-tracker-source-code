package app

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/imranbru99/courier-cod-tracker-source-code/internal/platform"
)

// Rate is one line of a rate card. Fees are in paisa, the COD fee in hundredths of a percent.
type Rate struct {
	Band                                                     string
	BaseGrams, BaseFee, StepGrams, StepFee, CodBP, ReturnFee int64
}

var bands = []string{"city", "suburb", "outside"}

// bandOf compares the pickup zone with the delivery zone.
func bandOf(from, to Row) string {
	switch {
	case !strings.EqualFold(from.S("city"), to.S("city")):
		return "outside"
	case to.S("kind") == "suburb":
		return "suburb"
	}
	return "city"
}

// Fee is the delivery charge for a weight: the base price, then one step price for every started step.
func (r Rate) Fee(grams int64) int64 {
	if grams <= r.BaseGrams || r.StepGrams <= 0 {
		return r.BaseFee
	}
	return r.BaseFee + (grams-r.BaseGrams+r.StepGrams-1)/r.StepGrams*r.StepFee
}

// codFee is the share of collected cash, rounded half up to the paisa.
func codFee(cash, bp int64) int64 { return (cash*bp + 5000) / 10000 }

func (r Rate) check() error {
	if r.BaseGrams < 1 || r.BaseGrams > 100000 || r.StepGrams < 1 || r.StepGrams > 100000 {
		return oops("Enter the weights in grams, from 1 to 100,000.")
	}
	for _, v := range []int64{r.BaseFee, r.StepFee, r.ReturnFee} {
		if v < 0 || v > 1e8 {
			return oops("Enter fees between 0 and 10,00,000 taka.")
		}
	}
	if r.CodBP < 0 || r.CodBP > 2000 {
		return oops("The COD fee must be between 0 and 20 percent.")
	}
	return nil
}

func saveRate(t *tx, ws, merchant int64, r Rate) error {
	if err := r.check(); err != nil {
		return err
	}
	_, err := t.Exec("INSERT INTO rates(workspace_id,merchant_id,band,base_grams,base_fee,step_grams,step_fee,cod_bp,return_fee) VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT DO UPDATE SET base_grams=excluded.base_grams,base_fee=excluded.base_fee,step_grams=excluded.step_grams,step_fee=excluded.step_fee,cod_bp=excluded.cod_bp,return_fee=excluded.return_fee", ws, merchant, r.Band, r.BaseGrams, r.BaseFee, r.StepGrams, r.StepFee, r.CodBP, r.ReturnFee)
	return err
}

type reader interface {
	One(string, ...any) (Row, error)
	All(string, ...any) ([]Row, error)
}

// rateFor finds the merchant’s own price for a band, or the standard one.
func rateFor(q reader, ws, merchant int64, band string) (Rate, error) {
	r, err := q.One("SELECT * FROM rates WHERE workspace_id=? AND band=? AND merchant_id IN(0,?) ORDER BY merchant_id DESC LIMIT 1", ws, band, merchant)
	if err != nil {
		return Rate{}, err
	}
	if r == nil {
		return Rate{}, oops("There is no price for this route yet. Fill in the standard rate card.")
	}
	return Rate{band, r.I("base_grams"), r.I("base_fee"), r.I("step_grams"), r.I("step_fee"), r.I("cod_bp"), r.I("return_fee")}, nil
}

var bangla = strings.NewReplacer("০", "0", "১", "1", "২", "2", "৩", "3", "৪", "4", "৫", "5", "৬", "6", "৭", "7", "৮", "8", "৯", "9")

// parseTaka reads an amount such as 1,250.50 or ১২৫০ into paisa without going through floating point.
func parseTaka(v string) (int64, error) {
	v = strings.ReplaceAll(bangla.Replace(strings.TrimSpace(v)), ",", "")
	v = strings.TrimSpace(strings.TrimPrefix(v, "৳"))
	if v == "" {
		return 0, nil
	}
	whole, part, _ := strings.Cut(v, ".")
	n, err := strconv.ParseUint(whole, 10, 40)
	if err != nil || n > 1e8 || len(part) > 2 || strings.Trim(part, "0123456789") != "" {
		return 0, oops("Enter an amount in taka, such as 1250 or 1250.50.")
	}
	p, _ := strconv.ParseInt((part + "00")[:2], 10, 64)
	return int64(n)*100 + p, nil
}

// parseGrams reads a weight in kilograms such as 0.5 into grams.
func parseGrams(v string) (int64, error) {
	v = strings.TrimSpace(strings.TrimSuffix(strings.ToLower(bangla.Replace(strings.TrimSpace(v))), "kg"))
	whole, part, _ := strings.Cut(v, ".")
	n, err := strconv.ParseUint("0"+whole, 10, 20)
	if v == "" || err != nil || len(part) > 3 || strings.Trim(part, "0123456789") != "" {
		return 0, oops("Enter the weight in kilograms, such as 0.5 or 2.")
	}
	g, _ := strconv.ParseInt((part + "000")[:3], 10, 64)
	g += int64(n) * 1000
	if g < 1 || g > 100000 {
		return 0, oops("The weight must be above 0 and at most 100 kg.")
	}
	return g, nil
}

func kilos(g int64) string {
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%d.%03d", g/1000, g%1000), "0"), ".")
}

// line is one side of a booking in the ledger. Debits are positive, credits negative.
type line struct {
	account string
	amount  int64
}

func merchantAcc(id int64) string { return fmt.Sprintf("merchant:%d", id) }
func riderAcc(id int64) string    { return fmt.Sprintf("rider:%d", id) }
func dueAcc(id int64) string      { return fmt.Sprintf("due:%d", id) }
func hubAcc(id int64) string      { return fmt.Sprintf("hub:%d", id) }

// post writes one journal entry. It refuses lines that do not add up to zero.
func post(t *tx, ws, uid int64, kind, ref, note string, lines ...line) error {
	sum, some := int64(0), false
	for _, l := range lines {
		sum += l.amount
		some = some || l.amount != 0
	}
	if sum != 0 {
		return fmt.Errorf("ledger entry %s %s is out of balance by %d", kind, ref, sum)
	}
	if !some {
		return nil
	}
	j, err := t.Insert("journal", Row{"workspace_id": ws, "kind": kind, "ref": ref, "note": note, "user_id": uid, "created_at": platform.Now()})
	if err != nil {
		return err
	}
	for _, l := range lines {
		if l.amount == 0 {
			continue
		}
		if _, err := t.Insert("entries", Row{"journal_id": j, "workspace_id": ws, "account": l.account, "amount": l.amount}); err != nil {
			return err
		}
	}
	return nil
}

func balance(t *tx, ws int64, account string) (int64, error) {
	return t.Int("SELECT SUM(amount) FROM entries WHERE workspace_id=? AND account=?", ws, account)
}

func (s *service) balance(ws int64, account string) int64 {
	return s.db.Int("SELECT SUM(amount) FROM entries WHERE workspace_id=? AND account=?", ws, account)
}

// charge books what a finished parcel means for the merchant: the cash collected for them and the fees.
func charge(t *tx, p Row, uid int64, kind string, cash int64) error {
	ws, m := p.I("workspace_id"), p.I("merchant_id")
	it := Row{"workspace_id": ws, "merchant_id": m, "parcel_id": p.I("id"), "kind": kind, "created_at": platform.Now(), "ready": 1}
	var lines []line
	if kind == "returned" {
		it["return_fee"], it["net"] = p.I("return_fee"), -p.I("return_fee")
		lines = []line{{merchantAcc(m), p.I("return_fee")}, {"income:return", -p.I("return_fee")}}
	} else {
		fee, share := p.I("fee"), codFee(cash, p.I("cod_bp"))
		it["cod"], it["fee"], it["cod_fee"], it["net"], it["run_id"], it["ready"] = cash, fee, share, cash-fee-share, p.I("run_id"), 0
		lines = []line{{riderAcc(p.I("rider_id")), cash}, {merchantAcc(m), fee + share - cash}, {"income:delivery", -fee}, {"income:cod", -share}}
	}
	if _, err := t.Insert("items", it); err != nil {
		return err
	}
	return post(t, ws, uid, kind, p.S("code"), "", lines...)
}

// uncharge takes back the charge of a delivery whose result was entered by mistake.
func uncharge(t *tx, p Row, uid int64) error {
	it, err := t.One("SELECT * FROM items WHERE parcel_id=? AND ready=0 AND payout_id=0", p.I("id"))
	if err != nil {
		return err
	}
	if it == nil {
		return oops("The cash of this parcel was already handed over, so the result cannot be changed.")
	}
	if _, err := t.Exec("DELETE FROM items WHERE id=?", it.I("id")); err != nil {
		return err
	}
	cash, fee, share := it.I("cod"), it.I("fee"), it.I("cod_fee")
	return post(t, p.I("workspace_id"), uid, "undo", p.S("code"), "Result entered by mistake", line{riderAcc(p.I("rider_id")), -cash}, line{merchantAcc(p.I("merchant_id")), cash - fee - share}, line{"income:delivery", fee}, line{"income:cod", share})
}
