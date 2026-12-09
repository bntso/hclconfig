package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/caster-zip/hclconfig"
)

type fakeKV struct {
	Key   string
	Value []byte
}

func TestConsulPrecedence(t *testing.T) {
	key, err := hclconfig.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, err := hclconfig.Encrypt("secret\n", key)
	if err != nil {
		t.Fatal(err)
	}
	spec := []struct {
		prefix string
		values map[string]string
	}{
		{"config/app/workout/dev/", map[string]string{
			"my/property/name": "app dev", "empty": "", "_restart": "current",
			"folder/": "", "": "", "foo-bar.baz": "punctuation", "cipher": fmt.Sprintf("CIPHER(%q)", ciphertext),
		}},
		{"config/app/workout/default/", map[string]string{
			"my/property/name": "app default", "app-fallback": "app default", "empty": "fallback", "_restart": "ignored",
		}},
		{"config/shared/dev/", map[string]string{
			"my/property/name": "shared dev", "app-fallback": "shared dev", "shared-fallback": "shared dev", "_restart": "ignored",
		}},
		{"config/shared/default/", map[string]string{
			"my/property/name": "shared default", "shared-fallback": "shared default", "global": "shared default", "_restart": "ignored",
		}},
	}
	requests := make(chan string, len(spec)*2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prefix := strings.TrimPrefix(r.URL.Path, "/v1/kv/")
		requests <- prefix
		if !r.URL.Query().Has("recurse") {
			t.Error("missing recurse query parameter")
		}
		for _, layer := range spec {
			if layer.prefix == prefix {
				items := make([]fakeKV, 0, len(layer.values))
				for name, value := range layer.values {
					items = append(items, fakeKV{prefix + name, []byte(value)})
				}
				json.NewEncoder(w).Encode(items)
				return
			}
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	backend, err := newConsulBackend(server.URL, "workout", "dev", "")
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := backend.snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got, err := snapshot.environment(key)
	want := map[string]string{
		"MY_PROPERTY_NAME": "app dev", "APP_FALLBACK": "app default",
		"SHARED_FALLBACK": "shared dev", "GLOBAL": "shared default",
		"EMPTY": "", "FOO_BAR_BAZ": "punctuation", "CIPHER": "secret\n",
	}
	if err != nil || !maps.Equal(got, want) || snapshot.generation != "current" {
		t.Fatalf("snapshot = %#v, generation %q (%v)", got, snapshot.generation, err)
	}
	if len(requests) != 4 {
		t.Fatalf("got %d requests, want four", len(requests))
	}
	for _, layer := range spec {
		if prefix := <-requests; prefix != layer.prefix {
			t.Fatalf("requested %q, want %q", prefix, layer.prefix)
		}
	}
}

func TestLauncherSelectorsAndCredentials(t *testing.T) {
	name := "workout.exe"
	if runtime.GOOS == "windows" {
		name = "workout"
	}
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("file-token\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, app, scope, endpoint, token string
		args, env                         []string
	}{
		{"defaults", name, "default", "http://127.0.0.1:8500", "", []string{"--consul-addr=127.0.0.1:8500"},
			[]string{"HCLCONFIG_APP=ignored", "HCLCONFIG_ENV=ignored", "HCLCONFIG_APP_NAME=ignored", "HCLCONFIG_APP_ENV=ignored"}},
		{"env", "other", "qa", "http://localhost:9999", "alias",
			nil, []string{"APP_NAME=other", "APP_ENV=qa", "CONSUL_ADDR=localhost:9999", "CONSUL_TOKEN=alias"}},
		{"flags", "workout", "dev", "https://localhost:8888", "flag",
			[]string{"--app-name=workout", "--app-env=dev", "--consul-addr=https://localhost:8888", "--consul-token=flag"},
			[]string{"APP_NAME=other", "APP_ENV=qa", "CONSUL_ADDR=localhost:9999", "CONSUL_TOKEN_FILE=unused"}},
		{"file", name, "default", "http://127.0.0.1:8500", "file-token",
			nil, []string{"CONSUL_ADDR=127.0.0.1:8500", "CONSUL_TOKEN_FILE=" + tokenFile, "CONSUL_TOKEN=inline"}},
		{"file flag", name, "default", "http://127.0.0.1:8500", "file-token",
			[]string{"--consul-token-file=" + tokenFile},
			[]string{"CONSUL_ADDR=127.0.0.1:8500", "CONSUL_TOKEN=inline", "CONSUL_TOKEN_FILE=unused"}},
		{"both flags", name, "default", "http://127.0.0.1:8500", "file-token",
			[]string{"--consul-token=inline", "--consul-token-file=" + tokenFile},
			[]string{"CONSUL_ADDR=127.0.0.1:8500"}},
		{"legacy tokens", name, "default", "http://127.0.0.1:8500", "",
			nil, []string{"CONSUL_ADDR=127.0.0.1:8500", "CONSUL_HTTP_TOKEN=legacy", "CONSUL_HTTP_TOKEN_FILE=unused"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := newLauncherFlags()
			if err := fs.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			config, err := loadLauncher(fs, filepath.Join("bin", "workout.exe"), tc.env)
			if err != nil {
				t.Fatal(err)
			}
			if b := config.consul; b == nil || b.prefixes[0] != "config/app/"+tc.app+"/"+tc.scope+"/" ||
				b.endpoint != tc.endpoint+"/v1/kv/" || b.token != tc.token {
				t.Fatal("launcher did not resolve the expected selectors or credentials")
			}
		})
	}
	for _, invalid := range []string{"--app-name=", "--app-name=a/b", "--app-name=..", "--app-env=a\\b", "--app-env=.", "--consul-addr=ftp://localhost"} {
		fs := newLauncherFlags()
		if err := fs.Parse([]string{"--consul-addr=localhost:8500", invalid}); err != nil {
			t.Fatal(err)
		}
		if _, err := loadLauncher(fs, "workout", nil); err == nil {
			t.Fatalf("accepted %q", invalid)
		}
	}
}

func TestLauncherAppSecret(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte("file-key\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, want string
		env        []string
	}{
		{"inline", "inline-key", []string{"APP_SECRET=inline-key", "HCLCONFIG_KEY_FILE=unused"}},
		{"file", "file-key", []string{"APP_SECRET=inline-key", "APP_SECRET_FILE=" + path}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := newLauncherFlags()
			if err := fs.Parse([]string{"--consul-addr=localhost:8500"}); err != nil {
				t.Fatal(err)
			}
			config, err := loadLauncher(fs, "workout", tc.env)
			if err != nil {
				t.Fatal(err)
			}
			if config.key != tc.want {
				t.Fatal("launcher did not resolve the expected decryption key")
			}
		})
	}
}

func TestConsulDefaultScopeDeduplicated(t *testing.T) {
	requests := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.URL.Path
		if r.URL.Path == "/v1/kv/config/shared/default/" {
			json.NewEncoder(w).Encode([]fakeKV{{"config/shared/default/_restart", []byte("ignored")}})
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	backend, err := newConsulBackend(server.URL, "workout", "default", "")
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := backend.snapshot(context.Background())
	if err != nil || len(snapshot.values) != 0 || snapshot.generation != "" {
		t.Fatalf("snapshot = %#v (%v)", snapshot, err)
	}
	if len(requests) != 2 || <-requests != "/v1/kv/config/app/workout/default/" ||
		<-requests != "/v1/kv/config/shared/default/" {
		t.Fatal("expected one request per distinct prefix")
	}
}

func TestConsulMalformedSnapshot(t *testing.T) {
	for _, tc := range []struct {
		body     string
		filtered bool
	}{
		{body: "null"},
		{body: "[] []"},
		{body: `[{"Key":"out/of/scope","Value":null}]`},
		{body: `[{"Key":"config/shared/default/foo","Value":"invalid base64"}]`},
		{body: `[{"Key":"config/shared/default/foo"}]`},
		{body: "[]", filtered: true},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/kv/config/shared/default/" {
				http.NotFound(w, r)
				return
			}
			if tc.filtered {
				w.Header().Set("X-Consul-Results-Filtered-By-ACLs", "true")
			}
			fmt.Fprint(w, tc.body)
		}))
		backend, err := newConsulBackend(server.URL, "workout", "default", "")
		if err != nil {
			server.Close()
			t.Fatal(err)
		}
		_, err = backend.snapshot(context.Background())
		server.Close()
		if err == nil {
			t.Errorf("accepted snapshot %q with ACL filtering %t", tc.body, tc.filtered)
		}
	}
}

func TestConsulInvalidEnvironment(t *testing.T) {
	for _, values := range []map[string]string{
		{"a/b": "a", "A-b": "b"}, {"123": "number"}, {"with space": "invalid"},
		{"nul": "before\x00after"}, {"cipher": `CIPHER("invalid")`},
	} {
		snapshot := consulSnapshot{values: values}
		if _, err := snapshot.environment(""); err == nil {
			t.Errorf("accepted invalid environment %#v", values)
		}
	}
}
