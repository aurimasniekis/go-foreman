package runner

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"github.com/aurimasniekis/go-x/term/recording"

	"github.com/aurimasniekis/go-foreman/internal/runtime"
)

// MaxTerminalBatch bounds the output of one GET /v1/terminal answer.
const MaxTerminalBatch = 2 << 20

// Terminal answers GET /v1/terminal: the recorded records after a sequence
// number, for the agent to ship.
type Terminal struct {
	Records []recording.Record `json:"records"`
	// More is set when the batch was cut short; ask again at once.
	More bool `json:"more,omitempty"`
}

// terminal reads the runtime's terminal recording incrementally. It
// remembers where closed segments end, so it reads only the newest ones.
type terminal struct {
	dir  string
	mu   sync.Mutex
	ends map[string]uint64
}

var errFull = errors.New("batch full")

func (t *terminal) after(after uint64, budget int) (Terminal, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	names, err := recording.Segments(os.DirFS(t.dir))
	if err != nil || len(names) == 0 {
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		return Terminal{Records: []recording.Record{}}, err
	}
	open := func(name string) (io.ReadCloser, error) { return os.Open(filepath.Join(t.dir, name)) } //nolint:gosec // a segment name the package listed
	start := 0
	for i, name := range names[:len(names)-1] {
		end, ok := t.ends[name]
		if !ok {
			f, err := open(name)
			if err != nil {
				return Terminal{}, err
			}
			seq, found, torn := recording.LastSeq(f)
			_ = f.Close()
			if !found || torn {
				break
			}
			t.ends[name], end = seq, seq
		}
		if end > after {
			break
		}
		start = i + 1
	}
	out := Terminal{Records: []recording.Record{}}
	size := 0
	_, err = recording.ScanSegments(names[start:], open, after, func(r recording.Record) error {
		out.Records = append(out.Records, r)
		size += len(r.Data) + 64
		if size >= budget {
			out.More = true
			return errFull
		}
		return nil
	})
	if errors.Is(err, errFull) {
		err = nil
	}
	return out, err
}

func (r *Runner) terminalHandler() http.HandlerFunc {
	t := &terminal{dir: filepath.Join(r.Dirs.State, runtime.TerminalDir), ends: map[string]uint64{}}
	return func(w http.ResponseWriter, q *http.Request) {
		after, err := strconv.ParseUint(q.URL.Query().Get("after"), 10, 64)
		if err != nil {
			http.Error(w, "after must be a number", http.StatusBadRequest)
			return
		}
		out, err := t.after(after, MaxTerminalBatch)
		if err != nil {
			r.Log.Warn("read the terminal recording", "error", err)
			http.Error(w, "the terminal recording cannot be read", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}
