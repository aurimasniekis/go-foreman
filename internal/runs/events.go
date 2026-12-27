package runs

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/sqlitedb"

	"github.com/aurimasniekis/go-foreman/internal/event"
	"github.com/aurimasniekis/go-foreman/internal/store"
)

const (
	// indexEvery is how many events lie between two entries of the index.
	indexEvery = 64
	// maxPage is the most events one read returns.
	maxPage = 500
	// maxLine is the longest event line that is kept; longer ones are cut.
	maxLine = 1 << 20
)

// Dir is where a run keeps its files.
func (s *Service) Dir(runID string) string { return filepath.Join(s.dir, "runs", runID) }

func (s *Service) lock(runID string) func() {
	m, _ := s.locks.LoadOrStore(runID, &sync.Mutex{})
	mu := m.(*sync.Mutex) //nolint:forcetypeassert // only mutexes are stored
	mu.Lock()
	return mu.Unlock
}

// appendEvents gives drafts the run's next sequence numbers and writes them.
// The file is only trusted up to the size the database records, so what a
// crash left half-written is overwritten by the next append.
func (s *Service) appendEvents(ctx context.Context, runID string, attempt int, drafts []event.Draft) (int64, error) {
	if len(drafts) == 0 {
		return 0, nil
	}
	unlock := s.lock(runID)
	defer unlock()
	var last, size int64
	if err := s.st.Read().QueryRowContext(ctx, `SELECT last_seq, events_size FROM runs WHERE id = ?`, runID).Scan(&last, &size); err != nil {
		return 0, err
	}
	var buf bytes.Buffer
	type mark struct{ seq, offset int64 }
	var marks []mark
	now := s.now()
	for _, d := range drafts {
		e, err := d.Seal(last+1, now)
		if err != nil {
			return 0, err
		}
		e.RunID, e.Attempt = runID, attempt
		line, err := json.Marshal(e)
		if err != nil {
			return 0, err
		}
		if len(line) > maxLine {
			e.Payload, _ = json.Marshal(event.Log{Level: "warn", Message: fmt.Sprintf("A %s event of %d bytes was too large to keep.", e.Type, len(line))})
			e.Type = event.TypeLog
			line, _ = json.Marshal(e)
		}
		last++
		if last%indexEvery == 1 {
			marks = append(marks, mark{last, size + int64(buf.Len())})
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	if err := os.MkdirAll(s.Dir(runID), 0o700); err != nil {
		return 0, err
	}
	f, err := os.OpenFile(filepath.Join(s.Dir(runID), "events.ndjson"), os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	_, err = f.WriteAt(buf.Bytes(), size)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return 0, fmt.Errorf("write events of %s: %w", runID, err)
	}
	err = s.st.Tx(ctx, "run.events", func(tx *sqlitedb.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE runs SET last_seq = ?, events_size = ? WHERE id = ?`, last, size+int64(buf.Len()), runID); err != nil {
			return err
		}
		for _, m := range marks {
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO run_event_index (run_id, seq, offset) VALUES (?, ?, ?)`, runID, m.seq, m.offset); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	s.Appended.Publish(runID, last)
	return last, nil
}

// appendServer records an event of the server itself, about a change that is
// already stored. Failing to write it is logged: the run's state in the
// database stays the authority.
func (s *Service) appendServer(ctx context.Context, runID string, payload any) {
	typ := event.TypeLog
	if _, ok := payload.(event.RunState); ok {
		typ = event.TypeRunState
	}
	if _, err := s.appendEvents(store.FollowUp(context.WithoutCancel(ctx)), runID, 0, []event.Draft{{Type: typ, Source: event.SourceServer, Payload: payload}}); err != nil {
		s.log.Error("record a run event", "run", runID, "error", err)
	}
}

// EventPage is a run's events after a sequence number.
type EventPage struct {
	Items []event.Event `json:"items"`
	// Last is the sequence of the newest event stored; Items may stop before it.
	Last int64 `json:"last"`
	// Done is true when the run has ended and no more events will come.
	Done bool `json:"done"`
	// Removed is true when retention removed the run's logs.
	Removed bool `json:"removed,omitempty" doc:"The run's logs were removed when their retention ended"`
}

// Events reads up to limit events after sequence number after.
func (s *Service) Events(ctx context.Context, runID string, after int64, limit int) (EventPage, error) {
	if limit <= 0 || limit > maxPage {
		limit = maxPage
	}
	var size, last int64
	var state string
	var removed bool
	if err := s.st.Read().QueryRowContext(ctx, `SELECT events_size, last_seq, state, logs_deleted FROM runs WHERE id = ?`, runID).Scan(&size, &last, &state, &removed); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return EventPage{}, errNoRun
		}
		return EventPage{}, err
	}
	page := EventPage{Items: []event.Event{}, Last: last, Done: !Active(state), Removed: removed}
	if after >= last || size == 0 {
		return page, nil
	}
	var offset int64
	err := s.st.Read().QueryRowContext(ctx, `SELECT COALESCE(MAX(offset), 0) FROM run_event_index WHERE run_id = ? AND seq <= ?`, runID, after+1).Scan(&offset)
	if err != nil {
		return page, err
	}
	f, err := os.Open(filepath.Join(s.Dir(runID), "events.ndjson"))
	if err != nil {
		return page, err
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReaderSize(io.NewSectionReader(f, offset, size-offset), 64<<10)
	for len(page.Items) < limit {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 && line[len(line)-1] == '\n' {
			var e event.Event
			if jerr := json.Unmarshal(line, &e); jerr != nil {
				return page, fmt.Errorf("event file of %s: %w", runID, jerr)
			}
			if e.Seq > after {
				page.Items = append(page.Items, e)
			}
		}
		if err != nil {
			break
		}
	}
	if len(page.Items) > 0 && page.Items[len(page.Items)-1].Seq < last {
		page.Done = false
	}
	return page, nil
}

var errNoRun = apperr.New(apperr.CodeNotFound, "no such run")
