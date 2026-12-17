package httpapi

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/aurimasniekis/go-x/apperr"
	"github.com/aurimasniekis/go-x/sse"
	"github.com/aurimasniekis/go-x/term/recording"
	"github.com/danielgtaylor/huma/v2"

	"github.com/aurimasniekis/go-foreman/internal/identity"
	"github.com/aurimasniekis/go-foreman/internal/runs"
)

// TailBytes is how much of the screen's output a new viewer gets first.
const TailBytes = 1 << 20

// TerminalStart is the first event of a terminal stream: what a fresh
// terminal needs before the records.
type TerminalStart struct {
	Attempt int64 `json:"attempt"`
	Cols    int   `json:"cols"`
	Rows    int   `json:"rows"`
	// Prelude restores the terminal modes in effect where the tail starts,
	// base64 like record output.
	Prelude []byte `json:"prelude,omitempty"`
	// Skipped is how much output came before the tail.
	Skipped int64 `json:"skipped"`
	Live    bool  `json:"live"`
	Gaps    int   `json:"gaps"`
}

// TerminalStream serves GET /runs/{run}/terminal/stream: the end of an
// attempt's screen, then its new output as it arrives, as server-sent
// events "start", "records" (a batch) and "end".
func TerminalStream(svc *runs.Service, guard func(*http.Request) sse.Guard, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		attempt, _ := strconv.ParseInt(r.URL.Query().Get("attempt"), 10, 64)
		t, err := svc.TerminalOf(ctx, r.PathValue("run"), attempt)
		if err != nil {
			_ = apperr.WriteProblem(w, r, err)
			return
		}
		// Subscribe before reading, so nothing falls between the two.
		var v *recording.Viewer
		if t.Live {
			v = svc.WatchTerminal(t.Key)
			defer v.Close()
		}
		tail, err := recording.Tail(t.FS, TailBytes)
		if err != nil {
			_ = apperr.WriteProblem(w, r, err)
			return
		}
		sw, err := sse.NewWriter(w)
		if err != nil {
			return
		}
		ctx, stop := context.WithCancel(ctx)
		defer stop()
		go func() {
			_ = guard(r).Run(ctx, sw)
			stop()
		}()
		go func() { _ = sw.Heartbeat(ctx, 15*time.Second) }()
		cols, rows := tail.Cols, tail.Rows
		for _, rec := range tail.Records {
			if cols == 0 && (rec.Kind == recording.KindOpen || rec.Kind == recording.KindSize) {
				cols, rows = rec.Cols, rec.Rows
			}
		}
		if err := sw.Event("start", "", TerminalStart{Attempt: t.Attempt, Cols: cols, Rows: rows, Prelude: tail.Prelude(),
			Skipped: tail.Skipped, Live: t.Live, Gaps: tail.Gaps}); err != nil {
			return
		}
		// Records at or below last were sent; the tail is not yet.
		var last uint64
		if len(tail.Records) > 0 {
			last = tail.Records[0].Seq - 1
		} else {
			last = tail.LastSeq
		}
		send := func(recs []recording.Record) bool {
			var out []recording.Record
			for _, rec := range recs {
				if rec.Seq > last {
					out = append(out, rec)
					last = rec.Seq
				}
			}
			return len(out) == 0 || sw.Event("records", strconv.FormatUint(last, 10), out) == nil
		}
		// catchUp reads what is stored after the last record sent.
		catchUp := func() bool {
			res, err := recording.Read(t.FS, last)
			if err != nil {
				log.Warn("terminal stream: read", "run", r.PathValue("run"), "error", err)
				return false
			}
			return send(res.Records)
		}
		if !send(tail.Records) {
			return
		}
		if v == nil {
			_ = sw.Event(sse.EndEvent, "", map[string]string{"reason": "finished"})
			return
		}
		batch := make([]recording.Record, 0, 64)
		for {
			select {
			case <-ctx.Done():
				return
			case rec, ok := <-v.C:
				if !ok {
					// The attempt ended: what is stored is all there is.
					if catchUp() {
						_ = sw.Event(sse.EndEvent, "", map[string]string{"reason": "finished"})
					}
					return
				}
				batch = append(batch[:0], rec)
				// Take what else is waiting, as one event.
			more:
				for len(batch) < 256 {
					select {
					case rec, ok := <-v.C:
						if !ok {
							break more
						}
						batch = append(batch, rec)
					default:
						break more
					}
				}
				if v.TakeLagged() {
					if !catchUp() {
						return
					}
					continue
				}
				if !send(batch) {
					return
				}
			}
		}
	})
}

