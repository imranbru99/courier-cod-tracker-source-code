package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/imranbru99/courier-cod-tracker-source-code/internal/platform"
)

// waits are the pauses between the tries of a webhook.
var waits = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 12 * time.Hour}

// queueHook stores an event in the same transaction as the change it reports, so none is lost or invented.
func queueHook(t *tx, p Row, event, note string) error {
	m, err := t.One("SELECT hook_url FROM merchants WHERE id=?", p.I("merchant_id"))
	if err != nil || m.S("hook_url") == "" {
		return err
	}
	now := platform.Now()
	body := map[string]any{"event": event, "at": time.Unix(now, 0).In(platform.Zone).Format(time.RFC3339)}
	if event == "payout.paid" {
		body["payout"] = map[string]any{"number": p.S("code"), "amount": json.Number(platform.Amount(p["cod"])), "reference": note}
	} else {
		body["parcel"] = map[string]any{"tracking_code": p.S("code"), "order_number": p.S("ref"), "status": p.S("status"), "note": note, "attempts": p.I("attempts"), "cod": json.Number(platform.Amount(p["cod"])), "collected": json.Number(platform.Amount(p["collected"]))}
	}
	_, err = t.Insert("hook_log", Row{"workspace_id": p.I("workspace_id"), "merchant_id": p.I("merchant_id"), "event": event, "code": p.S("code"), "body": jsonText(body), "next_at": now, "created_at": now})
	return err
}

// sign returns the signature header of a webhook body.
func sign(secret, body string, at int64) string {
	h := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(h, "%d.%s", at, body)
	return fmt.Sprintf("t=%d,v1=%s", at, hex.EncodeToString(h.Sum(nil)))
}

func privateAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	return !ip.IsGlobalUnicast() || ip.IsPrivate() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip) || netip.MustParsePrefix("64:ff9b::/96").Contains(ip)
}

// hookClient refuses private addresses at the moment of connecting, so a changed DNS record cannot reach them either.
func (s *service) hookClient() *http.Client {
	d := &net.Dialer{Timeout: 5 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return err
		}
		if !s.a.Cfg.AllowPrivateNet && privateAddr(ap.Addr()) {
			return errors.New("private addresses are not allowed")
		}
		return nil
	}}
	return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DialContext: d.DialContext, DisableKeepAlives: true, TLSHandshakeTimeout: 5 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// sendHooks delivers what is due.
func (s *service) sendHooks(x context.Context) {
	rs, err := s.db.All("UPDATE hook_log SET status='sending',tries=tries+1 WHERE id IN(SELECT id FROM hook_log WHERE status='pending' AND next_at<=? ORDER BY next_at,id LIMIT 12) RETURNING *", platform.Now())
	if err != nil || len(rs) == 0 {
		return
	}
	cl := s.hookClient()
	var wg sync.WaitGroup
	for _, r := range rs {
		wg.Go(func() { s.sendHook(x, cl, r) })
	}
	wg.Wait()
}

func (s *service) sendHook(x context.Context, cl *http.Client, r Row) {
	m, _ := s.db.One("SELECT hook_url,hook_secret FROM merchants WHERE id=?", r.I("merchant_id"))
	answer, ok := "The webhook address was removed.", false
	if m.S("hook_url") != "" {
		answer, ok = s.call(x, cl, m.S("hook_url"), s.a.Open(m.S("hook_secret")), r)
	}
	now, n := platform.Now(), int(r.I("tries"))
	set, args := "status='sent',sent_at=?", []any{now}
	switch {
	case ok:
	case n > len(waits) || m.S("hook_url") == "":
		set, args = "status='failed',sent_at=?", []any{now}
	default:
		set, args = "status='pending',next_at=?", []any{now + int64(waits[n-1].Seconds())}
	}
	_, _ = s.db.Run("UPDATE hook_log SET "+set+",answer=? WHERE id=?", append(args, platform.Trunc(200, answer), r.I("id"))...)
}

