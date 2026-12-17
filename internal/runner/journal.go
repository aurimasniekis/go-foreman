// Package runner is the part of Foreman inside a run's container. It starts
// the AI runtime, records what happens, checks the result and answers the
// agent outside.
package runner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/aurimasniekis/go-foreman/internal/event"
)

// Journal keeps the events of an attempt in a file, one JSON object per line,
// so that the agent can fetch them again after it was away.
type Journal struct {
	redact func(string) string

	mu      sync.Mutex
	file    *os.File
	offsets []int64 // offsets[i] is where event i+1 ends
	closed  bool
	wake    chan struct{}
}

// OpenJournal creates the journal file. redact removes secrets from every
// line before it is written.
func OpenJournal(path string, redact func(string) string) (*Journal, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create journal: %w", err)
	}
	return &Journal{file: f, redact: redact, wake: make(chan struct{})}, nil
}

func (j *Journal) end() int64 {
	if len(j.offsets) == 0 {
		return 0
	}
	return j.offsets[len(j.offsets)-1]
}

// Add records an event. After Close it does nothing.
func (j *Journal) Add(d event.Draft) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return nil
	}
	e, err := d.Seal(int64(len(j.offsets)+1), time.Now())
	if err != nil {
		return err
	}
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if j.redact != nil {
		line = []byte(j.redact(string(line)))
	}
	line = append(line, '\n')
	if _, err := j.file.WriteAt(line, j.end()); err != nil {
		return fmt.Errorf("write journal: %w", err)
	}
	j.offsets = append(j.offsets, j.end()+int64(len(line)))
	j.notify()
	return nil
}

func (j *Journal) notify() { close(j.wake); j.wake = make(chan struct{}) }

// Close ends the journal. Readers get what is left and then io.EOF.
func (j *Journal) Close() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if !j.closed {
		j.closed = true
		j.notify()
	}
}

// Last is the number of the newest event.
func (j *Journal) Last() int64 { j.mu.Lock(); defer j.mu.Unlock(); return int64(len(j.offsets)) }

// Next returns the lines after event number after, waiting until there are
// some. It returns io.EOF when the journal is closed and read completely.
func (j *Journal) Next(ctx context.Context, after int64) ([]byte, int64, error) {
	const maxChunk = 1 << 20
	for {
		j.mu.Lock()
		last, wake, closed := int64(len(j.offsets)), j.wake, j.closed
		if after < 0 || after > last {
			j.mu.Unlock()
			return nil, 0, fmt.Errorf("no event %d, the journal has %d", after, last)
		}
		if after < last {
			from := int64(0)
			if after > 0 {
				from = j.offsets[after-1]
			}
			to := after + 1
			for to < last && j.offsets[to]-from <= maxChunk {
				to++
			}
			buf := make([]byte, j.offsets[to-1]-from)
			j.mu.Unlock()
			_, err := j.file.ReadAt(buf, from)
			if err == io.EOF { //nolint:errorlint // ReadAt returns it bare when it read to the end
				err = nil
			}
			return buf, to, err
		}
		j.mu.Unlock()
		if closed {
			return nil, after, io.EOF
		}
		select {
		case <-wake:
		case <-ctx.Done():
			return nil, after, ctx.Err()
		}
	}
}

// Decode reads journal lines.
func Decode(lines []byte) ([]event.Event, error) {
	var out []event.Event
	sc := bufio.NewScanner(bytes.NewReader(lines))
	sc.Buffer(nil, len(lines)+1)
	for sc.Scan() {
		var e event.Event
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return out, fmt.Errorf("decode event: %w", err)
		}
		out = append(out, e)
	}
	return out, sc.Err()
}
