package hclconfig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func resolutionFixture(t *testing.T, hcl string, key string) *ResolutionSource {
	t.Helper()
	path := filepath.Join(t.TempDir(), "myappconfig.hcl")
	if err := os.WriteFile(path, []byte(hcl), 0600); err != nil {
		t.Fatal(err)
	}
	source, _, err := OpenResolution(path, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	return source
}

func TestResolvedOverrides(t *testing.T) {
	key, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	cipher, err := Encrypt(" true \n", key)
	if err != nil {
		t.Fatal(err)
	}
	src := resolutionFixture(t, `
summary = "${database.host}:${database.port}:${worker.pool[1].weight}"
database {
  host = "local"
  port = 1
  tuning = { "a.b" = 1, nodes = ["first", "second"], enabled = false }
  empty = []
  map = {}
  optional = null
  text = "local"
}
worker "pool" {
  weight = 1
}
worker "pool" {
  weight = 2
}
worker "special" "extra" {
  weight = 3
}
multi = worker.special.extra.weight
replica { id = 1 }
replica { id = 2 }
consul { addr = "unused" }
hclconfig { format = "yaml" }
`, key)
	doc, err := src.Resolve(ResolutionOverrides{
		CLI: map[string]string{"database.host": "cli", "database.empty": `[{"port":42}]`, "database.map": `{"region":"EU"}`,
			"database.optional": "001", "replica[1].id": "17", "worker.special.extra.weight": "5"},
		Consul: map[string]string{"database/host": "consul", "database/tuning/enabled": "true",
			"database/text": `CIPHER("` + cipher + `")`, "worker/pool/1/weight": "11"},
		Environment: map[string]string{"APP_DATABASE_HOST": "env", "APP_DATABASE_PORT": "9007199254740993", "APP_DATABASE_TUNING_A_B": "7",
			"APP_DATABASE_TUNING_NODES_1": "  0002  "},
		EnvPrefix: "APP_",
	})
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"summary": "cli:9007199254740993:11", "database.port": "9007199254740993",
		`database.tuning["a.b"]`: "7", "database.tuning.nodes[1]": "  0002  ", "database.tuning.enabled": "true",
		"database.empty[0].port": "42", "database.map.region": "EU", "database.optional": "001",
		"database.text": " true \n", "worker.pool[1].weight": "11", "replica[1].id": "17", "multi": "5",
	} {
		if got := doc.flat[path]; got != want {
			t.Errorf("%s = %q, want %q", path, got, want)
		}
	}
	if got := doc.Environment["APP_DATABASE_TUNING_NODES_1"]; got != "  0002  " {
		t.Errorf("environment value = %q", got)
	}
	data, err := doc.Encode("json")
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["consul"] != nil || decoded["hclconfig"] != nil || !strings.HasPrefix(string(decoded["database"]), "[") {
		t.Fatalf("unexpected JSON structure: %s", data)
	}
	props, err := doc.Encode("properties")
	if err != nil || !strings.Contains(string(props), "database.host=cli\n") || strings.Contains(string(props), "database[0]") {
		t.Fatalf("unexpected properties: %s (%v)", props, err)
	}
}

func TestResolvedValidation(t *testing.T) {
	for _, tc := range []struct {
		name, hcl, want string
		cli, consul     map[string]string
	}{
		{name: "consul collision", hcl: `x = { "a/b" = 1, a = { b = 2 } }`, want: "ambiguous Consul path"},
		{name: "environment collision", hcl: "a_b = 1\na { b = 2 }", want: "environment name"},
		{name: "case collision", hcl: "a = 1\nA = 2", want: "environment name"},
		{name: "unknown CLI", hcl: "a = 1", cli: map[string]string{"b": "2"}, want: "unknown --set"},
		{name: "unknown Consul", hcl: "a = 1", consul: map[string]string{"b": "2"}, want: "unknown Consul"},
		{name: "bad number", hcl: "a = 1", consul: map[string]string{"a": "NaN"}, want: "invalid override"},
		{name: "bad bool", hcl: "a = true", cli: map[string]string{"a": "1"}, want: "invalid override"},
		{name: "bad collection", hcl: "a = []", cli: map[string]string{"a": "{}"}, want: "invalid override"},
		{name: "bad cipher", hcl: "a = 1", consul: map[string]string{"a": `CIPHER("oops")`}, want: "cannot decrypt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := resolutionFixture(t, tc.hcl, "")
			if _, err := src.Resolve(ResolutionOverrides{CLI: tc.cli, Consul: tc.consul}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Resolve error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestResolvedVerbatimStringsAndReservedKey(t *testing.T) {
	const decomposed = "e\u0301"
	src := resolutionFixture(t, "values = [\"local\"]\n_restart = \"local\"", "")
	doc, err := src.Resolve(ResolutionOverrides{CLI: map[string]string{"values[0]": decomposed}})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := doc.Encode("json")
	if err != nil || !strings.Contains(string(encoded), decomposed) || doc.Environment["VALUES_0"] != decomposed {
		t.Fatalf("string changed during delivery: %s (%v)", encoded, err)
	}
	if _, err := src.Resolve(ResolutionOverrides{RestartKey: "_restart"}); err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("restart key shadowed by application setting: %v", err)
	}
}
