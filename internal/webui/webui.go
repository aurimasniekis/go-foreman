// Package webui serves the web interface, which is built from web/ into dist.
package webui

import (
	"embed"
	"net/http"

	"github.com/aurimasniekis/go-x/spa"
)

//go:embed all:dist
var dist embed.FS

// Handler serves the interface and answers unknown paths below the prefixes
// with 404 instead of the page.
func Handler(apiPrefixes ...string) (http.Handler, error) {
	return spa.New(spa.Sub(dist, "dist"),
		spa.WithAPIPrefix(apiPrefixes...),
		spa.WithHidden(".gitkeep"),
		spa.WithETag(),
		spa.WithNonce(nil, "csp-nonce"),
		spa.WithCSP(spa.NonceCSP),
		spa.WithNotBuilt(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "The web interface is not part of this build. Run make web and build again.", http.StatusServiceUnavailable)
		})),
	)
}
