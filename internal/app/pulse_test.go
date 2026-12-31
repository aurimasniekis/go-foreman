package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-pulse/pkg/pulse"
	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/nats-io/nkeys"

	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/pulsebus"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/triggers"
)

// natsServer starts NATS with JetStream as Pulse runs it: operator mode,
// users signed by an account, tagged with their Pulse client ID. It returns
// the server and a function that makes a user's .creds.
func natsServer(t *testing.T) (*server.Server, func(client string) string) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	op, err := nkeys.CreateOperator()
	must(err)
	opPub, _ := op.PublicKey()
	oc := jwt.NewOperatorClaims(opPub)
	account := func(name string, js bool) (nkeys.KeyPair, string, string) {
		kp, err := nkeys.CreateAccount()
		must(err)
		pub, _ := kp.PublicKey()
		ac := jwt.NewAccountClaims(pub)
		ac.Name = name
		if js {
			ac.Limits.JetStreamLimits = jwt.JetStreamLimits{MemoryStorage: -1, DiskStorage: -1, Streams: -1, Consumer: -1}
		}
		token, err := ac.Encode(op)
		must(err)
		return kp, pub, token
	}
	_, sysPub, sysJWT := account("SYS", false)
	acc, accPub, accJWT := account("PULSE", true)
	oc.SystemAccount = sysPub
	resolver := &server.MemAccResolver{}
	must(resolver.Store(sysPub, sysJWT))
	must(resolver.Store(accPub, accJWT))
	ns, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir(), NoLog: true, NoSigs: true,
		TrustedOperators: []*jwt.OperatorClaims{oc}, AccountResolver: resolver, SystemAccount: sysPub})
	must(err)
	go ns.Start()
	if !ns.ReadyForConnections(10 * time.Second) {
		t.Fatal("NATS did not start")
	}
	t.Cleanup(ns.Shutdown)
	user := func(client string) string {
		kp, err := nkeys.CreateUser()
		must(err)
		pub, _ := kp.PublicKey()
		uc := jwt.NewUserClaims(pub)
		uc.Name = client
		uc.Tags.Add("pulse-client:" + client)
		token, err := uc.Encode(acc)
		must(err)
		seed, _ := kp.Seed()
		creds, err := jwt.FormatUserConfig(token, seed)
		must(err)
		return string(creds)
	}
	// Pulse's event stream.
	admin := user("admin")
	tok, _ := jwt.ParseDecoratedJWT([]byte(admin))
	seed, _ := jwt.ParseDecoratedNKey([]byte(admin))
	seedStr, _ := seed.Seed()
	nc, err := nats.Connect(ns.ClientURL(), nats.UserJWTAndSeed(tok, string(seedStr)))
	must(err)
	defer nc.Close()
	js, err := jetstream.New(nc)
	must(err)
	_, err = js.CreateStream(t.Context(), jetstream.StreamConfig{Name: pulse.DefaultStream, Subjects: []string{"evt.>"}})
	must(err)
	return ns, user
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not happen", what)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// An event on Pulse starts a run through its trigger, once; the subscription
// is durable, follows trigger changes and survives a restart of the bus.
func TestPulseTrigger(t *testing.T) {
	ns, user := natsServer(t)
	r := newRig(t, nil)
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { r.s.Pulse.Run(ctx); close(done) }()

	// Off until enabled.
	var status pulsebus.Status
	r.admin.Want(http.StatusOK, "GET", "/api/v1/settings/pulse/status", nil, &status)
	if status.State != pulsebus.StateOff {
		t.Fatalf("%+v", status)
	}
	// Credentials must look like a .creds file, and never come back.
	put := func(body map[string]any, code int) {
		h := r.admin.Want(http.StatusOK, "GET", "/api/v1/settings/pulse", nil, nil)
		r.admin.Want(code, "PUT", "/api/v1/settings/pulse", body, nil, http.Header{"If-Match": {h.Get("ETag")}})
	}
	put(map[string]any{"enabled": true, "url": ns.ClientURL(), "publish": false, "subject": "evt.foreman", "credentials": "not creds"}, http.StatusUnprocessableEntity)
	put(map[string]any{"enabled": true, "url": ns.ClientURL(), "publish": false, "subject": "evt.foreman", "credentials": user("foreman")}, http.StatusOK)
	var back map[string]any
	r.admin.Want(http.StatusOK, "GET", "/api/v1/settings/pulse", nil, &back)
	if back["has_credentials"] != true || back["credentials"] != nil {
		t.Fatalf("%v", back)
	}
	eventually(t, "connecting", func() bool { return r.s.Pulse.Status().State == pulsebus.StateConnected })

	var created struct{ Trigger triggers.Trigger }
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/tasks/parse-feed/triggers", map[string]any{
		"name": "new feed", "kind": "pulse", "enabled": true, "pulse": map[string]any{"subject": "evt.feeds.*.added"},
		"input": map[string]any{"url": "{{ event.data.url }}"},
	}, &created)
	tr := created.Trigger
	eventually(t, "subscribing", func() bool { return r.s.Pulse.Status().Listening == 1 })

	pc, err := pulse.Connect(ns.ClientURL(), pulse.WithCreds([]byte(user("test"))), pulse.WithSource("test"))
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	publish := func(subject, id string, data any) {
		t.Helper()
		if _, err := pc.Publish(t.Context(), subject, "feed.added.v1", data, pulse.WithID(id)); err != nil {
			t.Fatal(err)
		}
	}
	deliveries := func() []triggers.Delivery {
		var page struct{ Items []triggers.Delivery }
		r.admin.Want(http.StatusOK, "GET", "/api/v1/triggers/"+tr.ID+"/deliveries", nil, &page)
		return page.Items
	}
	publish("evt.feeds.hn.added", "01J0000000000000000000000A", map[string]any{"url": "https://hnrss.org/newest"})
	publish("evt.other.hn.added", "01J0000000000000000000000B", map[string]any{"url": "https://example.com"}) // not matched
	publish("evt.feeds.lobsters.added", "01J0000000000000000000000C", map[string]any{"title": "no url"})      // the input is refused
	eventually(t, "two deliveries", func() bool { return len(deliveries()) == 2 })
	byStatus := map[string]triggers.Delivery{}
	for _, d := range deliveries() {
		byStatus[d.Status] = d
	}
	if byStatus["started"].RunID == "" || byStatus["rejected"].Reason == "" {
		t.Fatalf("%+v", byStatus)
	}
	var run struct {
		Trigger struct {
			Kind string
			ID   string
			Info map[string]any
		}
		Spec struct{ Input map[string]any }
	}
	r.admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+byStatus["started"].RunID, nil, &run)
	if run.Trigger.Kind != "pulse" || run.Trigger.ID != tr.ID || run.Trigger.Info["subject"] != "evt.feeds.hn.added" || run.Spec.Input["url"] != "https://hnrss.org/newest" {
		t.Fatalf("%+v", run)
	}

	// The same event again starts nothing; the next one does.
	publish("evt.feeds.hn.added", "01J0000000000000000000000A", map[string]any{"url": "https://hnrss.org/newest"})
	publish("evt.feeds.hn.added", "01J0000000000000000000000E", map[string]any{"url": "https://hnrss.org/best"})
	eventually(t, "the next event", func() bool { return len(deliveries()) == 3 })
	time.Sleep(200 * time.Millisecond)
	if n := len(deliveries()); n != 3 {
		t.Fatalf("the repeated event was taken again: %d deliveries", n)
	}

	// Events published while the bus is away arrive when it is back.
	stop()
	<-done
	publish("evt.feeds.hn.added", "01J0000000000000000000000D", map[string]any{"url": "https://hnrss.org/frontpage"})
	ctx, stop = context.WithCancel(t.Context())
	defer stop()
	go r.s.Pulse.Run(ctx)
	eventually(t, "the event from while away", func() bool { return len(deliveries()) == 4 })

	// A disabled trigger stops listening, and its consumer is deleted.
	if n := foremanConsumers(t, ns); n != 1 {
		t.Fatalf("%d consumers of Foreman's before disabling", n)
	}
	h := r.admin.Want(http.StatusOK, "GET", "/api/v1/triggers/"+tr.ID, nil, nil)
	r.admin.Want(http.StatusOK, "PUT", "/api/v1/triggers/"+tr.ID, map[string]any{
		"name": "new feed", "kind": "pulse", "enabled": false, "pulse": map[string]any{"subject": "evt.feeds.*.added"},
		"input": map[string]any{"url": "{{ event.data.url }}"},
	}, nil, http.Header{"If-Match": {h.Get("ETag")}})
	eventually(t, "unsubscribing", func() bool { return r.s.Pulse.Status().Listening == 0 })
	eventually(t, "the consumer deleted", func() bool { return foremanConsumers(t, ns) == 0 })

	// A server that cannot be reached is reported, not fatal.
	ns.Shutdown()
	put(map[string]any{"enabled": true, "url": "nats://127.0.0.1:1", "publish": false, "subject": "evt.foreman"}, http.StatusOK)
	eventually(t, "the error", func() bool { return r.s.Pulse.Status().State == pulsebus.StateError })
}

