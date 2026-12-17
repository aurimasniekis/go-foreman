package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/aurimasniekis/go-x/humakit"

	"github.com/aurimasniekis/go-foreman/internal/identity"
	"github.com/aurimasniekis/go-foreman/internal/images"
	"github.com/aurimasniekis/go-foreman/internal/settings"
	"github.com/aurimasniekis/go-foreman/internal/store"
)

// AddImages declares the approved images.
func AddImages(ops *Operations, imgs *images.Service) {
	read, manage, tags := Can(identity.SettingsRead), Can(identity.SettingsManage), []string{"Images"}
	Add(ops, huma.Operation{OperationID: "list-images", Method: http.MethodGet, Path: "/images", Summary: "List approved images", Tags: tags}, read,
		func(ctx context.Context, _ *struct{}) (*List[images.Image], error) {
			items, err := imgs.List(ctx)
			return listOf(items), err
		})
	Add(ops, huma.Operation{OperationID: "create-image", Method: http.MethodPost, Path: "/images", Summary: "Approve an image", Tags: tags, DefaultStatus: http.StatusCreated}, manage,
		func(ctx context.Context, in *struct{ Body images.Input }) (*Versioned[images.Image], error) {
			return versioned(imgs.Create(ctx, in.Body))
		})
	Add(ops, huma.Operation{OperationID: "get-image", Method: http.MethodGet, Path: "/images/{id}", Summary: "Get an approved image", Tags: tags}, read,
		func(ctx context.Context, in *ByID) (*Versioned[images.Image], error) {
			return versioned(imgs.Get(ctx, in.ID))
		})
	Add(ops, huma.Operation{OperationID: "update-image", Method: http.MethodPut, Path: "/images/{id}", Summary: "Change an approved image", Tags: tags}, manage,
		func(ctx context.Context, in *struct {
			ByID
			humakit.IfMatchInput
			Body images.Input
		}) (*Versioned[images.Image], error) {
			return versioned(imgs.Update(ctx, in.ID, in.Body, matches[images.Image](in.IfMatchInput)))
		})
	Add(ops, huma.Operation{OperationID: "delete-image", Method: http.MethodDelete, Path: "/images/{id}", Summary: "Remove an approved image", Tags: tags}, manage,
		func(ctx context.Context, in *ByID) (*struct{}, error) { return nil, imgs.Delete(ctx, in.ID) })
}

// addSection declares reading and replacing one settings section.
func addSection[T settings.Section](ops *Operations, st *store.Store, path, summary string) {
	read, manage, tags := Can(identity.SettingsRead), Can(identity.SettingsManage), []string{"Settings"}
	Add(ops, huma.Operation{OperationID: "get-settings-" + path, Method: http.MethodGet, Path: "/settings/" + path, Summary: "Get " + summary, Tags: tags}, read,
		func(ctx context.Context, _ *struct{}) (*Versioned[T], error) {
			return versioned(settings.Get[T](ctx, st.Read()))
		})
	Add(ops, huma.Operation{OperationID: "update-settings-" + path, Method: http.MethodPut, Path: "/settings/" + path, Summary: "Change " + summary, Tags: tags}, manage,
		func(ctx context.Context, in *struct {
			humakit.IfMatchInput
			Body T
		}) (*Versioned[T], error) {
			return versioned(settings.Put(ctx, st, in.Body, matches[T](in.IfMatchInput)))
		})
}

// AddSettings declares the settings sections.
func AddSettings(ops *Operations, st *store.Store) {
	addSection[settings.General](ops, st, "general", "general settings")
	addSection[settings.Containers](ops, st, "containers", "the container policy")
	addSection[settings.Runs](ops, st, "runs", "run defaults")
	addSection[settings.Retention](ops, st, "retention", "retention defaults")
	addSection[settings.Pulse](ops, st, "pulse", "the Pulse connection")
}
