package app_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/triggers"
)

type outcome struct {
	Status, Run, Reason string
}

func hook(t *testing.T, url string, body string, header map[string]string) (int, outcome) {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	var o outcome
	_ = json.Unmarshal(b, &o)
	return res.StatusCode, o
}

// A webhook starts a run with a mapped input, once per delivery, and only
// for callers who know its secret.
func TestWebhook(t *testing.T) {
	r := newRig(t, nil)
	var created struct {
		Trigger triggers.Trigger
		Secret  string
	}
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/tasks/parse-feed/triggers", map[string]any{
		"name": "new feed", "kind": "webhook", "enabled": true, "input": map[string]any{"url": "{{ payload.feed.url }}"},
	}, &created)
	tr := created.Trigger
	if !strings.HasPrefix(created.Secret, "fwh_") || tr.Path != "/hooks/"+tr.ID || tr.SecretHint != "…"+created.Secret[len(created.Secret)-4:] {
		t.Fatalf("%+v", created)
	}
	var raw map[string]any
	r.admin.Want(http.StatusOK, "GET", "/api/v1/triggers/"+tr.ID, nil, &raw)
	if bytes.Contains(must(json.Marshal(raw)), []byte(created.Secret)) {
		t.Fatal("the secret was shown again")
	}
	url := r.s.URL + tr.Path
	body := `{"feed": {"url": "https://example.com/rss"}}`
	if code, _ := hook(t, url, body, nil); code != http.StatusUnauthorized {
		t.Fatalf("no secret: %d", code)
	}
	if code, _ := hook(t, url, body, map[string]string{"Authorization": "Bearer " + created.Secret + "x"}); code != http.StatusUnauthorized {
		t.Fatalf("a wrong secret: %d", code)
	}
	bearer := map[string]string{"Authorization": "Bearer " + created.Secret, "Idempotency-Key": "k1"}
	code, o := hook(t, url, body, bearer)
	if code != http.StatusAccepted || o.Status != "started" || o.Run != "parse-feed/1" {
		t.Fatalf("%d %+v", code, o)
	}
	var run runs.Detail
	r.admin.Want(http.StatusOK, "GET", "/api/v1/tasks/parse-feed/runs/1", nil, &run)
	if run.Trigger.Kind != "webhook" || run.Trigger.ID != tr.ID || !strings.Contains(string(run.Spec.Input), "https://example.com/rss") {
		t.Fatalf("the run: %+v %s", run.Trigger, run.Spec.Input)
	}
	// The same delivery again starts nothing.
	if code, o := hook(t, url, body, bearer); code != http.StatusOK || o.Status != "duplicate" || o.Run != "parse-feed/1" {
		t.Fatalf("a repeat: %d %+v", code, o)
	}
	// A body over 1 MiB is refused as too large, as a problem.
	big := `{"url":"` + strings.Repeat("x", triggers.MaxWebhookBody) + `"}`
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, url, strings.NewReader(big))
	req.Header.Set("Authorization", bearer["Authorization"])
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusRequestEntityTooLarge || res.Header.Get("Content-Type") != "application/problem+json" {
		t.Fatalf("a large body: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	// A signed delivery whose input does not fit the task is kept, refused.
	bad := `{"other": 1}`
	mac := hmac.New(sha256.New, []byte(created.Secret))
	mac.Write([]byte(bad))
	code, o = hook(t, url, bad, map[string]string{"X-Hub-Signature-256": "sha256=" + hex.EncodeToString(mac.Sum(nil))})
	if code != http.StatusUnprocessableEntity || o.Status != "rejected" || !strings.Contains(o.Reason, "url") {
		t.Fatalf("a bad input: %d %+v", code, o)
	}
	if code, _ := hook(t, url, bad, map[string]string{"X-Hub-Signature-256": "sha256=00"}); code != http.StatusUnauthorized {
		t.Fatalf("a bad signature: %d", code)
	}
	var deliveries struct{ Items []triggers.Delivery }
	r.admin.Want(http.StatusOK, "GET", "/api/v1/triggers/"+tr.ID+"/deliveries", nil, &deliveries)
	if len(deliveries.Items) != 2 || deliveries.Items[0].Status != "rejected" || deliveries.Items[1].RunName != "parse-feed/1" ||
		deliveries.Items[1].ExternalID != "Idempotency-Key:k1" || deliveries.Items[0].Payload != bad {
		t.Fatalf("deliveries: %+v", deliveries.Items)
	}

	// A new secret replaces the old one at once.
	var rotated struct{ Secret string }
	r.admin.Want(http.StatusOK, "POST", "/api/v1/triggers/"+tr.ID+"/rotate-secret", nil, &rotated)
	if code, _ := hook(t, url, body, bearer); code != http.StatusUnauthorized {
		t.Fatalf("the old secret: %d", code)
	}
	if code, o := hook(t, url, body, map[string]string{"Authorization": "Bearer " + rotated.Secret}); code != http.StatusAccepted || o.Run != "parse-feed/2" {
		t.Fatalf("the new secret: %d %+v", code, o)
	}
	// Unknown webhooks and the wrong methods are not there.
	if code, _ := hook(t, r.s.URL+"/hooks/trg_nope", body, nil); code != http.StatusNotFound {
		t.Fatalf("an unknown webhook: %d", code)
	}
}

// A schedule fires when due, once per time, a restart included, and after
// downtime skips or catches up as it says.
func TestSchedule(t *testing.T) {
	r := newRig(t, nil)
	r.admin.Want(http.StatusUnprocessableEntity, "POST", "/api/v1/tasks/parse-feed/triggers", map[string]any{
		"name": "bad", "kind": "schedule", "enabled": true, "schedule": map[string]any{"cron": "61 * * * *"},
	}, nil)
	var preview struct{ Times []time.Time }
	r.admin.Want(http.StatusOK, "POST", "/api/v1/triggers/preview-schedule", map[string]any{"cron": "0 9 * * 1", "timezone": "Europe/Vilnius"}, &preview)
	if len(preview.Times) != 5 || preview.Times[0].In(must(time.LoadLocation("Europe/Vilnius"))).Hour() != 9 {
		t.Fatalf("preview: %v", preview.Times)
	}
	var hourly, daily struct{ Trigger triggers.Trigger }
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/tasks/parse-feed/triggers", map[string]any{
		"name": "hourly", "kind": "schedule", "enabled": true, "schedule": map[string]any{"cron": "@hourly"},
		"input": map[string]any{"url": "https://example.com/{{ schedule.time }}"},
	}, &hourly)
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/tasks/parse-feed/triggers", map[string]any{
		"name": "daily", "kind": "schedule", "enabled": true, "schedule": map[string]any{"cron": "0 3 * * *", "missed": "once"},
		"input": map[string]any{"url": "https://example.com/daily"},
	}, &daily)
	next := hourly.Trigger.Upcoming[0]
	if next.Minute() != 0 || time.Until(next) > time.Hour {
		t.Fatalf("upcoming: %v", hourly.Trigger.Upcoming)
	}
	ctx := t.Context()
	// Due, on time: one run; ticking again starts nothing more.
	for range 2 {
		if err := r.s.Triggers.Tick(ctx, next.Add(10*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	// A restart does not fire it again: what fired is stored.
	r.s.Restart()
	if err := r.s.Triggers.Tick(ctx, next.Add(20*time.Second)); err != nil {
		t.Fatal(err)
	}
	var list struct{ Items []runs.Run }
	r.admin.Want(http.StatusOK, "GET", "/api/v1/runs?task=parse-feed", nil, &list)
	if len(list.Items) != 1 || list.Items[0].Trigger.Kind != "schedule" {
		t.Fatalf("after one hour and a restart: %+v", list.Items)
	}
	var run runs.Detail
	r.admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+list.Items[0].ID, nil, &run)
	if want := next.UTC().Format(time.RFC3339); !strings.Contains(string(run.Spec.Input), want) {
		t.Fatalf("input %s, want the time %s", run.Spec.Input, want)
	}
	// Three days later: the hourly one skips what it missed, the daily
	// one starts its latest missed run once.
	if err := r.s.Triggers.Tick(ctx, next.Add(72*time.Hour)); err != nil {
		t.Fatal(err)
	}
	r.admin.Want(http.StatusOK, "GET", "/api/v1/runs?task=parse-feed", nil, &list)
	kinds := map[string]int{}
	for _, it := range list.Items {
		var d runs.Detail
		r.admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+it.ID, nil, &d)
		kinds[string(d.Spec.Input)]++
	}
	if len(list.Items) != 2 || kinds[`{"url":"https://example.com/daily"}`] != 1 {
		t.Fatalf("after downtime: %v", kinds)
	}
	// A disabled schedule never fires.
	var cur struct{ Trigger triggers.Trigger }
	etag := r.admin.Want(http.StatusOK, "GET", "/api/v1/triggers/"+hourly.Trigger.ID, nil, &cur.Trigger).Get("ETag")
	r.admin.Want(http.StatusOK, "PUT", "/api/v1/triggers/"+hourly.Trigger.ID, map[string]any{
		"name": "hourly", "kind": "schedule", "enabled": false, "schedule": map[string]any{"cron": "@hourly"},
	}, nil, http.Header{"If-Match": {etag}})
	if err := r.s.Triggers.Tick(ctx, next.Add(200*time.Hour)); err != nil {
		t.Fatal(err)
	}
	before := len(list.Items)
	r.admin.Want(http.StatusOK, "GET", "/api/v1/runs?task=parse-feed", nil, &list)
	for _, it := range list.Items[:len(list.Items)-before] {
		if it.Trigger.ID == hourly.Trigger.ID {
			t.Fatalf("the disabled schedule fired: %+v", it)
		}
	}
	if len(list.Items) != before+1 {
		t.Fatalf("only the daily schedule should have caught up: %d runs, before %d", len(list.Items), before)
	}
}

