package runner

import (
	"crypto/rand"
	"os"
	"testing"

	"github.com/aurimasniekis/go-x/term/recording"
)

// The reader returns what is new, across segments, in bounded batches.
func TestTerminalAfter(t *testing.T) {
	dir := t.TempDir()
	w, err := recording.Open(dir, recording.WithSegmentLimits(4<<10, 0))
	if err != nil {
		t.Fatal(err)
	}
	add := func(r recording.Record) {
		t.Helper()
		if _, err := w.Add(r); err != nil {
			t.Fatal(err)
		}
	}
	add(recording.Record{Kind: recording.KindOpen, Cols: 120, Rows: 40})
	for range 30 {
		chunk := make([]byte, 1000)
		_, _ = rand.Read(chunk) // incompressible, so segments fill
		add(recording.Record{Kind: recording.KindOutput, Data: chunk})
		if err := w.Flush(); err != nil {
			t.Fatal(err)
		}
	}
	tr := &terminal{dir: dir, ends: map[string]uint64{}}
	got, err := tr.after(0, 1<<20)
	if err != nil || len(got.Records) != 31 || got.More || got.Records[0].Kind != recording.KindOpen {
		t.Fatalf("all: %d %v %v", len(got.Records), got.More, err)
	}
	if names, _ := recording.Segments(os.DirFS(dir)); len(names) < 3 {
		t.Fatalf("want several segments, got %v", names)
	}
	// A late start reads only the newest records.
	got, err = tr.after(25, 1<<20)
	if err != nil || len(got.Records) != 6 || got.Records[0].Seq != 26 {
		t.Fatalf("after 25: %+v %v", got, err)
	}
	// A small budget cuts the batch short.
	got, err = tr.after(0, 3000)
	if err != nil || !got.More || len(got.Records) == 0 || len(got.Records) > 4 {
		t.Fatalf("budget: %d %v %v", len(got.Records), got.More, err)
	}
	// Nothing new.
	if got, err = tr.after(31, 1<<20); err != nil || len(got.Records) != 0 {
		t.Fatalf("nothing new: %+v %v", got, err)
	}
	// A recording that does not exist yet is empty.
	empty := &terminal{dir: t.TempDir() + "/none", ends: map[string]uint64{}}
	if got, err = empty.after(0, 1<<20); err != nil || len(got.Records) != 0 {
		t.Fatalf("missing: %+v %v", got, err)
	}
}
