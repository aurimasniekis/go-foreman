package httpapi

import (
	"context"
	"net/http"

	"github.com/aurimasniekis/go-x/humakit"
	"github.com/danielgtaylor/huma/v2"

	"github.com/aurimasniekis/go-foreman/internal/identity"
	"github.com/aurimasniekis/go-foreman/internal/mcpservers"
	"github.com/aurimasniekis/go-foreman/internal/store"
)

// AddMCPServers declares the MCP servers runs may use.
func AddMCPServers(ops *Operations, svc *mcpservers.Service) {
	read, manage, tags := Can(identity.MCPRead), Can(identity.MCPManage), []string{"MCP servers"}
	Add(ops, huma.Operation{OperationID: "list-mcp-servers", Method: http.MethodGet, Path: "/mcp-servers", Summary: "List MCP servers",
		Description: "Header values are never returned, only their names.", Tags: tags}, read,
		func(ctx context.Context, _ *struct{}) (*List[mcpservers.Server], error) {
			items, err := svc.List(ctx)
			return listOf(items), err
		})
	Add(ops, huma.Operation{OperationID: "get-mcp-server", Method: http.MethodGet, Path: "/mcp-servers/{id}", Summary: "Get an MCP server", Tags: tags}, read,
		func(ctx context.Context, in *ByID) (*Versioned[mcpservers.Server], error) {
			return versioned(svc.Get(ctx, in.ID))
		})
	Add(ops, huma.Operation{OperationID: "create-mcp-server", Method: http.MethodPost, Path: "/mcp-servers", Summary: "Add an MCP server",
		Description: "Foreman reaches the server and reads its tools right away; an unreachable server is kept, with the error.",
		Tags:        tags, DefaultStatus: http.StatusCreated}, manage,
		func(ctx context.Context, in *struct{ Body mcpservers.Input }) (*Versioned[mcpservers.Server], error) {
			s, err := svc.Create(ctx, in.Body)
			if err != nil {
				return nil, err
			}
			return versioned(svc.Refresh(store.FollowUp(ctx), s.ID))
		})
	Add(ops, huma.Operation{OperationID: "update-mcp-server", Method: http.MethodPut, Path: "/mcp-servers/{id}", Summary: "Change an MCP server",
		Description: "Leave headers out to keep the stored ones. The tools are read again.", Tags: tags}, manage,
		func(ctx context.Context, in *struct {
			ByID
			humakit.IfMatchInput
			Body mcpservers.Input
		}) (*Versioned[mcpservers.Server], error) {
			s, err := svc.Update(ctx, in.ID, in.Body, matches[mcpservers.Server](in.IfMatchInput))
			if err != nil {
				return nil, err
			}
			return versioned(svc.Refresh(store.FollowUp(ctx), s.ID))
		})
	Add(ops, huma.Operation{OperationID: "refresh-mcp-server", Method: http.MethodPost, Path: "/mcp-servers/{id}/refresh", Summary: "Read an MCP server's tools again",
		Description: "Connects to the server and keeps its tool list, or the reason it could not be reached.", Tags: tags}, manage,
		func(ctx context.Context, in *ByID) (*Versioned[mcpservers.Server], error) {
			return versioned(svc.Refresh(ctx, in.ID))
		})
	Add(ops, huma.Operation{OperationID: "delete-mcp-server", Method: http.MethodDelete, Path: "/mcp-servers/{id}", Summary: "Remove an MCP server",
		Description: "Tasks that use it can no longer be saved, and their runs get an error from its tools.", Tags: tags}, manage,
		func(ctx context.Context, in *ByID) (*struct{}, error) { return nil, svc.Delete(ctx, in.ID) })
}