// With publishing on, every run's start and end is published once.
// TestPulseStateCondition: a trigger on a Pulse state's changes, with a
// condition on its value, starts a run only once the counter reaches 30.
func TestPulseStateCondition(t *testing.T) {
	ns, user := natsServer(t)
	r := newRig(t, nil)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go r.s.Pulse.Run(ctx)
	h := r.admin.Want(http.StatusOK, "GET", "/api/v1/settings/pulse", nil, nil)
	r.admin.Want(http.StatusOK, "PUT", "/api/v1/settings/pulse", map[string]any{"enabled": true, "url": ns.ClientURL(), "publish": false,
		"subject": "evt.foreman", "credentials": user("foreman")}, nil, http.Header{"If-Match": {h.Get("ETag")}})
	eventually(t, "connecting", func() bool { return r.s.Pulse.Status().State == pulsebus.StateConnected })

	var created struct{ Trigger triggers.Trigger }
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/tasks/parse-feed/triggers", map[string]any{
		"name": "liked 30", "kind": "pulse", "enabled": true, "pulse": map[string]any{"subject": "evt.pulse.state.changed.playhead.liked_count"},
		"condition": "event.data.value >= 30", "input": map[string]any{"url": "https://example.com/liked/{{ event.data.value }}"},
	}, &created)
	tr := created.Trigger
	eventually(t, "subscribing", func() bool { return r.s.Pulse.Status().Listening == 1 })

	pc, err := pulse.Connect(ns.ClientURL(), pulse.WithCreds([]byte(user("test"))), pulse.WithSource("pulsed"))
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	// What Pulse publishes when a state changes.
	for i, v := range []int{28, 29, 30, 31} {
		data := map[string]any{"name": "playhead.liked_count", "active": true, "value": v, "cause": "event", "revision": i + 1}
		if _, err := pc.Publish(t.Context(), "evt.pulse.state.changed.playhead.liked_count", "pulse.state.changed.v1", data,
			pulse.WithID(fmt.Sprintf("state-liked-%d", i+1))); err != nil {
			t.Fatal(err)
		}
	}
	deliveries := func() []triggers.Delivery {
		var page struct{ Items []triggers.Delivery }
		r.admin.Want(http.StatusOK, "GET", "/api/v1/triggers/"+tr.ID+"/deliveries", nil, &page)
		return page.Items
	}
	eventually(t, "four deliveries", func() bool { return len(deliveries()) == 4 })
	var started []string
	for _, d := range deliveries() {
		switch d.Status {
		case triggers.DeliveryStarted:
			started = append(started, d.RunName)
		case triggers.DeliveryFiltered:
			if d.Reason != "The condition is false." {
				t.Fatalf("%+v", d)
			}
		default:
			t.Fatalf("%+v", d)
		}
	}
	if len(started) != 2 {
		t.Fatalf("runs started for 30 and 31 only, got %v", started)
	}
	var run runs.Detail
	r.admin.Want(http.StatusOK, "GET", "/api/v1/tasks/parse-feed/runs/1", nil, &run)
	if !strings.Contains(string(run.Spec.Input), "/liked/30") {
		t.Fatalf("%s", run.Spec.Input)
	}
}

