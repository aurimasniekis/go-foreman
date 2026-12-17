// Package pulsebus keeps Foreman connected to Pulse while the connection is
// enabled, with one durable subscription per enabled Pulse trigger: every
// matching event fires its trigger, once, even across restarts.
package pulsebus

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/aurimasniekis/go-pulse/pkg/pulse"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/aurimasniekis/go-foreman/internal/settings"
	"github.com/aurimasniekis/go-foreman/internal/store"
	"github.com/aurimasniekis/go-foreman/internal/triggers"
)

// States of the connection.
const (
	StateOff        = "off"
	StateConnecting = "connecting"
	StateConnected  = "connected"
	StateError      = "error"
)

// Status is how the connection is.
type Status struct {
	State string `json:"state" enum:"off,connecting,connected,error"`
	// Error says why the connection is not up.
	Error string `json:"error,omitempty"`
	// Listening is how many triggers have a subscription.
	Listening int `json:"listening"`
	// Since is when the state began.
	Since time.Time `json:"since"`
}

// Bus is Foreman's connection to Pulse.
type Bus struct {
	st   *store.Store
	tr   *triggers.Service
	log  *slog.Logger
	wake chan struct{}

	mu     sync.Mutex
	status Status
	client *pulse.Client

	// BaseURL is Foreman's address, for links in published events.
	BaseURL string
	// PublishEvery is how often run events are looked for; default 2 s.
	PublishEvery time.Duration
}

// current returns the connected client, or nil.
func (b *Bus) current() *pulse.Client {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.client
}

func (b *Bus) setClient(c *pulse.Client) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.client = c
}

// New returns the bus, not yet connected: call Run.
func New(st *store.Store, tr *triggers.Service, log *slog.Logger) *Bus {
	return &Bus{st: st, tr: tr, log: log, wake: make(chan struct{}, 1),
		status: Status{State: StateOff, Since: time.Now()}}
}

// Wake makes the bus look at its settings and triggers again.
func (b *Bus) Wake() {
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// Status returns how the connection is.
func (b *Bus) Status() Status {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.status
}

func (b *Bus) set(state, msg string, listening int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.status.State != state || b.status.Error != msg {
		b.status.Since = time.Now()
		if state == StateError {
			b.log.Warn("pulse: not connected", "error", msg)
		} else {
			b.log.Info("pulse: "+state, "listening", listening)
		}
	}
	b.status.State, b.status.Error, b.status.Listening = state, msg, listening
}

// errPartial means connected, but some triggers could not subscribe; they
// say why themselves.
var errPartial = errors.New("some triggers could not subscribe")

// conn is one connection with its subscriptions.
type conn struct {
	key    string
	client *pulse.Client
	// shut closes the connection.
	shut func()
	// durable is set when Pulse knows Foreman by its credentials; durable
	// consumers keep their place on the server.
	durable bool
	cancel  context.CancelFunc
	ctx     context.Context
	// subs are keyed by trigger ID; each knows its consumer's name.
	subs map[string]*sub
	// lost is signalled when a subscription ends on its own.
	lost chan struct{}
}

type sub struct {
	name string
	s    *pulse.Subscription
}

// forget deletes a durable subscription's consumer on the server. Closing
// the connection keeps consumers, so events wait for Foreman's return.
func (c *conn) forget(ctx context.Context, s *sub, log *slog.Logger) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := c.client.JetStream().DeleteConsumer(ctx, pulse.DefaultStream, s.s.Consumer())
	if err != nil && !errors.Is(err, jetstream.ErrConsumerNotFound) {
		log.Warn("pulse: the consumer of a removed trigger could not be deleted", "consumer", s.s.Consumer(), "error", err)
	}
}

func (c *conn) close() {
	if c == nil {
		return
	}
	for _, s := range c.subs {
		s.end()
	}
	c.cancel()
	c.shut()
}

