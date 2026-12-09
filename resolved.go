package hclconfig

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

// ResolutionSource holds the startup HCL and its decrypted sentinel context.
type ResolutionSource struct {
	body  *hclsyntax.Body
	ctx   *hcl.EvalContext
	paths map[*hclsyntax.Body]settingPath
	key   string
}

// OpenResolution separates the launcher blocks from the application document.
// Bootstrap attributes are returned as flat strings for launcher option resolution.
func OpenResolution(path, key string, higher map[string]string) (*ResolutionSource, map[string]string, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	body, diags := parseBody(src, path)
	if diags.HasErrors() {
		return nil, nil, exportDiagnostic(path, diags, "invalid HCL")
	}

	var app, bootstrap hclsyntax.Blocks
	seen := map[string]bool{}
	for _, block := range body.Blocks {
		switch block.Type {
		case "consul", "hclconfig":
			if seen[block.Type] || len(block.Labels) != 0 || len(block.Body.Blocks) != 0 {
				return nil, nil, fmt.Errorf("%s: expected one unlabeled %s block with attributes only", block.TypeRange, block.Type)
			}
			seen[block.Type] = true
			bootstrap = append(bootstrap, block)
		default:
			app = append(app, block)
		}
	}

	// Scan the original source before dropping bootstrap blocks.
	ctx := newBaseEvalContext(nil)
	cipher, err := resolveCipherSentinel(body, key)
	if err != nil {
		return nil, nil, err
	}
	bindCipher(ctx, cipher)
	settings := map[string]string{}
	for _, block := range bootstrap {
		for name, attr := range block.Body.Attributes {
			path := block.Type + "." + name
			if _, ok := higher[path]; ok {
				settings[path] = higher[path]
				continue
			}
			value, diags := attr.Expr.Value(ctx)
			if diags.HasErrors() {
				return nil, nil, exportDiagnostic(attr.Range().Filename, diags, "bootstrap evaluation failed")
			}
			if value.IsNull() || (value.Type() != cty.String && value.Type() != cty.Bool && value.Type() != cty.Number) {
				return nil, nil, fmt.Errorf("%s: expected a bootstrap string, boolean, or number", attr.Range())
			}
			settings[path] = settingText(value)
		}
	}

	body.Blocks = app
	source := &ResolutionSource{body: body, ctx: ctx, key: key, paths: map[*hclsyntax.Body]settingPath{}}
	source.indexBlocks(body, settingPath{})
	return source, settings, nil
}

type settingPath struct {
	property string
	segments []string
}

func (p settingPath) field(name string) settingPath {
	property := propertyPath(p.property, name)
	if strings.ContainsRune(name, '=') {
		property = p.property + "[" + strconv.Quote(name) + "]"
	}
	return settingPath{property, append(slices.Clone(p.segments), name)}
}

func (p settingPath) index(i int) settingPath {
	index := strconv.Itoa(i)
	return settingPath{p.property + "[" + index + "]", append(slices.Clone(p.segments), index)}
}

func (s *ResolutionSource) indexBlocks(body *hclsyntax.Body, parent settingPath) {
	s.paths[body] = parent
	counts := map[string]int{}
	positions := map[string]int{}
	paths := make([]settingPath, len(body.Blocks))
	for i, block := range body.Blocks {
		p := parent.field(block.Type)
		for _, label := range block.Labels {
			p = p.field(label)
		}
		paths[i] = p
		counts[p.property]++
	}
	for i, block := range body.Blocks {
		p := paths[i]
		if counts[p.property] > 1 {
			pos := positions[p.property]
			positions[p.property]++
			p = p.index(pos)
		}
		s.indexBlocks(block.Body, p)
	}
}

func (p settingPath) env(prefix string) string {
	name := strings.ToUpper(strings.Join(p.segments, "_"))
	return prefix + strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, name)
}

