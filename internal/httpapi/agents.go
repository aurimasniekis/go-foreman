package httpapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/aurimasniekis/go-x/humakit"

	"github.com/aurimasniekis/go-foreman/internal/agents"
	"github.com/aurimasniekis/go-foreman/internal/credentials"
	"github.com/aurimasniekis/go-foreman/internal/identity"
)

// AddAgents declares the execution agents.
func AddAgents(ops *Operations, svc *agents.Service, serverURL string) {
	read, manage, tags := Can(identity.AgentsRead), Can(identity.AgentsManage), []string{"Agents"}
	Add(ops, huma.Operation{OperationID: "list-agents", Method: http.MethodGet, Path: "/agents", Summary: "List execution agents", Tags: tags}, read,
		func(ctx context.Context, _ *struct{}) (*List[agents.Agent], error) {
			items, err := svc.List(ctx)
			return listOf(items), err
		})
	Add(ops, huma.Operation{OperationID: "get-agent", Method: http.MethodGet, Path: "/agents/{id}", Summary: "Get an execution agent", Tags: tags}, read,
		func(ctx context.Context, in *ByID) (*Versioned[agents.Agent], error) {
			return versioned(svc.Get(ctx, in.ID))
		})
	Add(ops, huma.Operation{OperationID: "create-agent", Method: http.MethodPost, Path: "/agents", Summary: "Add an execution agent",
		Description: "Returns the token foreman-agent signs in with. It is shown only in this answer.", Tags: tags, DefaultStatus: http.StatusCreated}, manage,
		func(ctx context.Context, in *struct{ Body agents.Input }) (*struct{ Body agents.Created }, error) {
			c, err := svc.Create(ctx, in.Body)
			c.ServerURL = serverURL
			return &struct{ Body agents.Created }{c}, err
		})
	Add(ops, huma.Operation{OperationID: "update-agent", Method: http.MethodPut, Path: "/agents/{id}", Summary: "Change an execution agent",
		Description: "A disabled or draining agent finishes its runs and takes no new ones.", Tags: tags}, manage,
		func(ctx context.Context, in *struct {
			ByID
			humakit.IfMatchInput
			Body agents.Input
		}) (*Versioned[agents.Agent], error) {
			return versioned(svc.Update(ctx, in.ID, in.Body, matches[agents.Agent](in.IfMatchInput)))
		})
	Add(ops, huma.Operation{OperationID: "rotate-agent-token", Method: http.MethodPost, Path: "/agents/{id}/rotate-token", Summary: "Replace an agent's token",
		Description: "The old token stops working at once.", Tags: tags}, manage,
		func(ctx context.Context, in *ByID) (*struct{ Body agents.Created }, error) {
			c, err := svc.Rotate(ctx, in.ID)
			c.ServerURL = serverURL
			return &struct{ Body agents.Created }{c}, err
		})
	Add(ops, huma.Operation{OperationID: "delete-agent", Method: http.MethodDelete, Path: "/agents/{id}", Summary: "Remove an execution agent",
		Description: "Its runs are lost once their leases end.", Tags: tags}, manage,
		func(ctx context.Context, in *ByID) (*struct{}, error) { return nil, svc.Delete(ctx, in.ID) })
}

// AddCredentials declares the provider credentials.
func AddCredentials(ops *Operations, svc *credentials.Service) {
	read, manage, tags := Can(identity.CredentialsRead), Can(identity.CredentialsManage), []string{"Credentials"}
	Add(ops, huma.Operation{OperationID: "list-credentials", Method: http.MethodGet, Path: "/credentials", Summary: "List provider credentials",
		Description: "Secrets are never returned; a hint shows their end.", Tags: tags}, read,
		func(ctx context.Context, _ *struct{}) (*List[credentials.Credential], error) {
			items, err := svc.List(ctx)
			return listOf(items), err
		})
	Add(ops, huma.Operation{OperationID: "get-credential", Method: http.MethodGet, Path: "/credentials/{id}", Summary: "Get a provider credential", Tags: tags}, read,
		func(ctx context.Context, in *ByID) (*Versioned[credentials.Credential], error) {
			return versioned(svc.Get(ctx, in.ID))
		})
	Add(ops, huma.Operation{OperationID: "create-credential", Method: http.MethodPost, Path: "/credentials", Summary: "Add a provider credential", Tags: tags, DefaultStatus: http.StatusCreated}, manage,
		func(ctx context.Context, in *struct{ Body credentials.Input }) (*Versioned[credentials.Credential], error) {
			return versioned(svc.Create(ctx, in.Body))
		})
	Add(ops, huma.Operation{OperationID: "update-credential", Method: http.MethodPut, Path: "/credentials/{id}", Summary: "Change a provider credential",
		Description: "Leave the secret out to keep the stored one.", Tags: tags}, manage,
		func(ctx context.Context, in *struct {
			ByID
			humakit.IfMatchInput
			Body credentials.Input
		}) (*Versioned[credentials.Credential], error) {
			return versioned(svc.Update(ctx, in.ID, in.Body, matches[credentials.Credential](in.IfMatchInput)))
		})
	Add(ops, huma.Operation{OperationID: "delete-credential", Method: http.MethodDelete, Path: "/credentials/{id}", Summary: "Remove a provider credential", Tags: tags}, manage,
		func(ctx context.Context, in *ByID) (*struct{}, error) { return nil, svc.Delete(ctx, in.ID) })
}