// A delivery does not change the version an edit is based on; an edit does.
func TestTriggerVersion(t *testing.T) {
	r := newRig(t, nil)
	var created struct {
		Trigger triggers.Trigger
		Secret  string
	}
	body := map[string]any{"name": "new feed", "kind": "webhook", "enabled": true, "input": map[string]any{"url": "{{ payload.url }}"}}
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/tasks/parse-feed/triggers", body, &created)
	h := r.admin.Want(http.StatusOK, "GET", "/api/v1/triggers/"+created.Trigger.ID, nil, nil)
	if code, _ := hook(t, r.s.URL+created.Trigger.Path, `{"url": "https://example.com/rss"}`, map[string]string{"Authorization": "Bearer " + created.Secret}); code != http.StatusAccepted {
		t.Fatalf("%d", code)
	}
	body["name"] = "renamed"
	r.admin.Want(http.StatusOK, "PUT", "/api/v1/triggers/"+created.Trigger.ID, body, nil, http.Header{"If-Match": {h.Get("ETag")}})
	body["name"] = "again"
	r.admin.Want(http.StatusPreconditionFailed, "PUT", "/api/v1/triggers/"+created.Trigger.ID, body, nil, http.Header{"If-Match": {h.Get("ETag")}})
	// A refused input names its problem once.
	if code, o := hook(t, r.s.URL+created.Trigger.Path, `{}`, map[string]string{"Authorization": "Bearer " + created.Secret}); code != http.StatusUnprocessableEntity || strings.Count(o.Reason, "input.url") > 1 {
		t.Fatalf("%d %+v", code, o)
	}
}