// ResolvedDocument holds a snapshot's structured and flattened configuration.
type ResolvedDocument struct {
	path        string
	doc         map[string]any
	flat        map[string]string
	Environment map[string]string
}

// Encode serializes the resolved application document.
func (d *ResolvedDocument) Encode(format string) ([]byte, error) {
	return encodeDocument(d.path, format, d.doc, d.flat)
}

type settingNames struct {
	properties map[string]string
	kv         map[string]string
	env        map[string]string
}

func newSettingNames() settingNames {
	return settingNames{map[string]string{}, map[string]string{}, map[string]string{}}
}

func (n settingNames) register(p settingPath, env, kv string) error {
	if _, ok := n.properties[p.property]; ok {
		return fmt.Errorf("ambiguous setting path %q", p.property)
	}
	if prev, ok := n.kv[kv]; ok {
		return fmt.Errorf("ambiguous Consul path %q for %q and %q", kv, prev, p.property)
	}
	if prev, ok := n.env[env]; ok {
		return fmt.Errorf("environment name %q collides for %q and %q", env, prev, p.property)
	}
	n.properties[p.property], n.kv[kv], n.env[env] = p.property, p.property, p.property
	return nil
}

// ResolutionOverrides contains one snapshot's override sources. Consul keys
// and the reserved restart key are relative to the application prefix.
type ResolutionOverrides struct {
	CLI, Consul, Environment map[string]string
	EnvPrefix, RestartKey    string
}

// Resolve evaluates one snapshot using the supplied overrides.
func (s *ResolutionSource) Resolve(o ResolutionOverrides) (*ResolvedDocument, error) {
	d := &ResolvedDocument{s.body.Range().Filename, nil, map[string]string{}, map[string]string{}}
	input, output := newSettingNames(), newSettingNames()
	override := func(body *hclsyntax.Body, name string, v cty.Value) (cty.Value, any, error) {
		verbatim := map[string]string{}
		p := s.paths[body].field(name)
		value, err := walkSettings(p, v, func(p settingPath, v cty.Value) (cty.Value, error) {
			// The recursive API returns decoded KV names, so compare the raw
			// segments here. Only the snapshot request URL needs path escaping.
			env, kv := p.env(o.EnvPrefix), strings.Join(p.segments, "/")
			if o.RestartKey != "" && kv == o.RestartKey {
				return cty.NilVal, fmt.Errorf("setting %q uses the reserved Consul restart key", p.property)
			}
			if err := input.register(p, env, kv); err != nil {
				return cty.NilVal, err
			}
			text, ok := o.CLI[p.property]
			if !ok {
				text, ok = o.Consul[kv]
				if ok {
					var err error
					text, err = decodeConsulCipher(text, s.key)
					if err != nil {
						return cty.NilVal, fmt.Errorf("setting %q: %w", p.property, err)
					}
				} else {
					text, ok = o.Environment[env]
				}
			}
			if !ok {
				return v, nil
			}
			parsed, err := parseOverride(p.property, v, text)
			if err == nil && parsed.Type() == cty.String && parsed.AsString() != text {
				// cty normalizes Unicode for HCL evaluation. Keep the original
				// string for direct delivery of this setting.
				verbatim[p.property] = text
			}
			return parsed, err
		})
		if err != nil {
			return cty.NilVal, nil, err
		}
		value, err = walkSettings(p, value, func(p settingPath, v cty.Value) (cty.Value, error) {
			env, kv := p.env(o.EnvPrefix), strings.Join(p.segments, "/")
			if err := output.register(p, env, kv); err != nil {
				return cty.NilVal, err
			}
			text, ok := verbatim[p.property]
			if !ok {
				text = settingText(v)
			}
			d.flat[p.property], d.Environment[env] = text, text
			return v, nil
		})
		if err != nil {
			return cty.NilVal, nil, err
		}
		decoded, err := exportAttribute(value, d.path)
		if err == nil && len(verbatim) != 0 {
			decoded = restoreStrings(p, decoded, verbatim)
		}
		return value, decoded, err
	}
	var err error
	d.doc, err = evaluateDocument(s.body, newBaseEvalContext(s.ctx), override)
	if err != nil {
		return nil, err
	}
	for key := range o.CLI {
		if _, ok := input.properties[key]; !ok {
			return nil, fmt.Errorf("unknown --set setting %q", key)
		}
	}
	for key := range o.Consul {
		if _, ok := input.kv[key]; !ok {
			return nil, fmt.Errorf("unknown Consul setting %q", key)
		}
	}
	return d, nil
}