func (s *service) call(x context.Context, cl *http.Client, to, secret string, r Row) (string, bool) {
	rq, err := http.NewRequestWithContext(x, "POST", to, strings.NewReader(r.S("body")))
	if err != nil {
		return err.Error(), false
	}
	rq.Header.Set("Content-Type", "application/json")
	rq.Header.Set("User-Agent", "Dakkhata-Webhook/1")
	rq.Header.Set("X-Dakkhata-Event", r.S("event"))
	rq.Header.Set("X-Dakkhata-Delivery", r.S("id"))
	rq.Header.Set("X-Dakkhata-Signature", sign(secret, r.S("body"), platform.Now()))
	rs, err := cl.Do(rq)
	if err != nil {
		if ue := (*url.Error)(nil); errors.As(err, &ue) {
			err = ue.Err
		}
		return err.Error(), false
	}
	defer rs.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(rs.Body, 1<<16))
	return "HTTP " + rs.Status, rs.StatusCode >= 200 && rs.StatusCode < 300
}

func (s *service) hookRoutes() {
	page := func(c *ctx, p person, secret string) error {
		m, err := s.a.Record("merchants", p.ws, p.merchant)
		if err != nil {
			return err
		}
		rs, err := s.db.All("SELECT * FROM hook_log WHERE merchant_id=? ORDER BY id DESC LIMIT 60", p.merchant)
		if err != nil {
			return err
		}
		return c.Render("hooks", Row{"Title": "Webhook", "M": m, "Rows": rs, "Secret": secret})
	}
	s.page("GET /app/webhook", "s", func(c *ctx, p person) error { return page(c, p, "") })
	s.page("POST /app/webhook", "s", func(c *ctx, p person) error {
		m, err := s.a.Record("merchants", p.ws, p.merchant)
		if err != nil {
			return err
		}
		switch c.F("do") {
		case "save", "renew":
			to := c.F("url")
			if c.F("do") == "renew" {
				to = m.S("hook_url")
			}
			u, err := url.Parse(to)
			if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || len(to) > 500 {
				return oops("Enter a full address, such as https://shop.example/webhooks/parcels.")
			}
			secret := ""
			if m.S("hook_secret") == "" || c.F("do") == "renew" || to != m.S("hook_url") {
				secret = "whsec_" + platform.Token(24)
				if _, err := s.db.Run("UPDATE merchants SET hook_secret=? WHERE id=?", s.a.Seal(secret), p.merchant); err != nil {
					return err
				}
			}
			if _, err := s.db.Run("UPDATE merchants SET hook_url=? WHERE id=?", to, p.merchant); err != nil {
				return err
			}
			c.Audit("webhook.save", to)
			return page(c, p, secret)
		case "off":
			if _, err := s.db.Run("UPDATE merchants SET hook_url='',hook_secret='' WHERE id=?", p.merchant); err != nil {
				return err
			}
			return c.Go("/app/webhook", "The webhook is switched off.")
		case "again":
			n, err := s.db.Changed("UPDATE hook_log SET status='pending',tries=0,next_at=? WHERE id=? AND merchant_id=? AND status IN('failed','sent')", platform.Now(), c.F("id"), p.merchant)
			if err != nil {
				return err
			}
			if n == 0 {
				return oops("This delivery is already waiting.")
			}
			return c.Go("/app/webhook", "It will be sent again in a moment.")
		case "test":
			if m.S("hook_url") == "" {
				return oops("Save an address first.")
			}
			if err := s.db.Do(func(t *tx) error {
				return queueHook(t, Row{"workspace_id": p.ws, "merchant_id": p.merchant, "code": "DK0000000000", "ref": "TEST", "status": "booked"}, "test", "This is a test")
			}); err != nil {
				return err
			}
			return c.Go("/app/webhook", "A test event is on its way.")
		}
		return oops("Unknown action.")
	})
}
