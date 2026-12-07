package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/caster-zip/hclconfig"
)

type fakeKV struct {
	Key   string
	Value []byte
}

func writeFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func loadFixture(t *testing.T, path string, env map[string]string, args ...string) (*launchConfig, error) {
	t.Helper()
	f := newLauncherFlags("run")
	if err := f.fs.Parse(args); err != nil {
		t.Fatal(err)
	}
	return f.load(path, env)
}

func TestConsulSnapshotAndBootstrap(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "myappconfig.hcl")
	key, err := hclconfig.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	cipher, err := hclconfig.Encrypt("001", key)
	if err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(dir, "key")
	writeFixture(t, keyFile, key+"\n")
	tokenFile := filepath.Join(dir, "token")
	writeFixture(t, tokenFile, "acl secret\n")

	for _, tc := range []struct {
		name, body, failure string
		status              int
		filtered            bool
	}{
		{name: "success", status: 200},
		{name: "absent", status: 404},
		{name: "ACL", status: 403, failure: "HTTP 403"},
		{name: "ACL filtered", status: 200, filtered: true, failure: "ACLs filtered"},
		{name: "bad JSON", status: 200, body: `[{"Key":"config/myapp/name","Value":[]}]`, failure: "malformed"},
		{name: "bad base64", status: 200, body: `[{"Key":"config/myapp/name","Value":"%%%"}]`, failure: "malformed"},
		{name: "missing value", status: 200, body: `[{"Key":"config/myapp/name"}]`, failure: "malformed"},
		{name: "trailing body", status: 200, body: `[] []`, failure: "malformed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != "GET" || r.URL.Path != "/v1/kv/config/myapp/" || !r.URL.Query().Has("recurse") ||
					r.Header.Get("X-Consul-Token") != "acl secret" {
					t.Errorf("unexpected Consul request: %s %s", r.Method, r.URL)
				}
				if tc.filtered {
					w.Header().Set("X-Consul-Results-Filtered-By-ACLs", "true")
				}
				w.WriteHeader(tc.status)
				if tc.body != "" {
					fmt.Fprint(w, tc.body)
				} else if tc.status == 200 {
					json.NewEncoder(w).Encode([]fakeKV{{"config/myapp/name", []byte(`CIPHER["` + cipher + `"]`)},
						{"config/myapp/_restart", []byte("generation")}})
				}
			}))
			defer server.Close()
			writeFixture(t, path, "name = \"local\"\n"+
				"consul { addr = \"http://unused.example\" }\nhclconfig { format = \"yaml\" }")
			config, err := loadFixture(t, path, map[string]string{
				"CONSUL_HTTP_ADDR": server.URL, "CONSUL_HTTP_TOKEN_FILE": tokenFile, "HCLCONFIG_KEY_FILE": keyFile,
				"HCLCONFIG_KEY": "incorrect", "HCLCONFIG_FORMAT": "properties", "NAME": "environment",
			}, "--format", "json")
			if err != nil {
				t.Fatal(err)
			}
			if config.format != "json" {
				t.Fatalf("format = %s", config.format)
			}
			snapshot, err := config.snapshot(context.Background())
			if tc.failure != "" {
				if err == nil || !strings.Contains(err.Error(), tc.failure) {
					t.Fatalf("snapshot error = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			doc, err := config.resolve(snapshot)
			if err != nil {
				t.Fatal(err)
			}
			want, generation := "001", "generation"
			if tc.status == 404 {
				want, generation = "environment", ""
			}
			if doc.Environment["NAME"] != want || snapshot.generation != generation {
				t.Fatalf("wrong snapshot: %q, generation %q", doc.Environment["NAME"], snapshot.generation)
			}
			if requests.Load() != 1 {
				t.Fatalf("requests = %d", requests.Load())
			}
		})
	}
}

func TestBackendSelection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "myappconfig.hcl")
	writeFixture(t, path, "value = 1")
	for _, tc := range []struct {
		name, want string
		env        map[string]string
		args       []string
	}{
		{name: "local by default"},
		{name: "forced local", env: map[string]string{"CONSUL_ADDR": "invalid"}, args: []string{"--backend", "local"}},
		{name: "explicit consul", args: []string{"--backend", "consul"}, want: "http://127.0.0.1:8500/v1/kv/config/myapp/?recurse"},
		{name: "preferred address", env: map[string]string{"CONSUL_ADDR": "primary:8500", "CONSUL_HTTP_ADDR": "alias:8500"},
			want: "http://primary:8500/v1/kv/config/myapp/?recurse"},
		{name: "flags and escaped prefix", env: map[string]string{"CONSUL_ADDR": "primary:8500"},
			args: []string{"--consul-addr", "https://consul.test", "--consul-prefix", "a b/c?#"}, want: "https://consul.test/v1/kv/a%20b/c%3F%23/?recurse"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, err := loadFixture(t, path, tc.env, tc.args...)
			if err != nil {
				t.Fatal(err)
			}
			endpoint := ""
			if config.consul != nil {
				endpoint = config.consul.endpoint
			}
			if endpoint != tc.want {
				t.Errorf("endpoint = %q, want %q", endpoint, tc.want)
			}
		})
	}
	writeFixture(t, path, "consul { addr = \"http://from-hcl:8500\" }\nvalue = 1")
	config, err := loadFixture(t, path, nil)
	if err != nil || config.consul == nil || !strings.Contains(config.consul.endpoint, "from-hcl") {
		t.Fatalf("HCL address did not opt in to Consul: %v", err)
	}
	if _, err := loadFixture(t, path, nil, "--key-file", filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("missing explicit key file accepted")
	}
}
