package app_test

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aurimasniekis/go-foreman/internal/agentapi"
	"github.com/aurimasniekis/go-foreman/internal/runs"
	"github.com/aurimasniekis/go-foreman/internal/spec"
	"github.com/aurimasniekis/go-foreman/internal/tarball"
)

// stateArchive makes a tar.zst of files, as a runner would.
func stateArchive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw, err := tarball.NewZstdWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(zw)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(tw, body)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sendState(t *testing.T, r *rig, attemptID, kind string, archive []byte) {
	t.Helper()
	sum := sha256.Sum256(archive)
	f := spec.File{Name: kind + ".tar.zst", Kind: "archive", MediaType: "application/zstd", Size: int64(len(archive)), SHA256: hex.EncodeToString(sum[:])}
	if err := r.agent.Upload(t.Context(), attemptID, kind, f, bytes.NewReader(archive)); err != nil {
		t.Fatal(err)
	}
}

// keepingTask is the rig's task, keeping memory and storage.
func keepingTask(save string) map[string]any {
	keep := map[string]any{"memory": true, "storage": true}
	if save != "" {
		keep["save"] = save
	}
	return map[string]any{
		"name": "Parse feed", "prompt": "Read {{ input.url }}.",
		"input_schema": map[string]any{"type": "object", "properties": map[string]any{"url": map[string]any{"type": "string"}}, "required": []string{"url"}},
		"result":       map[string]any{"type": "none"},
		"persistence":  keep,
	}
}

// runOnce starts a run, has the agent send archives and finish it.
func (r *rig) runOnce(t *testing.T, state string, archives map[string][]byte) (runs.Run, runs.Assignment) {
	t.Helper()
	run := r.start(t)
	as := r.sync(t)
	if len(as) != 1 {
		t.Fatalf("%+v", as)
	}
	for kind, b := range archives {
		sendState(t, r, as[0].AttemptID, kind, b)
	}
	if _, err := r.agent.Finish(t.Context(), as[0].AttemptID, spec.Outcome{State: state, Message: "scripted"}); err != nil {
		t.Fatal(err)
	}
	return run, as[0]
}

func (r *rig) logs(t *testing.T, runID string) string {
	t.Helper()
	var page runs.EventPage
	r.admin.Want(http.StatusOK, "GET", "/api/v1/runs/"+runID+"/events", nil, &page)
	var b strings.Builder
	for _, e := range page.Items {
		b.Write(e.Payload)
		b.WriteByte('\n')
	}
	return b.String()
}

func (r *rig) state(t *testing.T) runs.TaskState {
	t.Helper()
	var st runs.TaskState
	r.admin.Want(http.StatusOK, "GET", "/api/v1/tasks/parse-feed/state", nil, &st)
	return st
}

