package repositoryutil

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/sirupsen/logrus"
)

func TestLoginRepository(t *testing.T) {
	for _, proxy := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		t.Setenv(proxy, "")
	}
	for _, tc := range []struct {
		name      string
		reject    bool
		userinfo  bool
		errorEcho bool
	}{
		{name: "accept"},
		{name: "reject", reject: true},
		{name: "reject-userinfo-address", reject: true, userinfo: true},
		{name: "reject-echoed-authentication-error", reject: true, errorEcho: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			username := "fixture-user"
			var credentialBytes [32]byte
			if _, err := rand.Read(credentialBytes[:]); err != nil {
				t.Fatal("generate in-memory fixture authentication value")
			}
			credential := hex.EncodeToString(credentialBytes[:])
			var authenticated atomic.Int32
			var registryAddress string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.errorEcho && r.Method == http.MethodGet && r.URL.Path == "/token" {
					w.Header().Set("Content-Type", "text/plain")
					w.WriteHeader(http.StatusUnauthorized)
					_, _ = w.Write([]byte(username + ":" + credential))
					return
				}
				if r.Method != http.MethodGet || r.URL.Path != "/v2/" {
					t.Errorf("unexpected registry request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.Header().Set("Docker-Distribution-API-Version", "registry/2.0")
				if tc.errorEcho {
					w.Header().Set("WWW-Authenticate", `Bearer realm="`+registryAddress+`/token"`)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				user, value, ok := r.BasicAuth()
				if !ok || tc.reject {
					w.Header().Set("WWW-Authenticate", `Basic realm="fixture"`)
					w.WriteHeader(http.StatusUnauthorized)
					_ = json.NewEncoder(w).Encode(map[string]interface{}{
						"errors": []map[string]string{{"code": "UNAUTHORIZED", "message": username + ":" + credential}},
					})
					return
				}
				if user != username || value != credential {
					t.Error("unexpected registry authentication fields")
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				authenticated.Add(1)
				_, _ = w.Write([]byte(`{}`))
			}))
			defer server.Close()
			registryAddress = server.URL
			address := server.URL
			if tc.userinfo {
				parsed, err := url.Parse(address)
				if err != nil {
					t.Fatal("parse local fixture address")
				}
				parsed.User = url.UserPassword(username, credential)
				address = parsed.String()
			}

			var logs bytes.Buffer
			logger := logrus.StandardLogger()
			previousOutput := logger.Out
			logger.SetOutput(&logs)
			t.Cleanup(func() { logger.SetOutput(previousOutput) })

			err := LoginRepository(address, username, credential)
			if (err != nil) != tc.reject {
				t.Fatalf("registry login error present = %v, want %v", err != nil, tc.reject)
			}
			if !tc.reject && authenticated.Load() == 0 {
				t.Fatal("registry fixture received no authenticated request")
			}
			if tc.errorEcho && !strings.Contains(err.Error(), credential) {
				t.Fatal("local fixture did not propagate the echoed authentication value in its error")
			}
			if strings.Contains(logs.String(), username) || strings.Contains(logs.String(), credential) {
				t.Fatal("registry login logged authentication values")
			}
		})
	}
}