// Run keeps the connection as the settings and triggers say until ctx ends.
func (b *Bus) Run(ctx context.Context) {
	changes := b.st.Changes.Subscribe(16)
	defer changes.Close()
	go b.publisher(ctx)
	var c *conn
	defer func() {
		b.setClient(nil)
		c.close()
	}()
	backoff := time.Second
	for {
		var err error
		c, err = b.reconcile(ctx, c)
		next := 5 * time.Minute // a periodic look costs little
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if !errors.Is(err, errPartial) {
				b.set(StateError, err.Error(), 0)
			}
			next, backoff = backoff, min(backoff*2, time.Minute)
		} else {
			backoff = time.Second
		}
		var lost chan struct{}
		if c != nil {
			lost = c.lost
		}
		timer := time.NewTimer(next)
	wait:
		for {
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case ch := <-changes.C():
				if ch.Type != "settings" || ch.ID != "pulse" {
					continue
				}
			case <-b.wake:
			case <-lost:
			case <-timer.C:
			}
			break wait
		}
		timer.Stop()
	}
}

// reconcile connects, disconnects and subscribes as needed.
func (b *Bus) reconcile(ctx context.Context, c *conn) (*conn, error) {
	cfg, err := settings.Get[settings.Pulse](ctx, b.st.Read())
	if err != nil {
		return c, err
	}
	if !cfg.Enabled {
		b.setClient(nil)
		c.close()
		b.set(StateOff, "", 0)
		return nil, nil
	}
	creds, err := settings.PulseCredentials(ctx, b.st)
	if err != nil {
		return c, fmt.Errorf("read the stored credentials: %w", err)
	}
	sum := sha256.Sum256([]byte(cfg.URL + "\x00" + creds + "\x00" + cfg.CA))
	key := hex.EncodeToString(sum[:])
	if c == nil || c.key != key || c.client == nil {
		b.setClient(nil)
		c.close()
		c = nil
		b.set(StateConnecting, "", 0)
		client, shut, err := connect(cfg.URL, creds, cfg.CA)
		if err != nil {
			return nil, fmt.Errorf("connect to %s: %w", cfg.URL, err)
		}
		cctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		c = &conn{key: key, client: client, shut: shut, durable: creds != "", ctx: cctx, cancel: cancel, subs: map[string]*sub{}, lost: make(chan struct{}, 1)}
		b.setClient(client)
	}
	list, err := b.tr.Listening(ctx)
	if err != nil {
		return c, err
	}
	want := map[string]triggers.Trigger{}
	for _, t := range list {
		if t.Pulse != nil {
			want[t.ID] = t
		}
	}
	for id, s := range c.subs {
		if t, ok := want[id]; !ok || consumerName(t) != s.name {
			s.end()
			delete(c.subs, id)
			// The trigger is gone, off or listens elsewhere: its consumer
			// would otherwise keep events on the server for good.
			if c.durable {
				c.forget(ctx, s, b.log)
			}
		}
	}
	var failed []string
	for id, t := range want {
		if s, ok := c.subs[id]; ok {
			select {
			case <-s.s.Closed():
				delete(c.subs, id) // ended on its own: subscribe again
			default:
				continue
			}
		}
		opts := []pulse.SubOption{pulse.OnError(func(e pulse.Event, err error) {
			b.log.Warn("pulse: an event could not be taken", "trigger", id, "event", e.ID, "error", err)
		})}
		switch {
		case c.durable:
			opts = append(opts, pulse.Durable(consumerName(t)), pulse.OnlyNew(), pulse.AckWait(time.Minute), pulse.MaxDeliver(5))
		case t.LastAt != nil:
			// Without credentials, start again from the last delivery; what
			// was taken already is recognised by its event ID.
			opts = append(opts, pulse.Since(t.LastAt.Add(-time.Second)))
		default:
			opts = append(opts, pulse.OnlyNew())
		}
		s, err := c.client.Subscribe(c.ctx, t.Pulse.Subject, b.handler(id), opts...)
		if err != nil {
			failed = append(failed, t.TaskSlug+" · "+t.Name)
			_ = b.tr.SetError(ctx, id, "Foreman could not subscribe to "+t.Pulse.Subject+": "+err.Error())
			continue
		}
		_ = b.tr.SetError(ctx, id, "")
		c.subs[id] = &sub{name: consumerName(t), s: s}
		go func(done <-chan struct{}) {
			select {
			case <-done:
				select {
				case c.lost <- struct{}{}:
				default:
				}
			case <-c.ctx.Done():
			}
		}(s.Closed())
	}
	if len(failed) > 0 {
		b.set(StateConnected, "Not listening for "+strings.Join(failed, ", ")+"; see the triggers.", len(c.subs))
		return c, errPartial
	}
	b.set(StateConnected, "", len(c.subs))
	return c, nil
}

