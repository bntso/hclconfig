package main

import (
	"strings"
	"testing"

	"github.com/caster-zip/hclconfig"
)

func TestRewriteCipherToPlain_RoundTrip(t *testing.T) {
	key, _ := hclconfig.GenerateKey()
	c1, _ := hclconfig.Encrypt("first", key)
	c2, _ := hclconfig.Encrypt("two with \"quotes\"", key)

	src := []byte(`
db {
  password = CIPHER["` + c1 + `"]
}
api = CIPHER("` + c2 + `")
`)
	dec, err := rewriteCipherToSecret(src, key)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(dec), `SECRET("first")`) {
		t.Errorf("expected SECRET(\"first\"), got: %s", dec)
	}
	if !strings.Contains(string(dec), `SECRET("two with \"quotes\"")`) {
		t.Errorf("expected escaped quotes preserved, got: %s", dec)
	}

	enc, err := rewriteSecretToCipher(dec, key)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"first", `two with "quotes"`}
	matches := cipherRE.FindAllSubmatch(enc, -1)
	if len(matches) != len(want) {
		t.Fatalf("expected %d CIPHER markers, got %d", len(want), len(matches))
	}
	for i, ct := range matches {
		pt, err := hclconfig.Decrypt(string(ct[1]), key)
		if err != nil {
			t.Fatalf("re-encrypted CIPHER failed to decrypt: %v", err)
		}
		if pt != want[i] {
			t.Errorf("unexpected plaintext after round-trip: %q", pt)
		}
	}
}

func TestRewritePlainToCipher_NewSecret(t *testing.T) {
	key, _ := hclconfig.GenerateKey()
	src := []byte(`new_secret = SECRET("i added this")`)
	out, err := rewriteSecretToCipher(src, key)
	if err != nil {
		t.Fatal(err)
	}
	matches := cipherRE.FindAllSubmatch(out, -1)
	if len(matches) != 1 {
		t.Fatalf("expected 1 CIPHER match, got %d", len(matches))
	}
	pt, err := hclconfig.Decrypt(string(matches[0][1]), key)
	if err != nil || pt != "i added this" {
		t.Errorf("decrypt = %q (err=%v), want %q", pt, err, "i added this")
	}
}

func TestLegacyDecryptMigration(t *testing.T) {
	src := []byte(`
a = decrypt("aGVsbG8=", env("HCLCONFIG_KEY"))
b = decrypt("d29ybGQ=", env("MY_KEY"))
c = decrypt("Zm9v", "literal-key")
legacy = CIPHER["YWJj"]
unrelated = "decrypt-not-a-call"
# CIPHER["YWJj"]
literal = <<EOT
CIPHER["YWJj"]
EOT
`)
	out := migrateCipherMarkers(src)
	want := `
a = CIPHER("aGVsbG8=")
b = CIPHER("d29ybGQ=")
c = CIPHER("Zm9v")
legacy = CIPHER("YWJj")
unrelated = "decrypt-not-a-call"
# CIPHER["YWJj"]
literal = <<EOT
CIPHER["YWJj"]
EOT
`
	if string(out) != want {
		t.Errorf("migrate mismatch:\n--- got ---\n%s\n--- want ---\n%s", out, want)
	}
}
