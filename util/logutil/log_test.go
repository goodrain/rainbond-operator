package logutil

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	dclient "github.com/docker/docker/client"
)

func TestDockerInfoNegotiatesDaemonAPIVersion(t *testing.T) {
	t.Setenv("ALL_PROXY", "")
	t.Setenv("all_proxy", "")
	for _, version := range []string{"1.40", "1.42"} {
		t.Run(version, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.Method + " " + r.URL.Path {
				case "HEAD /_ping":
					w.Header().Set("API-Version", version)
				case "GET /v" + version + "/version":
					_, _ = w.Write([]byte(`{"Version":"fixture-engine","ApiVersion":"` + version + `","Os":"linux","Arch":"amd64"}`))
				case "GET /v" + version + "/info":
					_, _ = w.Write([]byte(`{"Driver":"overlay2","NCPU":2,"MemTotal":2147483648,"Name":"fixture-daemon"}`))
				default:
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"message":"fixture API too new"}`))
				}
			}))
			defer server.Close()

			info, err := getDockerInfo(context.Background(), dclient.WithHost(server.URL), dclient.WithHTTPClient(server.Client()))
			if err != nil {
				t.Fatalf("collect Docker info from local fixture: %v", err)
			}
			if info.ClientVersion != version || info.Server.APIVersion != version {
				t.Fatalf("expected negotiated API %s, got client %s server %s", version, info.ClientVersion, info.Server.APIVersion)
			}
			if info.Server.Name != "fixture-daemon" || info.Server.NCPU != 2 || info.Server.MemTotal != 2048 {
				t.Fatalf("unexpected Docker info: %#v", info.Server)
			}
		})
	}
}