// connect reaches Pulse with its credentials, or a NATS server without
// authentication when there are none.
func connect(url, creds, ca string) (*pulse.Client, func(), error) {
	natsOpts := []nats.Option{nats.Name("foreman"), nats.MaxReconnects(-1), nats.ReconnectWait(2 * time.Second)}
	if creds != "" {
		opts := []pulse.Option{pulse.WithName("foreman"), pulse.WithSource("foreman"), pulse.WithCreds([]byte(creds)), pulse.WithNATSOptions(natsOpts...)}
		if ca != "" {
			opts = append(opts, pulse.WithCA([]byte(ca)))
		}
		c, err := pulse.Connect(url, opts...)
		if err != nil {
			return nil, nil, err
		}
		return c, c.Close, nil
	}
	if ca != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(ca)) {
			return nil, nil, errors.New("the CA certificate cannot be read")
		}
		natsOpts = append(natsOpts, nats.Secure(&tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}))
	}
	nc, err := nats.Connect(url, natsOpts...)
	if err != nil {
		return nil, nil, err
	}
	c, err := pulse.New(nc, "foreman")
	if err != nil {
		nc.Close()
		return nil, nil, err
	}
	return c, nc.Close, nil
}

// consumerName names a trigger's durable consumer; a new subject gets a new
// consumer, which starts with events published after it.
func consumerName(t triggers.Trigger) string {
	sum := sha256.Sum256([]byte(t.Pulse.Subject))
	return "foreman-" + strings.ReplaceAll(t.ID, "_", "-") + "-" + hex.EncodeToString(sum[:4])
}

// handler fires the trigger for an event. An error asks Pulse to deliver it
// again; a repeated event starts nothing, as its delivery is kept.
func (b *Bus) handler(id string) pulse.Handler {
	return func(ctx context.Context, e pulse.Event) error {
		t, err := b.tr.Get(ctx, id)
		if err != nil || !t.Enabled {
			return nil //nolint:nilerr // removed or disabled since: nothing to start
		}
		ext := "event:" + e.ID
		if e.ID == "" {
			ext = fmt.Sprintf("seq:%s:%d", e.Stream, e.Sequence)
		}
		_, err = b.tr.Fire(ctx, t, triggers.Arrival{
			ExternalID: ext,
			Data: map[string]any{
				"event": map[string]any{"id": e.ID, "type": e.Type, "subject": e.Subject, "source": e.Source,
					"time": e.Time.UTC().Format(time.RFC3339Nano), "data": decode(e)},
				"trigger": map[string]any{"name": t.Name},
			},
			Payload: e.Data,
			Info:    map[string]any{"event_id": e.ID, "subject": e.Subject, "type": e.Type},
		})
		return err
	}
}

// decode reads an event's data as JSON when it is, else as text.
func decode(e pulse.Event) any {
	var v any
	if len(e.Data) > 0 && json.Unmarshal(e.Data, &v) == nil {
		return v
	}
	return string(e.Data)
}

// end stops a subscription after the event in hand is handled and acked: an
// event left unacked would hold back the ones after it for the ack wait.
func (s *sub) end() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.s.Drain(ctx); err != nil {
		s.s.Stop()
	}
}
