package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/caster-zip/hclconfig"
	"github.com/caster-zip/hclconfig/internal/consulvalue"
)

const restartKey = "_restart"

type consulBackend struct {
	client          *http.Client
	endpoint, token string
	prefixes        []string
}

func newConsulBackend(addr, app, scope, token string) (*consulBackend, error) {
	if !strings.Contains(addr, "://") {
		addr = "http://" + addr
	}
	base, err := url.Parse(addr)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Hostname() == "" ||
		base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return nil, fmt.Errorf("invalid Consul address")
	}

	appRoot := "config/app/" + app + "/"
	prefixes := []string{appRoot + scope + "/", "config/shared/" + scope + "/"}
	if scope != "default" {
		prefixes = []string{prefixes[0], appRoot + "default/", prefixes[1], "config/shared/default/"}
	}
	endpoint := strings.TrimRight(base.String(), "/") + "/v1/kv/"
	client := &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &consulBackend{client: client, endpoint: endpoint, token: token, prefixes: prefixes}, nil
}

type consulSnapshot struct {
	values     map[string]string
	generation string
}

func (b *consulBackend) snapshot(ctx context.Context) (consulSnapshot, error) {
	s := consulSnapshot{values: map[string]string{}}
	for i, prefix := range b.prefixes {
		layer, err := b.fetch(ctx, prefix)
		if err != nil {
			return consulSnapshot{}, err
		}
		if i == 0 {
			s.generation = layer[restartKey]
		}
		delete(layer, restartKey)
		for name, value := range layer {
			if _, exists := s.values[name]; !exists {
				s.values[name] = value
			}
		}
	}
	return s, nil
}

func (b *consulBackend) fetch(ctx context.Context, prefix string) (map[string]string, error) {
	escaped := strings.Split(prefix, "/")
	for i, segment := range escaped {
		escaped[i] = url.PathEscape(segment)
	}
	endpoint := b.endpoint + strings.Join(escaped, "/") + "?recurse"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("constructing Consul request: %w", err)
	}
	if b.token != "" {
		req.Header.Set("X-Consul-Token", b.token)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		// Transport errors can contain request headers or URLs.
		if errors.Is(err, context.Canceled) {
			return nil, context.Canceled
		}
		return nil, fmt.Errorf("Consul KV request failed")
	}
	defer resp.Body.Close()
	if strings.EqualFold(resp.Header.Get("X-Consul-Results-Filtered-By-ACLs"), "true") {
		return nil, fmt.Errorf("Consul ACLs filtered the KV response")
	}
	switch resp.StatusCode {
	case http.StatusNotFound:
		return nil, nil
	case http.StatusOK:
	default:
		return nil, fmt.Errorf("Consul KV request returned HTTP %d", resp.StatusCode)
	}
	var entries []struct {
		Key   string
		Value json.RawMessage
	}
	decoder := json.NewDecoder(resp.Body)
	if err := decoder.Decode(&entries); err != nil || entries == nil || decoder.Decode(new(any)) != io.EOF {
		return nil, fmt.Errorf("malformed Consul KV response")
	}
	seen := map[string]bool{}
	values := map[string]string{}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Key, prefix) || seen[entry.Key] || len(entry.Value) == 0 {
			return nil, fmt.Errorf("malformed Consul KV response key")
		}
		seen[entry.Key] = true
		var value []byte
		if entry.Value[0] != '"' && !bytes.Equal(entry.Value, []byte("null")) ||
			json.Unmarshal(entry.Value, &value) != nil || !utf8.Valid(value) {
			return nil, fmt.Errorf("malformed Consul KV value")
		}
		if len(value) == 0 && strings.HasSuffix(entry.Key, "/") {
			continue
		}
		relative := strings.TrimPrefix(entry.Key, prefix)
		if relative == "" {
			return nil, fmt.Errorf("malformed Consul KV response key")
		}
		values[relative] = string(value)
	}
	return values, nil
}

func (s consulSnapshot) environment(key string) (map[string]string, error) {
	env := make(map[string]string, len(s.values))
	for relative, value := range s.values {
		name := strings.Map(func(r rune) rune {
			if unicode.IsPunct(r) || unicode.IsSymbol(r) {
				return '_'
			}
			return unicode.ToUpper(r)
		}, relative)
		for i, r := range name {
			if r != '_' && (r < 'A' || r > 'Z') && (i == 0 || r < '0' || r > '9') {
				return nil, fmt.Errorf("invalid environment name for Consul key %q", relative)
			}
		}
		if _, exists := env[name]; exists {
			return nil, fmt.Errorf("Consul keys collide on environment name %q", name)
		}
		if ciphertext, ok := consulvalue.Ciphertext(value); ok {
			plain, err := hclconfig.Decrypt(ciphertext, key)
			if err != nil {
				return nil, fmt.Errorf("cannot decrypt Consul CIPHER value for %q", name)
			}
			value = plain
		}
		if strings.ContainsRune(value, 0) {
			return nil, fmt.Errorf("environment value for %q contains NUL", name)
		}
		env[name] = value
	}
	return env, nil
}
