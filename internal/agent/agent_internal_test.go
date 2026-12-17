package agent

import "testing"

func TestProviderPath(t *testing.T) {
	for p, want := range map[string]bool{
		"/v1/messages": true, "/v1/messages/count_tokens": true, "/v1/models": true,
		"/v1/../../sync": false, "/v1/messages/../../../sync": false, "/v1/%2e%2e/sync": false,
		"/sync": false, "/v1": false, "/v1//messages": false, "/v1/messages/": false, `/v1\..\sync`: false,
	} {
		if got := providerPath(p); got != want {
			t.Errorf("%q: %v", p, got)
		}
	}
}