// TerminalPage is a part of an attempt's screen recording.
type TerminalPage struct {
	Attempt int64              `json:"attempt"`
	Records []recording.Record `json:"records"`
	// LastSeq is the last record in the page; ask again after it.
	LastSeq uint64 `json:"last_seq"`
	More    bool   `json:"more" doc:"More records follow; ask again with after=last_seq"`
	Live    bool   `json:"live" doc:"The attempt may still add records"`
	Gaps    int    `json:"gaps"`
}

// maxPage bounds the output of one page of records.
const maxPage = 2 << 20

// AddTerminal declares reading the terminal recording of a run.
func AddTerminal(ops *Operations, svc *runs.Service) {
	Add(ops, huma.Operation{OperationID: "list-terminal-records", Method: http.MethodGet, Path: "/runs/{run}/terminal/records",
		Summary: "Read a run's screen recording", Tags: []string{"Runs"},
		Description: "The terminal output of an attempt, in pages of records, for replay. Output is base64. " +
			"GET /runs/{run}/terminal/stream follows it live, and /runs/{run}/terminal.cast downloads it for asciinema."}, Can(identity.RunsSensitive),
		func(ctx context.Context, in *struct {
			Run     string `path:"run"`
			Attempt int64  `query:"attempt" minimum:"0" doc:"The attempt's number; 0: the latest"`
			After   uint64 `query:"after" doc:"Records after this sequence number"`
		}) (*struct{ Body TerminalPage }, error) {
			t, err := svc.TerminalOf(ctx, in.Run, in.Attempt)
			if err != nil {
				return nil, err
			}
			page := TerminalPage{Attempt: t.Attempt, Records: []recording.Record{}, LastSeq: in.After, Live: t.Live}
			size := 0
			full := fmt.Errorf("full")
			res, err := recording.Scan(t.FS, in.After, func(rec recording.Record) error {
				if size >= maxPage {
					page.More = true
					return full
				}
				page.Records = append(page.Records, rec)
				page.LastSeq = rec.Seq
				size += len(rec.Data) + 64
				return nil
			})
			if err != nil && err != full { //nolint:errorlint // our own sentinel, returned as is
				return nil, err
			}
			page.Gaps = res.Gaps
			return &struct{ Body TerminalPage }{page}, nil
		})
}

// TerminalCast serves GET /runs/{run}/terminal.cast: the recording as an
// asciicast file.
func TerminalCast(svc *runs.Service) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempt, _ := strconv.ParseInt(r.URL.Query().Get("attempt"), 10, 64)
		t, err := svc.TerminalOf(r.Context(), r.PathValue("run"), attempt)
		if err != nil {
			_ = apperr.WriteProblem(w, r, err)
			return
		}
		res, err := recording.Read(t.FS, 0)
		if err != nil {
			_ = apperr.WriteProblem(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "application/x-asciicast")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="run-%s-attempt-%d.cast"`, r.PathValue("run"), t.Attempt))
		pr, pw := io.Pipe()
		go func() {
			pw.CloseWithError(recording.ExportAsciicast(pw, func(yield func(recording.Record) bool) {
				for _, rec := range res.Records {
					if !yield(rec) {
						return
					}
				}
			}, recording.AsciicastOptions{Title: "Foreman run " + r.PathValue("run"), TermType: "xterm-256color", IdleTimeLimit: 2}))
		}()
		_, _ = io.Copy(w, pr)
	})
}
