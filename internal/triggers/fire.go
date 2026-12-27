package triggers

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/cron"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-foreman/internal/store"
)

// grace is how late a scheduled run may start and still count as on time.
const grace = 2 * time.Minute

// Tick fires the schedules that are due. Runs missed while Foreman was down
// are skipped, or the latest one is started once, as the schedule says.
func (s *Service) Tick(ctx context.Context, now time.Time) error {
	type due struct {
		t    Trigger
		next int64
	}
	rows, err := s.st.Read().QueryContext(ctx, `SELECT `+columns+`, t.next_at FROM triggers t JOIN tasks k ON k.id = t.task_id
		WHERE t.kind = 'schedule' AND t.enabled = 1 AND t.next_at > 0 AND t.next_at <= ?`, sqlitedb.Millis(now))
	list, err := store.Collect(rows, err, func(r *sql.Rows) (due, error) {
		var d due
		var err error
		d.t, err = s.scan(func(dest ...any) error { return r.Scan(append(dest, &d.next)...) })
		return d, err
	})
	if err != nil {
		return err
	}
	for _, d := range list {
		if err := s.fireSchedule(ctx, d.t, d.next, now); err != nil {
			s.log.Error("triggers: fire a schedule", "trigger", d.t.ID, "error", err)
		}
	}
	return nil
}

