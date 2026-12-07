package hclconfig

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

func encodeProperties(doc map[string]any) []byte {
	entries := make(map[string]string)
	for key, value := range doc {
		path := propertyPath("", key)
		flattenProperty(entries, path, path, value)
	}
	return encodePropertyEntries(entries)
}

func encodePropertyEntries(entries map[string]string) []byte {
	keys := make([]string, 0, len(entries))
	for key := range entries {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var out strings.Builder
	for _, key := range keys {
		writePropertyText(&out, key, true)
		out.WriteByte('=')
		writePropertyText(&out, entries[key], false)
		out.WriteByte('\n')
	}
	return []byte(out.String())
}

func flattenProperty(entries map[string]string, path, alias string, value any) {
	var text string
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			flattenProperty(entries, propertyPath(path, key), propertyPath(alias, key), child)
		}
		if len(v) != 0 {
			return
		}
		text = "{}"
	case []any:
		for i, child := range v {
			index := "[" + strconv.Itoa(i) + "]"
			flattenProperty(entries, path+index, alias+index, child)
		}
		if len(v) != 0 {
			return
		}
		text = "[]"
	case labeledBodies:
		for i, body := range v {
			index := "[" + strconv.Itoa(i) + "]"
			short := alias
			if i != 0 {
				short += index
			}
			flattenProperty(entries, path+index, short, body)
		}
		return
	case nil:
		text = "null"
	default:
		text = fmt.Sprint(v)
	}
	entries[path] = text
	entries[alias] = text
}

func propertyPath(parent, key string) string {
	if key == "" || strings.ContainsAny(key, ".[]\"\\") || strings.IndexFunc(key, unicode.IsSpace) >= 0 {
		return parent + "[" + strconv.Quote(key) + "]"
	}
	if parent == "" {
		return key
	}
	return parent + "." + key
}

func writePropertyText(out *strings.Builder, text string, key bool) {
	for i, r := range text {
		switch r {
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		case '\f':
			out.WriteString(`\f`)
		default:
			if r < ' ' || r == 0x7f {
				fmt.Fprintf(out, `\u%04x`, r)
				continue
			}
			if r == '\\' || (r == ' ' && (key || i == 0)) ||
				(key && strings.ContainsRune(":=#!", r)) {
				out.WriteByte('\\')
			}
			out.WriteRune(r)
		}
	}
}