func restoreStrings(p settingPath, value any, verbatim map[string]string) any {
	if text, ok := verbatim[p.property]; ok {
		return text
	}
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			v[key] = restoreStrings(p.field(key), child, verbatim)
		}
	case []any:
		for i, child := range v {
			v[i] = restoreStrings(p.index(i), child, verbatim)
		}
	}
	return value
}

func walkSettings(p settingPath, v cty.Value, leaf func(settingPath, cty.Value) (cty.Value, error)) (cty.Value, error) {
	if v.IsNull() || v.Type().IsPrimitiveType() || v.LengthInt() == 0 {
		return leaf(p, v)
	}
	typ := v.Type()
	if typ.IsObjectType() || typ.IsMapType() {
		items := v.AsValueMap()
		for name, child := range items {
			value, err := walkSettings(p.field(name), child, leaf)
			if err != nil {
				return cty.NilVal, err
			}
			items[name] = value
		}
		if typ.IsMapType() {
			return cty.MapVal(items), nil
		}
		return cty.ObjectVal(items), nil
	}
	items := v.AsValueSlice()
	for i, child := range items {
		value, err := walkSettings(p.index(i), child, leaf)
		if err != nil {
			return cty.NilVal, err
		}
		items[i] = value
	}
	switch {
	case typ.IsListType():
		return cty.ListVal(items), nil
	case typ.IsSetType():
		return cty.SetVal(items), nil
	default:
		return cty.TupleVal(items), nil
	}
}

func settingText(v cty.Value) string {
	if v.Type() == cty.String && !v.IsNull() {
		return v.AsString()
	}
	data, _ := ctyjson.Marshal(v, v.Type())
	return string(data)
}

func parseOverride(path string, local cty.Value, text string) (cty.Value, error) {
	t := local.Type()
	switch t {
	case cty.String, cty.DynamicPseudoType:
		return cty.StringVal(text), nil
	case cty.Bool:
		if text == "true" || text == "false" {
			return cty.BoolVal(text == "true"), nil
		}
	case cty.Number:
		if value, err := ctyjson.Unmarshal([]byte(text), t); err == nil && !value.IsNull() {
			return value, nil
		}
	default:
		wanted := t
		if t.Equals(cty.EmptyTuple) || t.Equals(cty.EmptyObject) {
			var err error
			wanted, err = ctyjson.ImpliedType([]byte(text))
			if err != nil || t.IsTupleType() != wanted.IsTupleType() || t.IsObjectType() != wanted.IsObjectType() {
				break
			}
		}
		if value, err := ctyjson.Unmarshal([]byte(text), wanted); err == nil && !value.IsNull() {
			return value, nil
		}
	}
	return cty.NilVal, fmt.Errorf("invalid override for %q: expected %s", path, t.FriendlyName())
}

var consulCipher = regexp.MustCompile(`^CIPHER[ \t]*(?:\([ \t]*"([^"\n]*)"[ \t]*\)|\[[ \t]*"([^"\n]*)"[ \t]*\])$`)

func decodeConsulCipher(text, key string) (string, error) {
	if match := consulCipher.FindStringSubmatch(text); match != nil {
		value, err := Decrypt(match[1]+match[2], key)
		if err != nil {
			return "", fmt.Errorf("cannot decrypt Consul CIPHER value")
		}
		return value, nil
	}
	return text, nil
}
