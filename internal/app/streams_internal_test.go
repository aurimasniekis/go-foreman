package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// What a handler had read before its stream ended is not written after.
func TestEndedStreamWritesNothing(t *testing.T) {
	ctx, end := context.WithCancel(t.Context())
	rec := httptest.NewRecorder()
	w := endingWriter{rec, ctx}
	if _, err := w.Write([]byte("before")); err != nil {
		t.Fatal(err)
	}
	if err := http.NewResponseController(w).Flush(); err != nil {
		t.Fatal(err)
	}
	end()
	if _, err := w.Write([]byte("after")); err == nil {
		t.Error("a write after the end succeeded")
	}
	if got := rec.Body.String(); got != "before" {
		t.Errorf("sent %q", got)
	}
}
