package broker

import (
	"testing"

	"github.com/aurimasniekis/go-foreman/internal/event"
)

func TestUsageStream(t *testing.T) {
	c := &usageCounter{stream: true}
	stream := "event: message_start\n" +
		`data: {"type":"message_start","message":{"model":"claude-opus-5-5","usage":{"input_tokens":10,"cache_read_input_tokens":500,"cache_creation_input_tokens":300,"cache_creation":{"ephemeral_5m_input_tokens":100,"ephemeral_1h_input_tokens":200},"output_tokens":1}}}` + "\n\n" +
		"event: content_block_delta\n" + `data: {"type":"content_block_delta","delta":{"text":"hi"}}` + "\n\n" +
		"event: message_delta\n" + `data: {"type":"message_delta","usage":{"output_tokens":42}}` + "\n\n"
	// Split everywhere, as a network would.
	for i := 0; i < len(stream); i += 7 {
		c.Write([]byte(stream[i:min(i+7, len(stream))]))
	}
	model, got := c.Result()
	want := event.Tokens{Input: 10, Output: 42, CacheRead: 500, CacheWrite: 300, CacheWrite1h: 200}
	if model != "claude-opus-5-5" || got != want {
		t.Errorf("%s %+v", model, got)
	}
}

func TestUsageJSON(t *testing.T) {
	c := &usageCounter{}
	body := `{"model":"claude-haiku-5-5","content":[],"usage":{"input_tokens":7,"output_tokens":3}}`
	c.Write([]byte(body[:20]))
	c.Write([]byte(body[20:]))
	if model, got := c.Result(); model != "claude-haiku-5-5" || got != (event.Tokens{Input: 7, Output: 3}) {
		t.Errorf("%s %+v", model, got)
	}
	if model, _ := (&usageCounter{}).Result(); model != "" {
		t.Error(model)
	}
}

func TestAllowed(t *testing.T) {
	for _, c := range []struct {
		method, path string
		want         bool
	}{
		{"POST", "/v1/messages", true}, {"POST", "/v1/messages/count_tokens", true}, {"GET", "/v1/models", true},
		{"GET", "/v1/models/claude-opus-5-5", true}, {"POST", "/v1/messages/batches", false}, {"GET", "/v1/files", false},
		{"DELETE", "/v1/messages", false}, {"POST", "/v1/organizations/x", false},
	} {
		if allowed(c.method, c.path) != c.want {
			t.Errorf("%s %s", c.method, c.path)
		}
	}
}
