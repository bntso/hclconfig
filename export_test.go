package hclconfig

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"gopkg.in/yaml.v3"
)

// Compare the scalar text as well as its type so a float64 conversion or an
// unquoted numeric-looking string in either format is observable.
func yamlValue(t *testing.T, n *yaml.Node) any {
	t.Helper()
	switch n.Kind {
	case yaml.DocumentNode:
		return yamlValue(t, n.Content[0])
	case yaml.MappingNode:
		value := map[string]any{}
		for i := 0; i < len(n.Content); i += 2 {
			value[n.Content[i].Value] = yamlValue(t, n.Content[i+1])
		}
		return value
	case yaml.SequenceNode:
		value := []any{}
		for _, child := range n.Content {
			value = append(value, yamlValue(t, child))
		}
		return value
	default:
		switch n.ShortTag() {
		case "!!int", "!!float":
			return json.Number(n.Value)
		case "!!null":
			return nil
		case "!!str":
			return n.Value
		case "!!bool":
			var b bool
			if err := n.Decode(&b); err != nil {
				t.Fatal(err)
			}
			return b
		}
		t.Fatalf("unexpected YAML tag %s", n.Tag)
		return nil
	}
}
func TestExportFormats(t *testing.T) {
	t.Setenv("HCLCONFIG_KEY", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	t.Setenv("HCLCONFIG_TEST_ENV", "example")
	for _, file := range []string{"testdata/export.hcl", "testdata/nested.hcl", "testdata/cross_ref.hcl", "testdata/labeled.hcl"} {
		data, err := ExportFile(file, "json")
		if err != nil {
			t.Fatal(err)
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		var value any
		if err := decoder.Decode(&value); err != nil {
			t.Fatal(err)
		}
		if file == "testdata/export.hcl" {
			assertExportBlocks(t, value.(map[string]any))
		}
		data, err = ExportFile(file, "yaml")
		if err != nil {
			t.Fatal(err)
		}
		var node yaml.Node
		if err := yaml.Unmarshal(data, &node); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(value, yamlValue(t, &node)) {
			t.Errorf("format mismatch for %s", file)
		}
	}
}

func assertExportBlocks(t *testing.T, doc map[string]any) {
	t.Helper()
	want := map[string]any{
		"service": map[string]any{
			"web": []any{map[string]any{"code": "001"}},
			"api": []any{
				map[string]any{"code": "001", "endpoint": map[string]any{
					"public": map[string]any{"https": []any{map[string]any{"port": json.Number("443")}}},
				}},
				map[string]any{"code": "003", "endpoint": map[string]any{
					"public": map[string]any{"https": []any{map[string]any{"port": json.Number("8443")}}},
				}},
			},
			"$unlabeled":               []any{map[string]any{"code": "unlabeled"}},
			"$$unlabeled":              []any{map[string]any{"code": "literal dollar"}},
			"label.with [punctuation]": []any{map[string]any{"code": "punctuation"}},
			"":                         []any{map[string]any{"code": "empty label"}},
		},
		"route": map[string]any{"api": map[string]any{
			"$blocks":  []any{map[string]any{"port": json.Number("80")}},
			"v1":       []any{map[string]any{"port": json.Number("81")}},
			"$$blocks": []any{map[string]any{"port": json.Number("82")}},
		}},
		"job": []any{map[string]any{"enabled": true}, map[string]any{"enabled": false}},
	}
	for key, expected := range want {
		if !reflect.DeepEqual(expected, doc[key]) {
			t.Errorf("%s = %#v, want %#v", key, doc[key], expected)
		}
	}
}