// Memory and storage go from one run to the next through the server: a
// succeeded run leaves a version, the next run starts from it, and only the
// newest version can be replaced.
func TestTaskStatePersists(t *testing.T) {
	r := newRig(t, keepingTask(""))
	ctx := t.Context()
	memory := stateArchive(t, map[string]string{"MEMORY.md": "- The feed lives at hnrss.org.\n"})
	storage := stateArchive(t, map[string]string{"note.txt": "left by run 1\n", "data/blob.bin": "\x00\x01\x02binary"})

	// Run 1 starts from nothing and leaves version 1 of each.
	run1 := r.start(t)
	a1 := r.sync(t)[0]
	if a1.State[spec.StateMemory] != 0 || a1.State[spec.StateStorage] != 0 || len(a1.State) != 2 ||
		a1.Run.Persistence.Save != spec.SaveSuccess || a1.Run.Persistence.StorageMB != spec.StorageDefaultMB {
		t.Fatalf("state %v, persistence %+v", a1.State, a1.Run.Persistence)
	}
	if !strings.Contains(a1.Run.Harness, "`/storage`") || !strings.Contains(a1.Run.Harness, "`/memory`") {
		t.Errorf("the harness does not mention the kept directories:\n%s", a1.Run.Harness)
	}
	if _, err := r.agent.State(ctx, a1.AttemptID, spec.StateMemory); err == nil {
		t.Error("an attempt without a base version downloaded one")
	}
	sendState(t, r, a1.AttemptID, spec.StateMemory, memory)
	sendState(t, r, a1.AttemptID, spec.StateStorage, storage)
	if _, err := r.agent.Finish(ctx, a1.AttemptID, spec.Outcome{State: spec.StateSucceeded}); err != nil {
		t.Fatal(err)
	}
	st := r.state(t)
	if st.Memory.Newest != 1 || st.Storage.Newest != 1 || !st.Memory.Enabled || len(st.Storage.Versions) != 1 {
		t.Fatalf("%+v", st)
	}
	if v := st.Storage.Versions[0]; v.Files != 2 || v.RunID != run1.ID || v.RunNumber != 1 || v.Format != spec.StateFormat || v.Size != int64(len(storage)) {
		t.Errorf("%+v", v)
	}
	if logs := r.logs(t, run1.ID); !strings.Contains(logs, "Kept the memory as version 1") || !strings.Contains(logs, "Kept the storage as version 1") {
		t.Errorf("events: %s", logs)
	}

	// Run 2 starts from version 1, downloads exactly what run 1 left, and,
	// as it fails, keeps nothing.
	run2 := r.start(t)
	a2 := r.sync(t)[0]
	if a2.State[spec.StateMemory] != 1 || a2.State[spec.StateStorage] != 1 {
		t.Fatalf("%v", a2.State)
	}
	body, err := r.agent.State(ctx, a2.AttemptID, spec.StateStorage)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(body)
	_ = body.Close()
	if !bytes.Equal(got, storage) {
		t.Fatalf("downloaded %d bytes, not the %d run 1 left", len(got), len(storage))
	}
	var created struct{ Token string }
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/agents", map[string]any{"name": "docker-2", "max_runs": 2, "enabled": true}, &created)
	other := &agentapi.Client{Base: r.s.URL, Token: created.Token, HTTP: http.DefaultClient}
	if _, err := other.State(ctx, a2.AttemptID, spec.StateStorage); err == nil {
		t.Error("another agent downloaded the attempt's state")
	}
	sendState(t, r, a2.AttemptID, spec.StateMemory, stateArchive(t, map[string]string{"MEMORY.md": "- run 2\n"}))
	if _, err := r.agent.Finish(ctx, a2.AttemptID, spec.Outcome{State: spec.StateFailed, Code: spec.CodeTaskFailed, Message: "no"}); err != nil {
		t.Fatal(err)
	}
	if st := r.state(t); st.Memory.Newest != 1 {
		t.Fatalf("a failed run was kept: %+v", st.Memory)
	}
	if logs := r.logs(t, run2.ID); !strings.Contains(logs, "The memory was not kept: the run ended failed") {
		t.Errorf("events: %s", logs)
	}

	// With save=always a failed run is kept too; what the agent could not
	// send is explained.
	var task struct{ Spec map[string]any }
	etag := r.admin.Want(http.StatusOK, "GET", "/api/v1/tasks/parse-feed", nil, &task).Get("ETag")
	r.admin.Want(http.StatusOK, "PUT", "/api/v1/tasks/parse-feed", map[string]any{"slug": "parse-feed", "enabled": true, "spec": keepingTask("always")},
		nil, http.Header{"If-Match": {etag}})
	run3 := r.start(t)
	a3 := r.sync(t)[0]
	sendState(t, r, a3.AttemptID, spec.StateMemory, stateArchive(t, map[string]string{"MEMORY.md": "- run 3\n"}))
	_, err = r.agent.End(ctx, a3.AttemptID, agentapi.FinishRequest{Outcome: spec.Outcome{State: spec.StateFailed, Code: spec.CodeTaskFailed, Message: "no"},
		StateProblems: map[string]string{spec.StateStorage: "/storage holds more than its limit of 256 MB and 100000 files"}})
	if err != nil {
		t.Fatal(err)
	}
	if st := r.state(t); st.Memory.Newest != 2 || st.Storage.Newest != 1 {
		t.Fatalf("memory %d, storage %d", st.Memory.Newest, st.Storage.Newest)
	}
	if logs := r.logs(t, run3.ID); !strings.Contains(logs, "The storage was not kept: /storage holds more than its limit") {
		t.Errorf("events: %s", logs)
	}

	// A run whose base was replaced meanwhile keeps nothing: a restore made
	// version 3 while run 4 worked from version 2.
	run4 := r.start(t)
	a4 := r.sync(t)[0]
	if a4.State[spec.StateMemory] != 2 {
		t.Fatalf("%v", a4.State)
	}
	var restored runs.StateVersion
	r.admin.Want(http.StatusOK, "POST", "/api/v1/tasks/parse-feed/state/memory/versions/1/restore", nil, &restored)
	if restored.Version != 3 || restored.RestoredFrom != 1 || restored.SHA256 != r.state(t).Memory.Versions[2].SHA256 {
		t.Fatalf("%+v", restored)
	}
	sendState(t, r, a4.AttemptID, spec.StateMemory, stateArchive(t, map[string]string{"MEMORY.md": "- run 4\n"}))
	if _, err := r.agent.Finish(ctx, a4.AttemptID, spec.Outcome{State: spec.StateSucceeded}); err != nil {
		t.Fatal(err)
	}
	if st := r.state(t); st.Memory.Newest != 3 {
		t.Fatalf("a stale run replaced the newest version: %+v", st.Memory)
	}
	if logs := r.logs(t, run4.ID); !strings.Contains(logs, "the run started from version 2, but version 3 was saved since") {
		t.Errorf("events: %s", logs)
	}

	// A cancelled run never keeps anything.
	run5 := r.start(t)
	a5 := r.sync(t)[0]
	r.admin.Want(http.StatusOK, "POST", "/api/v1/runs/"+run5.ID+"/cancel", nil, nil)
	sendState(t, r, a5.AttemptID, spec.StateMemory, stateArchive(t, map[string]string{"MEMORY.md": "- run 5\n"}))
	if _, err := r.agent.Finish(ctx, a5.AttemptID, spec.Outcome{State: spec.StateCancelled}); err != nil {
		t.Fatal(err)
	}
	if st := r.state(t); st.Memory.Newest != 3 {
		t.Fatalf("a cancelled run was kept: %+v", st.Memory)
	}
	if logs := r.logs(t, run5.ID); !strings.Contains(logs, "cancelled runs never keep it") {
		t.Errorf("events: %s", logs)
	}

	// An archive with a link is not kept.
	var buf bytes.Buffer
	zw, _ := tarball.NewZstdWriter(&buf)
	tw := tar.NewWriter(zw)
	_ = tw.WriteHeader(&tar.Header{Name: "escape", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"})
	_ = tw.Close()
	_ = zw.Close()
	run6, _ := r.runOnce(t, spec.StateSucceeded, map[string][]byte{spec.StateStorage: buf.Bytes(), spec.StateMemory: memory})
	if st := r.state(t); st.Storage.Newest != 1 || st.Memory.Newest != 4 {
		t.Fatalf("storage %d, memory %d", st.Storage.Newest, st.Memory.Newest)
	}
	if logs := r.logs(t, run6.ID); !strings.Contains(logs, "The storage was not kept: its archive cannot be used") {
		t.Errorf("events: %s", logs)
	}
}

// Versions can be browsed, downloaded, restored and cleared, and only
// runs:sensitive may see their contents.
func TestTaskStateEndpoints(t *testing.T) {
	r := newRig(t, keepingTask(""))
	memory := stateArchive(t, map[string]string{"MEMORY.md": "# Memory\n\n<script>alert(1)</script>\n"})
	storage := stateArchive(t, map[string]string{"note.txt": "hello\n", "blob.bin": "\x00\x01\x02", "big.txt": strings.Repeat("x", 1<<20+1)})
	r.runOnce(t, spec.StateSucceeded, map[string][]byte{spec.StateMemory: memory, spec.StateStorage: storage})
	ctx := t.Context()

	var files struct{ Items []runs.StateFile }
	r.admin.Want(http.StatusOK, "GET", "/api/v1/tasks/parse-feed/state/storage/versions/1/files", nil, &files)
	if len(files.Items) != 3 {
		t.Fatalf("%+v", files)
	}
	res := r.admin.Do(ctx, "GET", "/api/v1/tasks/parse-feed/state/memory/versions/1/files/MEMORY.md", nil, nil)
	b, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK || string(b) != "# Memory\n\n<script>alert(1)</script>\n" || res.Header.Get("Content-Type") != "text/plain; charset=utf-8" ||
		res.Header.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(res.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("%d %q %v", res.StatusCode, b, res.Header)
	}
	for _, name := range []string{"blob.bin", "big.txt", "missing.txt", "../note.txt"} {
		res := r.admin.Do(ctx, "GET", "/api/v1/tasks/parse-feed/state/storage/versions/1/files/"+name, nil, nil)
		_ = res.Body.Close()
		if res.StatusCode < 400 || res.StatusCode >= 500 {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	res = r.admin.Do(ctx, "GET", "/api/v1/tasks/parse-feed/state/memory/versions/1/download", nil, nil)
	b, _ = io.ReadAll(res.Body)
	_ = res.Body.Close()
	if !bytes.Equal(b, memory) || res.Header.Get("Content-Type") != "application/zstd" ||
		res.Header.Get("Content-Disposition") != `attachment; filename=parse-feed-memory-v1.tar.zst` {
		t.Errorf("%d bytes, %v", len(b), res.Header)
	}

	// A viewer sees that versions exist, not what they hold.
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/users", map[string]any{"username": "vic", "roles": []string{"viewer"}, "password": "a-long-password-1"}, nil)
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/users", map[string]any{"username": "ola", "roles": []string{"operator"}, "password": "a-long-password-1"}, nil)
	viewer, operator := r.s.SignIn("vic", "a-long-password-1"), r.s.SignIn("ola", "a-long-password-1")
	var st runs.TaskState
	viewer.Want(http.StatusOK, "GET", "/api/v1/tasks/parse-feed/state", nil, &st)
	if st.Memory.Newest != 1 {
		t.Errorf("%+v", st)
	}
	for _, p := range []string{"files", "files/MEMORY.md", "download"} {
		viewer.Want(http.StatusForbidden, "GET", "/api/v1/tasks/parse-feed/state/memory/versions/1/"+p, nil, nil)
		operator.Want(http.StatusOK, "GET", "/api/v1/tasks/parse-feed/state/memory/versions/1/"+p, nil, nil)
	}
	operator.Want(http.StatusForbidden, "POST", "/api/v1/tasks/parse-feed/state/memory/versions/1/restore", nil, nil)
	operator.Want(http.StatusForbidden, "DELETE", "/api/v1/tasks/parse-feed/state/memory", nil, nil)
	r.s.Anonymous().Want(http.StatusUnauthorized, "GET", "/api/v1/tasks/parse-feed/state/memory/versions/1/download", nil, nil)

	// Only the newest versions are kept.
	for range runs.KeepVersions + 2 {
		st = r.state(t)
		r.admin.Want(http.StatusOK, "POST", "/api/v1/tasks/parse-feed/state/memory/versions/"+strconv.FormatInt(st.Memory.Newest, 10)+"/restore", nil, nil)
	}
	r.admin.Want(http.StatusOK, "GET", "/api/v1/tasks/parse-feed/state", nil, &st)
	if len(st.Memory.Versions) != runs.KeepVersions || st.Memory.Versions[len(st.Memory.Versions)-1].Version == 1 {
		t.Fatalf("%d versions, oldest %d", len(st.Memory.Versions), st.Memory.Versions[len(st.Memory.Versions)-1].Version)
	}
	r.admin.Want(http.StatusNotFound, "GET", "/api/v1/tasks/parse-feed/state/memory/versions/1/download", nil, nil)

	// Clearing removes every version; the next run starts empty and numbers
	// go on.
	newest := st.Memory.Newest
	r.admin.Want(http.StatusNoContent, "DELETE", "/api/v1/tasks/parse-feed/state/memory", nil, nil)
	r.admin.Want(http.StatusOK, "GET", "/api/v1/tasks/parse-feed/state", nil, &st)
	if len(st.Memory.Versions) != 0 || st.Memory.Newest != 0 || st.Storage.Newest != 1 {
		t.Fatalf("%+v", st)
	}
	_, a := r.runOnce(t, spec.StateSucceeded, map[string][]byte{spec.StateMemory: memory})
	if a.State[spec.StateMemory] != 0 || a.State[spec.StateStorage] != 1 {
		t.Errorf("%v", a.State)
	}
	if st := r.state(t); st.Memory.Newest != newest+1 {
		t.Errorf("version %d after %d", st.Memory.Newest, newest)
	}
}

// What a task keeps has one writer: such a task runs one run at a time, and
// its limits are checked.
func TestTaskStateValidation(t *testing.T) {
	r := newRig(t, nil)
	for name, tc := range map[string]struct {
		persistence, concurrency map[string]any
		field                    string
	}{
		"parallel":      {map[string]any{"memory": true}, map[string]any{"overlap": "parallel"}, "spec.concurrency.overlap"},
		"two at once":   {map[string]any{"storage": true}, map[string]any{"max_runs": 2}, "spec.concurrency.max_runs"},
		"save":          {map[string]any{"memory": true, "save": "sometimes"}, nil, "spec.persistence.save"},
		"size":          {map[string]any{"storage": true, "storage_mb": 4096}, nil, "spec.persistence.storage_mb"},
		"size alone":    {map[string]any{"memory": true, "storage_mb": 10}, nil, "spec.persistence.storage_mb"},
		"save, nothing": {map[string]any{"save": "always"}, nil, "spec.persistence.save"},
	} {
		t.Run(name, func(t *testing.T) {
			body := keepingTask("")
			body["persistence"] = tc.persistence
			if tc.concurrency != nil {
				body["concurrency"] = tc.concurrency
			}
			var problem struct {
				Errors []struct{ Field string } `json:"errors"`
			}
			res := r.admin.Do(t.Context(), "POST", "/api/v1/tasks", map[string]any{"slug": "keeps", "enabled": true, "spec": body}, nil)
			defer func() { _ = res.Body.Close() }()
			b, _ := io.ReadAll(res.Body)
			_ = json.Unmarshal(b, &problem)
			found := false
			for _, e := range problem.Errors {
				found = found || strings.HasSuffix(e.Field, tc.field)
			}
			if res.StatusCode != http.StatusUnprocessableEntity || !found {
				t.Errorf("%d %s", res.StatusCode, b)
			}
		})
	}
	body := keepingTask("always")
	body["persistence"].(map[string]any)["storage_mb"] = 64
	body["concurrency"] = map[string]any{"overlap": "replace"}
	r.admin.Want(http.StatusCreated, "POST", "/api/v1/tasks", map[string]any{"slug": "keeps", "enabled": true, "spec": body}, nil)
}

// An attempt that is lost keeps nothing: what it sent of its memory and
// storage, half-sent parts included, is removed.
func TestLostAttemptDropsState(t *testing.T) {
	r := newRig(t, keepingTask(""))
	run := r.start(t)
	r.s.Runs.Lease = time.Millisecond
	a := r.sync(t)[0]
	sendState(t, r, a.AttemptID, spec.StateMemory, stateArchive(t, map[string]string{"MEMORY.md": "- lost\n"}))
	attempt := filepath.Join(r.s.Runs.Dir(run.ID), "attempts", a.AttemptID)
	if _, err := os.Stat(filepath.Join(attempt, spec.StateMemory)); err != nil {
		t.Fatalf("the memory upload is not where it is looked for: %v", err)
	}
	// What an upload cut off leaves behind.
	if err := os.MkdirAll(filepath.Join(attempt, spec.StateStorage), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(attempt, spec.StateStorage, ".partial-0123"), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	if err := r.s.Runs.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{spec.StateMemory, spec.StateStorage} {
		if _, err := os.Stat(filepath.Join(attempt, kind)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s of the lost attempt is still there: %v", kind, err)
		}
	}
	if st := r.state(t); st.Memory.Newest != 0 || st.Storage.Newest != 0 {
		t.Fatalf("a lost attempt saved: %+v", st)
	}
}
