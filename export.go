package hclconfig

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	ctyjson "github.com/zclconf/go-cty/cty/json"
	"gopkg.in/yaml.v3"
)

// ExportFile evaluates a complete document, including secrets, before encoding it.
func ExportFile(path, format string) ([]byte, error) {
	if format != "json" && format != "yaml" && format != "properties" {
		return nil, fmt.Errorf("expected format json, yaml, or properties")
	}
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	body, diags := parseBody(src, path)
	if diags.HasErrors() {
		return nil, exportDiagnostic(path, diags, "invalid HCL")
	}
	ctx := newBaseEvalContext(nil)
	cipher, err := resolveCipherSentinel(body, envEncryptionKey())
	if err != nil {
		return nil, err
	}
	if cipher != cty.NilVal {
		ctx.Variables[SentinelCipher] = cipher
	}
	doc, err := evaluateRoot(body, ctx)
	if err != nil {
		return nil, err
	}
	return encodeDocument(path, format, doc, nil)
}

func encodeDocument(path, format string, doc map[string]any, flat map[string]string) ([]byte, error) {
	switch format {
	case "properties":
		if flat != nil {
			return encodePropertyEntries(flat), nil
		}
		return encodeProperties(doc), nil
	case "yaml":
		return yaml.Marshal(yamlNode(doc))
	case "json":
		var out bytes.Buffer
		encoder := json.NewEncoder(&out)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(doc); err != nil {
			return nil, fmt.Errorf("%s: cannot serialize document", path)
		}
		return out.Bytes(), nil
	default:
		return nil, fmt.Errorf("expected format json, yaml, or properties")
	}
}

func exportAttribute(value cty.Value, path string) (any, error) {
	data, err := ctyjson.Marshal(value, value.Type())
	if err != nil {
		return nil, fmt.Errorf("%s: cannot serialize attribute", path)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		return nil, fmt.Errorf("%s: cannot serialize attribute", path)
	}
	return decoded, nil
}

// Keep JSON numbers as text, including integers outside the int64 range.
func yamlNode(value any) *yaml.Node {
	switch v := value.(type) {
	case map[string]any:
		n := &yaml.Node{Kind: yaml.MappingNode}
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			n.Content = append(n.Content, yamlNode(k), yamlNode(v[k]))
		}
		return n
	case labeledBodies:
		return yamlNode([]any(v))
	case []any:
		n := &yaml.Node{Kind: yaml.SequenceNode}
		for _, elem := range v {
			n.Content = append(n.Content, yamlNode(elem))
		}
		return n
	case json.Number:
		tag := "!!int"
		if strings.ContainsAny(v.String(), ".eE") {
			tag = "!!float"
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: v.String()}
	case string:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v, Style: yaml.DoubleQuotedStyle}
	case bool:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: fmt.Sprint(v)}
	default:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}
	}
}

func exportDiagnostic(path string, ds hcl.Diagnostics, message string) error {
	for _, d := range ds {
		if d.Severity == hcl.DiagError && d.Subject != nil {
			return fmt.Errorf("%s: %s", d.Subject.String(), message)
		}
	}
	return fmt.Errorf("%s: %s", path, message)
}

type evaluatedBlock struct {
	block     *hclsyntax.Block
	body      map[string]any
	reference cty.Value
}

type attributeOverride func(*hclsyntax.Body, string, cty.Value) (cty.Value, any, error)

func evaluateRoot(body *hclsyntax.Body, ctx *hcl.EvalContext) (map[string]any, error) {
	return evaluateDocument(body, ctx, nil)
}

func evaluateDocument(body *hclsyntax.Body, ctx *hcl.EvalContext, override attributeOverride) (map[string]any, error) {
	attrs, _ := body.JustAttributes()
	var blocks []*hcl.Block
	var infos []blockInfo
	groups := map[string][]int{}
	for i, b := range body.Blocks {
		if _, ok := attrs[b.Type]; ok {
			return nil, fmt.Errorf("%s: attribute and block share a name", b.TypeRange.String())
		}
		info := blockInfo{typeName: b.Type, index: i}
		if len(b.Labels) > 0 {
			info.label = b.Labels[0]
		}
		infos = append(infos, info)
		groups[info.key()] = append(groups[info.key()], i)
		blocks = append(blocks, &hcl.Block{Type: b.Type, Labels: b.Labels, Body: b.Body})
	}
	deps := buildDependencyGraph(blocks, infos, attrs)
	for name := range attrs {
		infos = append(infos, blockInfo{typeName: name, isAttr: true})
	}
	order, err := topoSort(infos, deps)
	if err != nil {
		return nil, fmt.Errorf("%s: circular dependency", body.Range().String())
	}
	values := map[string]any{}
	evaluated := make([]evaluatedBlock, len(blocks))
	for _, key := range order {
		if attr, ok := attrs[key]; ok {
			v, d := attr.Expr.Value(ctx)
			if d.HasErrors() {
				return nil, exportDiagnostic(attr.Range.Filename, d, "evaluation failed")
			}
			v, values[key], err = evaluateAttribute(body, key, v, override)
			if err != nil {
				return nil, err
			}
			ctx.Variables[key] = v
			continue
		}
		for _, i := range groups[key] {
			b := body.Blocks[i]
			doc, ref, err := evaluateNested(b.Body, ctx, override)
			if err != nil {
				return nil, err
			}
			evaluated[i] = evaluatedBlock{b, doc, ref}
		}
		typ := blocks[groups[key][0]].Type
		var ready []evaluatedBlock
		for _, item := range evaluated {
			if item.block != nil && item.block.Type == typ {
				ready = append(ready, item)
			}
		}
		ctx.Variables[typ] = documentBlockReference(ready, override != nil)
	}
	addBlockOutput(values, evaluated)
	return values, nil
}

