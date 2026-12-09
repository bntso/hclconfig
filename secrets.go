package hclconfig

import (
	"fmt"
	"os"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
)

// SentinelCipher is the reserved name for at-rest encrypted values.
// `CIPHER("base64-ciphertext")` evaluates to the decrypted plaintext.
const SentinelCipher = "CIPHER"

// SentinelSecret is the reserved name for plaintext values in edit buffers.
const SentinelSecret = "SECRET"

// SentinelPlain is the legacy variable name for plaintext values in edit buffers.
//
// Deprecated: Use SentinelSecret for new edit buffers.
const SentinelPlain = "PLAIN"

// resolveCipherSentinel scans body for CIPHER markers, decrypts each
// ciphertext, and returns a cty.MapVal of ciphertext->plaintext suitable for
// use by the CIPHER function and legacy variable. Returns cty.NilVal if no CIPHER references
// are found. Returns an error if an edit-only sentinel is found, or if
// CIPHER references are present but no key is configured.
func resolveCipherSentinel(body *hclsyntax.Body, key string) (cty.Value, error) {
	if plainKeys := extractIndexKeys(body, SentinelPlain); len(plainKeys) > 0 {
		return cty.NilVal, fmt.Errorf("%s: legacy PLAIN marker found in config; rename it to SECRET in the edit buffer and save with `hclconfig edit`", plainKeys[0].location)
	}
	var callKeys []sentinelReference
	var callErr error
	walkBodyExpressions(body, func(expr hclsyntax.Expression) {
		call, ok := expr.(*hclsyntax.FunctionCallExpr)
		if !ok || callErr != nil {
			return
		}
		switch call.Name {
		case SentinelSecret:
			callErr = editBufferError(call.Range())
		case SentinelCipher:
			if len(call.Args) == 1 && !call.ExpandFinal {
				if arg, ok := call.Args[0].(*hclsyntax.TemplateExpr); ok && arg.IsStringLiteral() {
					value, _ := arg.Value(nil)
					callKeys = append(callKeys, sentinelReference{value.AsString(), call.Range()})
					return
				}
			}
			callErr = fmt.Errorf("%s: CIPHER requires one literal string argument", call.Range())
		}
	})
	if callErr != nil {
		return cty.NilVal, callErr
	}
	if secretKeys := extractIndexKeys(body, SentinelSecret); len(secretKeys) > 0 {
		return cty.NilVal, editBufferError(secretKeys[0].location)
	}

	cipherKeys := append(callKeys, extractIndexKeys(body, SentinelCipher)...)
	if len(cipherKeys) == 0 {
		return cty.NilVal, nil
	}
	if key == "" {
		return cty.NilVal, fmt.Errorf("%s: CIPHER sentinel found but no encryption key configured (set HCLCONFIG_KEY or use WithEncryptionKey)", cipherKeys[0].location.String())
	}

	m := make(map[string]cty.Value, len(cipherKeys))
	for _, ct := range cipherKeys {
		if _, exists := m[ct.key]; exists {
			continue
		}
		pt, err := Decrypt(ct.key, key)
		if err != nil {
			return cty.NilVal, fmt.Errorf("%s: error decrypting CIPHER value (check HCLCONFIG_KEY)", ct.location.String())
		}
		m[ct.key] = cty.StringVal(pt)
	}
	return cty.MapVal(m), nil
}

func editBufferError(location hcl.Range) error {
	return fmt.Errorf("%s: SECRET marker is only allowed in an `hclconfig edit` buffer; save the buffer to encrypt its secrets", location)
}

func bindCipher(ctx *hcl.EvalContext, cipher cty.Value) {
	if cipher == cty.NilVal {
		return
	}
	ctx.Variables[SentinelCipher] = cipher
	ctx.Functions[SentinelCipher] = function.New(&function.Spec{
		Params: []function.Parameter{{Name: "ciphertext", Type: cty.String}},
		Type:   function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
			if !cipher.HasIndex(args[0]).True() {
				return cty.NilVal, fmt.Errorf("unknown CIPHER value")
			}
			return cipher.Index(args[0]), nil
		},
	})
}

type sentinelReference struct {
	key      string
	location hcl.Range
}

// extractIndexKeys walks all expressions in body and returns the literal string
// keys used in NAME["..."] traversals (i.e. ScopeTraversalExpr with root NAME
// and a string-typed TraverseIndex step).
func extractIndexKeys(body *hclsyntax.Body, name string) []sentinelReference {
	var keys []sentinelReference
	seen := make(map[string]bool)
	add := func(k string, r hcl.Range) {
		if !seen[k] {
			seen[k] = true
			keys = append(keys, sentinelReference{k, r})
		}
	}
	walkBodyExpressions(body, func(expr hclsyntax.Expression) {
		t, ok := expr.(*hclsyntax.ScopeTraversalExpr)
		if !ok || len(t.Traversal) < 2 {
			return
		}
		root, ok := t.Traversal[0].(hcl.TraverseRoot)
		if !ok || root.Name != name {
			return
		}
		idx, ok := t.Traversal[1].(hcl.TraverseIndex)
		if !ok || idx.Key.Type() != cty.String {
			return
		}
		add(idx.Key.AsString(), t.Range())
	})
	return keys
}

func walkBodyExpressions(body *hclsyntax.Body, visit func(hclsyntax.Expression)) {
	for _, attr := range body.Attributes {
		hclsyntax.Walk(attr.Expr, exprVisitor{visit: visit})
	}
	for _, block := range body.Blocks {
		walkBodyExpressions(block.Body, visit)
	}
}

type exprVisitor struct {
	visit func(hclsyntax.Expression)
}

func (v exprVisitor) Enter(node hclsyntax.Node) hcl.Diagnostics {
	if e, ok := node.(hclsyntax.Expression); ok {
		v.visit(e)
	}
	return nil
}

func (v exprVisitor) Exit(node hclsyntax.Node) hcl.Diagnostics { return nil }

// envEncryptionKey returns the encryption key from HCLCONFIG_KEY if set.
func envEncryptionKey() string { return os.Getenv("HCLCONFIG_KEY") }
