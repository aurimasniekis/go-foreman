package gateway

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/aurimasniekis/go-x/httpserver"
)

// EndListens is MCP middleware that completes subscriptions/listen streams
// when the server begins to shut down: they stay open until the client ends
// them, and shutdown would wait for them until its deadline. Every other
// method is left to finish.
func EndListens(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if method != "subscriptions/listen" {
			return next(ctx, method, req)
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go func() {
			select {
			case <-httpserver.Draining(ctx):
				cancel()
			case <-ctx.Done():
			}
		}()
		return next(ctx, method, req)
	}
}
