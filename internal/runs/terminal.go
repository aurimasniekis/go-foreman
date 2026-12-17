package runs

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/term/recording"
)

// MaxTerminalBytes bounds one attempt's terminal recording on the server.
const MaxTerminalBytes = 256 << 20

// terminals keeps the server's copy of each attempt's terminal recording and
// fans new records out to viewers. A viewer never slows the agent: one that
// falls behind catches up from the stored copy.
type terminals struct {
	Hub recording.Hub
	mu  sync.Mutex
	w   map[string]*recording.Writer
}

// TerminalDir is where an attempt's terminal recording is kept.
func (s *Service) TerminalDir(runID string, attempt int64) string {
	return filepath.Join(s.Dir(runID), "terminal", strconv.FormatInt(attempt, 10))
}

// TerminalKey names an attempt's recording on the hub.
func TerminalKey(runID string, attempt int64) string {
	return runID + "/" + strconv.FormatInt(attempt, 10)
}

// AddTerminal stores terminal records an agent shipped for an attempt and
// returns the highest sequence number stored, which the agent need not send
// again.
func (s *Service) AddTerminal(ctx context.Context, agentID, attemptID string, recs []recording.Record) (uint64, error) {
	c, err := s.current(ctx, s.st.Read(), agentID, attemptID)
	if err != nil {
		return 0, err
	}
	key := TerminalKey(c.runID, c.number)
	w, err := s.terminalWriter(c.runID, c.number)
	if err != nil {
		return 0, err
	}
	var added []recording.Record
	closed := false
	for _, r := range recs {
		ok, err := w.Append(r)
		if err != nil {
			if errors.Is(err, recording.ErrInvalid) {
				return w.Stored(), apperr.New(apperr.CodeInvalid, "a terminal record is invalid")
			}
			// The disk failed: start again from what is stored.
			s.dropTerminal(key)
			return 0, err
		}
		if ok {
			added = append(added, r)
			closed = closed || r.Kind == recording.KindClose
		}
	}
	if err := w.Flush(); err != nil {
		s.dropTerminal(key)
		return 0, err
	}
	s.term.Hub.Publish(key, added...)
	stored := w.Stored()
	if closed {
		s.closeTerminal(c.runID, c.number)
	}
	return stored, nil
}

func (s *Service) terminalWriter(runID string, attempt int64) (*recording.Writer, error) {
	key := TerminalKey(runID, attempt)
	s.term.mu.Lock()
	defer s.term.mu.Unlock()
	if w := s.term.w[key]; w != nil {
		return w, nil
	}
	w, err := recording.Open(s.TerminalDir(runID, attempt), recording.WithMaxBytes(MaxTerminalBytes))
	if err != nil {
		return nil, err
	}
	if s.term.w == nil {
		s.term.w = map[string]*recording.Writer{}
	}
	s.term.w[key] = w
	return w, nil
}

func (s *Service) dropTerminal(key string) {
	s.term.mu.Lock()
	w := s.term.w[key]
	delete(s.term.w, key)
	s.term.mu.Unlock()
	if w != nil {
		for range 3 {
			if w.DropUnsynced() == nil {
				break
			}
		}
		_ = w.Close()
	}
}

// closeTerminal ends an attempt's recording: its writer closes and live
// viewers are told.
func (s *Service) closeTerminal(runID string, attempt int64) {
	key := TerminalKey(runID, attempt)
	s.term.mu.Lock()
	w := s.term.w[key]
	delete(s.term.w, key)
	s.term.mu.Unlock()
	if w != nil {
		_ = w.Close()
	}
	s.term.Hub.End(key)
}

// Terminal is an attempt's terminal recording, for reading.
type Terminal struct {
	Attempt int64
	FS      fs.FS
	// Live is set while the attempt may still add records.
	Live bool
	Key  string
}

// TerminalOf returns an attempt's recording; attempt 0 means the latest
// attempt that has one.
func (s *Service) TerminalOf(ctx context.Context, runID string, attempt int64) (Terminal, error) {
	d, err := s.Get(ctx, runID)
	if err != nil {
		return Terminal{}, err
	}
	var removed bool
	if err := s.st.Read().QueryRowContext(ctx, `SELECT logs_deleted FROM runs WHERE id = ?`, d.ID).Scan(&removed); err != nil {
		return Terminal{}, err
	}
	if removed {
		return Terminal{}, apperr.New(apperr.CodeNotFound, "the screen recording was removed when the run's log retention ended")
	}
	entries, _ := os.ReadDir(filepath.Join(s.Dir(d.ID), "terminal"))
	var have []int64
	for _, e := range entries {
		if n, err := strconv.ParseInt(e.Name(), 10, 64); err == nil && e.IsDir() {
			have = append(have, n)
		}
	}
	slices.Sort(have)
	if attempt == 0 && len(have) > 0 {
		attempt = have[len(have)-1]
	}
	if !slices.Contains(have, attempt) {
		return Terminal{}, apperr.New(apperr.CodeNotFound, "no terminal recording for this attempt yet")
	}
	live := false
	for _, a := range d.Attempts {
		if a.Number == attempt && a.FinishedAt == nil {
			live = true
		}
	}
	return Terminal{Attempt: attempt, FS: os.DirFS(s.TerminalDir(d.ID, attempt)), Live: live, Key: TerminalKey(d.ID, attempt)}, nil
}

// WatchTerminal subscribes to an attempt's new records.
func (s *Service) WatchTerminal(key string) *recording.Viewer {
	return s.term.Hub.Subscribe(key, recording.DefaultViewerBuffer)
}

// closeEndedTerminals closes the recordings of attempts that ended without
// finishing, such as lost ones.
func (s *Service) closeEndedTerminals(ctx context.Context) {
	s.term.mu.Lock()
	keys := make([]string, 0, len(s.term.w))
	for k := range s.term.w {
		keys = append(keys, k)
	}
	s.term.mu.Unlock()
	for _, k := range keys {
		runID, n, _ := strings.Cut(k, "/")
		attempt, _ := strconv.ParseInt(n, 10, 64)
		var finished int64
		err := s.st.Read().QueryRowContext(ctx, `SELECT finished_at FROM run_attempts WHERE run_id = ? AND number = ?`, runID, attempt).Scan(&finished)
		if err == nil && finished == 0 {
			continue
		}
		s.closeTerminal(runID, attempt)
	}
}