// TestWebhookCondition: a webhook's condition decides whether a delivery
// starts a run; one that is not met is kept as filtered and answered 200.
func TestWebhookCondition(t *testing.T) {
	r := newRig(t, nil)
	// A condition that does not compile, or names what a webhook does not
	// have, is refused with the reason.
	var problem struct {
		Errors []struct{ Location, Message string }
	}
	r.admin.Want(http.StatusUnprocessableEntity, "POST", "/api/v1/tasks/parse-feed/triggers", map[string]any{
		"name": "bad", "kind": "webhook", "enabled": true, "condition": "event.data.value >= 30",
	}, &problem)
	if len(problem.Errors) != 1 || !strings.Contains(problem.Errors[0].Message, "unknown name event") {
		t.Fatalf("%+v", problem)
	}
	r.admin.Want(http.StatusUnprocessableEntity, "POST", "/api/v1/tasks/parse-feed/triggers", map[string]any{
		"name": "bad", "kind": "schedule", "enabled": true, "schedule": map[string]any{"cron": "@daily"}, "condition": "true",
	}, nil)

	var created struct {
		Trigger triggers.Trigger
		Secret  string
	}
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/tasks/parse-feed/triggers", map[string]any{
		"name": "big feeds", "kind": "webhook", "enabled": true, "input": map[string]any{"url": "{{ payload.feed.url }}"},
		"condition": `payload.feed.items >= 30 && headers["x-source"] == "crawler"`,
	}, &created)
	if created.Trigger.Condition == "" {
		t.Fatalf("%+v", created.Trigger)
	}
	url := r.s.URL + created.Trigger.Path
	auth := func(key string) map[string]string {
		return map[string]string{"Authorization": "Bearer " + created.Secret, "Idempotency-Key": key, "X-Source": "crawler"}
	}
	if code, o := hook(t, url, `{"feed": {"url": "https://example.com/a", "items": 29}}`, auth("a")); code != http.StatusOK || o.Status != "filtered" || o.Run != "" {
		t.Fatalf("under 30: %d %+v", code, o)
	}
	// A field the payload lacks cannot be compared: the delivery is
	// filtered, and the reason says why.
	if code, o := hook(t, url, `{"feed": {"url": "https://example.com/b"}}`, auth("b")); code != http.StatusOK || o.Status != "filtered" || !strings.Contains(o.Reason, "could not be evaluated") {
		t.Fatalf("no items: %d %+v", code, o)
	}
	if code, o := hook(t, url, `{"feed": {"url": "https://example.com/c", "items": 30}}`, auth("c")); code != http.StatusAccepted || o.Status != "started" || o.Run != "parse-feed/1" {
		t.Fatalf("30: %d %+v", code, o)
	}
	// A filtered delivery repeated is a duplicate, and starts nothing.
	if code, o := hook(t, url, `{"feed": {"url": "https://example.com/a", "items": 29}}`, auth("a")); code != http.StatusOK || o.Status != "duplicate" {
		t.Fatalf("a repeat: %d %+v", code, o)
	}
	var page struct{ Items []triggers.Delivery }
	r.admin.Want(http.StatusOK, "GET", "/api/v1/triggers/"+created.Trigger.ID+"/deliveries", nil, &page)
	statuses := map[string]int{}
	for _, d := range page.Items {
		statuses[d.Status]++
	}
	if statuses["filtered"] != 2 || statuses["started"] != 1 {
		t.Fatalf("%v", statuses)
	}

	// The check endpoint tries a condition on a sample.
	var res triggers.ConditionResult
	r.admin.Want(http.StatusOK, "POST", "/api/v1/triggers/check-condition", map[string]any{
		"kind": "pulse", "condition": "event.data.value >= 30", "data": map[string]any{"event": map[string]any{"data": map[string]any{"value": 31}}},
	}, &res)
	if !res.Matched || res.Error != "" {
		t.Fatalf("%+v", res)
	}
	r.admin.Want(http.StatusOK, "POST", "/api/v1/triggers/check-condition", map[string]any{
		"kind": "pulse", "condition": "event.data.value >= 30", "data": map[string]any{"event": map[string]any{}},
	}, &res)
	if res.Matched || res.Error == "" {
		t.Fatalf("%+v", res)
	}
	r.admin.Want(http.StatusUnprocessableEntity, "POST", "/api/v1/triggers/check-condition", map[string]any{"kind": "pulse", "condition": "event >", "data": map[string]any{}}, nil)
}
