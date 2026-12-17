package httpapi

import (
	"context"
	"fmt"
	"mime"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/aurimasniekis/go-x/apperr"

	"github.com/aurimasniekis/go-foreman/internal/identity"
	"github.com/aurimasniekis/go-foreman/internal/runs"
)

// StateKindPath names a kind of what a task keeps.
type StateKindPath struct {
	ByKey
	Kind string `path:"kind" enum:"memory,storage"`
}

// StateVersionPath names one version.
type StateVersionPath struct {
	StateKindPath
	Version int64 `path:"version" minimum:"1"`
}

// AddTaskState declares what tasks keep between runs. Listing versions is a
// read of runs; their contents were written by runs and may hold anything,
// so reading them is sensitive.
func AddTaskState(ops *Operations, svc *runs.Service) {
	tags := []string{"Tasks"}
	Add(ops, huma.Operation{OperationID: "get-task-state", Method: http.MethodGet, Path: "/tasks/{task}/state", Summary: "What a task keeps between runs",
		Description: "The versions of the task's memory and storage, newest first. The next run starts from the newest; the newest " +
			strconv.Itoa(runs.KeepVersions) + " are kept.", Tags: tags}, Can(identity.RunsRead),
		func(ctx context.Context, in *ByKey) (*struct{ Body runs.TaskState }, error) {
			st, err := svc.State(ctx, in.Key)
			return &struct{ Body runs.TaskState }{st}, err
		})
	Add(ops, huma.Operation{OperationID: "list-task-state-files", Method: http.MethodGet, Path: "/tasks/{task}/state/{kind}/versions/{version}/files",
		Summary: "List the files of a version", Description: "Read one with .../files/{path}, as plain text, or download the whole version.", Tags: tags},
		Can(identity.RunsSensitive),
		func(ctx context.Context, in *StateVersionPath) (*List[runs.StateFile], error) {
			files, err := svc.StateFiles(ctx, in.Key, in.Kind, in.Version)
			return listOf(files), err
		})
	Add(ops, huma.Operation{OperationID: "restore-task-state", Method: http.MethodPost, Path: "/tasks/{task}/state/{kind}/versions/{version}/restore",
		Summary: "Restore a version", Description: "Copies the version as the newest, which the next run starts from. A run that is going keeps nothing.", Tags: tags},
		Can(identity.TasksWrite),
		func(ctx context.Context, in *StateVersionPath) (*struct{ Body runs.StateVersion }, error) {
			v, err := svc.RestoreStateVersion(ctx, in.Key, in.Kind, in.Version)
			return &struct{ Body runs.StateVersion }{v}, err
		})
	Add(ops, huma.Operation{OperationID: "clear-task-state", Method: http.MethodDelete, Path: "/tasks/{task}/state/{kind}",
		Summary: "Clear what a task keeps", Description: "Removes every version of the task's memory or storage. The next run starts empty; a run that is going keeps nothing.",
		Tags: tags}, Can(identity.TasksWrite),
		func(ctx context.Context, in *StateKindPath) (*struct{}, error) {
			return nil, svc.ClearState(ctx, in.Key, in.Kind)
		})
}

func stateVersion(r *http.Request) (int64, error) {
	v, err := strconv.ParseInt(r.PathValue("version"), 10, 64)
	if err != nil || v < 1 {
		return 0, apperr.New(apperr.CodeInvalid, "the version must be a positive number")
	}
	return v, nil
}

// untrusted sets the headers of content a run wrote: never sniffed,
// rendered or run.
func untrusted(w http.ResponseWriter) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("Cache-Control", "private, no-cache")
}

// StateFileContent serves one text file of a version as plain text. Binary
// files and files over 1 MB are refused; they are in the download.
func StateFileContent(svc *runs.Service) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		version, err := stateVersion(r)
		if err != nil {
			_ = apperr.WriteProblem(w, r, err)
			return
		}
		name := r.PathValue("path")
		_, body, err := svc.StateFileText(r.Context(), r.PathValue("task"), r.PathValue("kind"), version, name)
		if err != nil {
			_ = apperr.WriteProblem(w, r, err)
			return
		}
		untrusted(w)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": baseName(name)}))
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write(body) //nolint:gosec // plain text, never sniffed, in a sandbox
	})
}

// StateDownload serves a whole version, as an attachment.
func StateDownload(svc *runs.Service) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		version, err := stateVersion(r)
		if err != nil {
			_ = apperr.WriteProblem(w, r, err)
			return
		}
		kind := r.PathValue("kind")
		t, v, f, err := svc.OpenStateVersion(r.Context(), r.PathValue("task"), kind, version)
		if err != nil {
			_ = apperr.WriteProblem(w, r, err)
			return
		}
		defer func() { _ = f.Close() }()
		untrusted(w)
		w.Header().Set("Content-Type", "application/zstd")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": fmt.Sprintf("%s-%s-v%d.tar.zst", t.Slug, kind, v.Version)}))
		w.Header().Set("ETag", `"`+v.SHA256+`"`)
		http.ServeContent(w, r, "", v.CreatedAt, f)
	})
}

func baseName(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return p[i+1:]
		}
	}
	return p
}