func evaluateAttribute(body *hclsyntax.Body, name string, value cty.Value, override attributeOverride) (cty.Value, any, error) {
	if override != nil {
		return override(body, name, value)
	}
	decoded, err := exportAttribute(value, body.Range().Filename)
	return value, decoded, err
}

func evaluateNested(body *hclsyntax.Body, ctx *hcl.EvalContext, override attributeOverride) (map[string]any, cty.Value, error) {
	values := map[string]any{}
	refs := map[string]cty.Value{}
	for name, a := range body.Attributes {
		v, d := a.Expr.Value(ctx)
		if d.HasErrors() {
			return nil, cty.NilVal, exportDiagnostic(a.Range().Filename, d, "evaluation failed")
		}
		v, decoded, err := evaluateAttribute(body, name, v, override)
		if err != nil {
			return nil, cty.NilVal, err
		}
		values[name] = decoded
		refs[name] = v
	}
	var items []evaluatedBlock
	byType := map[string][]evaluatedBlock{}
	for _, b := range body.Blocks {
		if _, ok := values[b.Type]; ok {
			return nil, cty.NilVal, fmt.Errorf("%s: attribute and block share a name", b.TypeRange.String())
		}
		doc, ref, err := evaluateNested(b.Body, ctx, override)
		if err != nil {
			return nil, cty.NilVal, err
		}
		item := evaluatedBlock{b, doc, ref}
		items = append(items, item)
		byType[b.Type] = append(byType[b.Type], item)
	}
	addBlockOutput(values, items)
	for typ, group := range byType {
		refs[typ] = documentBlockReference(group, override != nil)
	}
	return values, cty.ObjectVal(refs), nil
}

// Resolved references group blocks by their complete label paths and retain
// the order of repeated declarations at each path.
func documentBlockReference(items []evaluatedBlock, resolved bool) cty.Value {
	if !resolved {
		return blockReference(items)
	}

	root := &referenceGroup{}
	for _, item := range items {
		group := root
		for _, label := range item.block.Labels {
			if group.labels == nil {
				group.labels = map[string]*referenceGroup{}
			}
			if group.labels[label] == nil {
				group.labels[label] = &referenceGroup{}
			}
			group = group.labels[label]
		}
		group.bodies = append(group.bodies, item.reference)
	}
	return root.value()
}

type referenceGroup struct {
	labels map[string]*referenceGroup
	bodies []cty.Value
}

func (g *referenceGroup) value() cty.Value {
	if len(g.labels) == 0 {
		if len(g.bodies) == 1 {
			return g.bodies[0]
		}
		return cty.TupleVal(g.bodies)
	}
	refs := map[string]cty.Value{}
	for label, group := range g.labels {
		if len(g.bodies) != 0 && strings.HasPrefix(label, "$") {
			label = "$" + label
		}
		refs[label] = group.value()
	}
	if len(g.bodies) != 0 {
		refs["$blocks"] = (&referenceGroup{bodies: g.bodies}).value()
	}
	return cty.ObjectVal(refs)
}

func blockReference(items []evaluatedBlock) cty.Value {
	labels := map[string]cty.Value{}
	var refs []cty.Value
	for _, item := range items {
		refs = append(refs, item.reference)
		if len(item.block.Labels) > 0 {
			labels[item.block.Labels[0]] = item.reference
		}
	}
	if len(labels) > 0 {
		return cty.ObjectVal(labels)
	}
	if len(refs) == 1 {
		return refs[0]
	}
	return cty.TupleVal(refs)
}

// labeledBodies marks the arrays whose zero index has a properties alias.
type labeledBodies []any

type blockGroup struct {
	bodies []any
	labels map[string]*blockGroup
}

func (g *blockGroup) add(labels []string, body map[string]any) {
	for _, label := range labels {
		if strings.HasPrefix(label, "$") {
			label = "$" + label
		}
		if g.labels == nil {
			g.labels = make(map[string]*blockGroup)
		}
		if g.labels[label] == nil {
			g.labels[label] = &blockGroup{}
		}
		g = g.labels[label]
	}
	g.bodies = append(g.bodies, body)
}

func (g *blockGroup) output(root bool) any {
	if len(g.labels) == 0 {
		if root {
			return g.bodies
		}
		return labeledBodies(g.bodies)
	}
	out := make(map[string]any, len(g.labels)+1)
	for label, child := range g.labels {
		out[label] = child.output(false)
	}
	if len(g.bodies) > 0 {
		if root {
			out["$unlabeled"] = g.bodies
		} else {
			out["$blocks"] = labeledBodies(g.bodies)
		}
	}
	return out
}

func addBlockOutput(values map[string]any, items []evaluatedBlock) {
	groups := map[string]*blockGroup{}
	for _, item := range items {
		typ := item.block.Type
		if groups[typ] == nil {
			groups[typ] = &blockGroup{}
		}
		groups[typ].add(item.block.Labels, item.body)
	}
	for typ, group := range groups {
		values[typ] = group.output(true)
	}
}