func TestPulsePublish(t *testing.T) {
	ns, user := natsServer(t)
	r := newRig(t, nil)
	r.s.Pulse.PublishEvery = 20 * time.Millisecond
	go r.s.Pulse.Run(t.Context())
	h := r.admin.Want(http.StatusOK, "GET", "/api/v1/settings/pulse", nil, nil)
	r.admin.Want(http.StatusOK, "PUT", "/api/v1/settings/pulse", map[string]any{
		"enabled": true, "url": ns.ClientURL(), "publish": true, "subject": "evt.foreman", "credentials": user("foreman"),
	}, nil, http.Header{"If-Match": {h.Get("ETag")}})
	eventually(t, "connecting", func() bool { return r.s.Pulse.Status().State == pulsebus.StateConnected })
	time.Sleep(100 * time.Millisecond) // the publisher starts from now

	pc, err := pulse.Connect(ns.ClientURL(), pulse.WithCreds([]byte(user("watcher"))))
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	got := make(chan pulse.Event, 8)
	sub, err := pc.Subscribe(t.Context(), "evt.foreman.run.>", func(_ context.Context, e pulse.Event) error { got <- e; return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Stop()

	run := r.start(t)
	a := r.sync(t)[0]
	if err := r.agent.Progress(t.Context(), a.AttemptID, agentapi.ProgressRequest{State: runs.StateRunning}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.agent.Finish(t.Context(), a.AttemptID, spec.Outcome{State: spec.StateFailed, Code: "test", Message: "done"}); err != nil {
		t.Fatal(err)
	}
	var events []pulse.Event
	for len(events) < 2 {
		select {
		case e := <-got:
			events = append(events, e)
		case <-time.After(10 * time.Second):
			t.Fatalf("events: %+v", events)
		}
	}
	if events[0].Type != pulsebus.TypeRunStarted || events[0].Subject != "evt.foreman.run.started" || events[0].ID != run.ID+":started" ||
		events[1].Type != pulsebus.TypeRunFinished || events[1].Subject != "evt.foreman.run.finished" {
		t.Fatalf("%+v", events)
	}
	var data pulsebus.RunEvent
	if err := json.Unmarshal(events[1].Data, &data); err != nil || data.Name != "parse-feed/1" || data.State != spec.StateFailed || data.FinishedAt == nil {
		t.Fatalf("%s %v", events[1].Data, err)
	}
	select {
	case e := <-got:
		t.Fatalf("published again: %+v", e)
	case <-time.After(300 * time.Millisecond):
	}

	// A one-off run's event names the built-in task, and nothing of its
	// definition.
	once := r.startOneOff(t, map[string]any{"name": "Secret plan", "prompt": "Do the secret thing."})
	a = r.sync(t)[0]
	if err := r.agent.Progress(t.Context(), a.AttemptID, agentapi.ProgressRequest{State: runs.StateRunning}); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-got:
		data = pulsebus.RunEvent{}
		if err := json.Unmarshal(e.Data, &data); err != nil || data.ID != once.ID || data.Task != "one_off" || data.Name != "one_off/1" ||
			!strings.HasSuffix(data.URL, "/tasks/one_off/runs/1") || strings.Contains(strings.ToLower(string(e.Data)), "secret") {
			t.Errorf("%s %v", e.Data, err)
		}
	case <-time.After(10 * time.Second):
		t.Error("no event of the one-off run")
	}
}

// foremanConsumers counts the trigger consumers on the NATS server.
func foremanConsumers(t *testing.T, ns *server.Server) int {
	t.Helper()
	info, err := ns.Jsz(&server.JSzOptions{Accounts: true, Streams: true, Consumer: true})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, a := range info.AccountDetails {
		for _, st := range a.Streams {
			for _, c := range st.Consumer {
				if strings.Contains(c.Name, "_foreman-trg-") {
					n++
				}
			}
		}
	}
	return n
}
