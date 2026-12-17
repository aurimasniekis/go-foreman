package app_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/spec"
)

// brokenReader gives n bytes, then fails, as a dropped connection would.
type brokenReader struct {
	r io.Reader
	n int
}

func (b *brokenReader) Read(p []byte) (int, error) {
	if b.n <= 0 {
		return 0, errors.New("the connection dropped")
	}
	if len(p) > b.n {
		p = p[:b.n]
	}
	n, err := b.r.Read(p)
	b.n -= n
	return n, err
}

// An upload cut off midway keeps what arrived; the agent asks how much and
// sends the rest, and the file is stored whole once its checksum matches.
func TestUploadResumes(t *testing.T) {
	r := newRig(t, nil)
	run := r.start(t)
	a := r.sync(t)[0]
	content := bytes.Repeat([]byte("0123456789abcdef"), 64<<10) // 1 MiB
	sum := sha256.Sum256(content)
	f := spec.File{Name: "data/big.bin", Kind: "file", Size: int64(len(content)), SHA256: hex.EncodeToString(sum[:])}
	url := r.s.URL + agentapi.Prefix + "/attempts/" + a.AttemptID + "/files/result/data/big.bin"
	head := func() int64 {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodHead, url, nil)
		req.Header.Set("Authorization", "Bearer "+r.agent.Token)
		req.Header.Set(agentapi.HeaderSHA256, f.SHA256)
		req.Header.Set(agentapi.HeaderSize, strconv.FormatInt(f.Size, 10))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		n, _ := strconv.ParseInt(res.Header.Get(agentapi.HeaderOffset), 10, 64)
		return n
	}

	// The first try breaks after 300 KiB.
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPut, url, &brokenReader{r: bytes.NewReader(content), n: 300 << 10})
	req.ContentLength = f.Size
	req.Header.Set("Authorization", "Bearer "+r.agent.Token)
	req.Header.Set(agentapi.HeaderSHA256, f.SHA256)
	if res, err := http.DefaultClient.Do(req); err == nil {
		_ = res.Body.Close()
		t.Fatalf("the broken upload was answered %d", res.StatusCode)
	}
	var have int64
	for deadline := time.Now().Add(5 * time.Second); have == 0 && time.Now().Before(deadline); have = head() {
		time.Sleep(20 * time.Millisecond)
	}
	if have <= 0 || have > 300<<10 {
		t.Fatalf("the server holds %d bytes", have)
	}

	// A part from the wrong place is refused with where to go on.
	req, _ = http.NewRequestWithContext(t.Context(), http.MethodPut, url, bytes.NewReader(content[10:]))
	req.Header.Set("Authorization", "Bearer "+r.agent.Token)
	req.Header.Set(agentapi.HeaderSHA256, f.SHA256)
	req.Header.Set(agentapi.HeaderSize, strconv.FormatInt(f.Size, 10))
	req.Header.Set(agentapi.HeaderOffset, "10")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusConflict || res.Header.Get(agentapi.HeaderOffset) != strconv.FormatInt(have, 10) {
		t.Fatalf("%d %s", res.StatusCode, res.Header.Get(agentapi.HeaderOffset))
	}

	var from int64 = -1
	err = r.agent.Resume(t.Context(), a.AttemptID, runs.CategoryResult, f, func(off int64) (io.ReadCloser, error) {
		from = off
		return io.NopCloser(bytes.NewReader(content[off:])), nil
	})
	if err != nil || from != have {
		t.Fatalf("resumed from %d, not %d: %v", from, have, err)
	}
	d := r.run(t, run.ID)
	var stored *runs.Artifact
	for i := range d.Artifacts {
		if d.Artifacts[i].Name == f.Name {
			stored = &d.Artifacts[i]
		}
	}
	if stored == nil || stored.Size != f.Size || stored.SHA256 != f.SHA256 {
		t.Fatalf("%+v", d.Artifacts)
	}
	got := r.admin.Do(t.Context(), "GET", "/api/v1/runs/"+run.ID+"/artifacts/"+stored.ID+"/content", nil, nil)
	b, _ := io.ReadAll(got.Body)
	_ = got.Body.Close()
	if !bytes.Equal(b, content) {
		t.Fatalf("the stored file differs: %d bytes", len(b))
	}

	// A file whose parts add up to other bytes than announced is refused.
	bad := f
	bad.Name = "bad.bin"
	err = r.agent.Resume(t.Context(), a.AttemptID, runs.CategoryResult, bad, func(off int64) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(bytes.Repeat([]byte("x"), int(f.Size-off)))), nil
	})
	if err == nil {
		t.Fatal("a file with the wrong checksum was kept")
	}
}