func (s *Service) fireSchedule(ctx context.Context, tr Trigger, next int64, now time.Time) error {
	sc, err := schedule(tr.Schedule)
	if err != nil {
		return err
	}
	// Claim this occurrence: of two ticks, only one moves next_at on.
	var claimed bool
	err = s.st.Tx(ctx, "trigger.schedule", func(tx *sqlitedb.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE triggers SET next_at = ? WHERE id = ? AND next_at = ?`, nextAt(KindSchedule, true, tr.Config, now), tr.ID, next)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		claimed = n == 1
		return nil
	})
	if err != nil || !claimed {
		return err
	}
	at := sqlitedb.FromMillis(next)
	var fire []time.Time
	if now.Sub(at) <= grace {
		fire = []time.Time{at}
	} else {
		// Foreman was down when it was due.
		policy := cron.Skip
		if tr.Schedule.Missed == "once" {
			policy = cron.CatchUp(1)
		}
		fire = cron.Missed(policy, at.Add(-time.Millisecond), now, sc)
	}
	for _, t := range fire {
		when := t.UTC().Format(time.RFC3339)
		_, err := s.Fire(ctx, tr, Arrival{
			ExternalID: when,
			Data:       map[string]any{"schedule": map[string]any{"time": when, "late": now.Sub(t) > grace}, "trigger": map[string]any{"name": tr.Name}},
			Info:       map[string]any{"scheduled_for": when},
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// Scheduler fires due schedules until ctx ends.
func (s *Service) Scheduler(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		if err := s.Tick(ctx, time.Now()); err != nil && ctx.Err() == nil {
			s.log.Error("triggers: schedules", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// MaxWebhookBody limits what a webhook call may send.
const MaxWebhookBody = 1 << 20

// Webhook serves POST /hooks/{id}. The caller proves it knows the secret
// with "Authorization: Bearer <secret>" or by signing the body with it
// (X-Foreman-Signature or X-Hub-Signature-256: sha256=<hex HMAC>). The body,
// if any, must be JSON.
func (s *Service) Webhook() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		tr, _, err := s.webhook(ctx, r.PathValue("id"))
		if err != nil {
			// Unknown and wrong kinds look the same.
			_ = apperr.WriteProblem(w, r, apperr.New(apperr.CodeNotFound, "no such webhook"))
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxWebhookBody))
		if err != nil {
			_ = apperr.WriteProblem(w, r, apperr.New(apperr.CodeTooLarge, "the body is larger than 1 MiB"))
			return
		}
		// The trigger and its secret count as they are now that the body is in.
		tr, sealed, err := s.webhook(ctx, tr.ID)
		if err != nil {
			_ = apperr.WriteProblem(w, r, apperr.New(apperr.CodeNotFound, "no such webhook"))
			return
		}
		secret, err := s.open(tr.ID, sealed)
		if err != nil || !authentic(r, body, secret) {
			refuseCall(w, r, errSecretReplaced)
			return
		}
		if !tr.Enabled {
			refuseCall(w, r, errDisabled)
			return
		}
		var payload any
		if len(strings.TrimSpace(string(body))) > 0 {
			if err := json.Unmarshal(body, &payload); err != nil {
				_ = apperr.WriteProblem(w, r, apperr.New(apperr.CodeInvalid, "the body is not JSON"))
				return
			}
		}
		headers := map[string]any{}
		for k, v := range r.Header {
			switch lk := strings.ToLower(k); lk {
			case "authorization", "cookie", "x-foreman-signature", "x-hub-signature-256", "x-hub-signature":
			default:
				headers[lk] = strings.Join(v, ", ")
			}
		}
		query := map[string]any{}
		for k, v := range r.URL.Query() {
			query[k] = strings.Join(v, ",")
		}
		out, err := s.Fire(ctx, tr, Arrival{
			ExternalID: deliveryID(r, tr.Webhook),
			Data:       map[string]any{"payload": payload, "headers": headers, "query": query, "trigger": map[string]any{"name": tr.Name}},
			Payload:    body,
			admit:      admitCall(tr.ID, sealed),
		})
		if errors.Is(err, errGone) || errors.Is(err, errSecretReplaced) || errors.Is(err, errDisabled) {
			refuseCall(w, r, err)
			return
		}
		if err != nil {
			s.log.Error("triggers: webhook", "trigger", tr.ID, "error", err)
			_ = apperr.WriteProblem(w, r, apperr.New(apperr.CodeUnavailable, "Foreman could not take the delivery; try again"))
			return
		}
		status := http.StatusAccepted
		switch out.Status {
		case "duplicate", DeliveryFiltered:
			status = http.StatusOK
		case DeliveryRejected:
			status = http.StatusUnprocessableEntity
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(out)
	})
}

// Why a webhook call is not taken. They are not API errors, so that Fire does
// not keep the call as a rejected delivery.
var (
	errGone           = errors.New("no such webhook")
	errSecretReplaced = errors.New("not the webhook's secret")
	errDisabled       = errors.New("the webhook is disabled")
)

// refuseCall answers a webhook call that is not taken.
func refuseCall(w http.ResponseWriter, r *http.Request, why error) {
	var answer error
	switch {
	case errors.Is(why, errSecretReplaced):
		w.Header().Set("WWW-Authenticate", `Bearer realm="foreman-webhook"`)
		answer = apperr.New(apperr.CodeUnauthenticated, "send the webhook's secret as a bearer token, or sign the body with it")
	case errors.Is(why, errDisabled):
		answer = apperr.New(apperr.CodeConflict, "the webhook is disabled")
	default:
		answer = apperr.New(apperr.CodeNotFound, "no such webhook")
	}
	_ = apperr.WriteProblem(w, r, answer)
}

// admitCall checks, where a call is stored, that the webhook is still enabled
// and has the secret the caller proved to know.
func admitCall(id string, sealed []byte) func(context.Context, *sqlitedb.Tx) error {
	return func(ctx context.Context, tx *sqlitedb.Tx) error {
		var now []byte
		var enabled bool
		err := tx.QueryRowContext(ctx, `SELECT secret, enabled FROM triggers WHERE id = ?`, id).Scan(&now, &enabled)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return errGone
		case err != nil:
			return err
		case !bytes.Equal(now, sealed):
			return errSecretReplaced
		case !enabled:
			return errDisabled
		}
		return nil
	}
}

func (s *Service) webhook(ctx context.Context, id string) (Trigger, []byte, error) {
	var sealed []byte
	tr, err := s.scan(func(dest ...any) error {
		return s.st.Read().QueryRowContext(ctx, `SELECT `+columns+` FROM triggers t JOIN tasks k ON k.id = t.task_id WHERE t.id = ? AND t.kind = 'webhook'`, id).
			Scan(dest...)
	})
	if err != nil {
		return tr, nil, err
	}
	err = s.st.Read().QueryRowContext(ctx, `SELECT secret FROM triggers WHERE id = ?`, tr.ID).Scan(&sealed)
	return tr, sealed, err
}

// authentic checks the bearer secret or the body's HMAC in constant time.
func authentic(r *http.Request, body []byte, secret string) bool {
	if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		return subtle.ConstantTimeCompare([]byte(strings.TrimSpace(token)), []byte(secret)) == 1
	}
	for _, h := range []string{"X-Foreman-Signature", "X-Hub-Signature-256"} {
		sig, ok := strings.CutPrefix(r.Header.Get(h), "sha256=")
		if !ok {
			continue
		}
		got, err := hex.DecodeString(sig)
		if err != nil {
			return false
		}
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(body)
		return hmac.Equal(got, mac.Sum(nil))
	}
	return false
}

// deliveryID is the header that identifies a delivery, if the caller sent one.
func deliveryID(r *http.Request, wh *Webhook) string {
	names := []string{"Idempotency-Key", "X-Request-Id", "X-GitHub-Delivery"}
	if wh != nil && wh.DedupeHeader != "" {
		names = []string{wh.DedupeHeader}
	}
	for _, n := range names {
		if v := strings.TrimSpace(r.Header.Get(n)); v != "" {
			if len(v) > 200 {
				v = v[:200]
			}
			return n + ":" + v
		}
	}
	return ""
}
