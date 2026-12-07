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
	"unicode/utf8"

	"github.com/caster-zip/hclconfig"
)

type consulBackend struct {
	client                           *http.Client
	endpoint, prefix, restart, token string
}

func newConsulBackend(addr, prefix, restart, token string) (*consulBackend, error) {
	if !strings.Contains(addr, "://") {
		addr = "http://" + addr
	}
	base, err := url.Parse(addr)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Hostname() == "" ||
		base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return nil, fmt.Errorf("invalid Consul address")
	}

	prefix = strings.Trim(prefix, "/")
	if prefix == "" {
		return nil, fmt.Errorf("Consul prefix is empty")
	}
	prefix += "/"
	restart = strings.TrimPrefix(restart, "/")
	if !strings.HasPrefix(restart, prefix) {
		restart = prefix + restart
	}
	if restart == prefix {
		return nil, fmt.Errorf("Consul restart key is empty")
	}
	segments := strings.Split(prefix, "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}
	endpoint := strings.TrimRight(base.String(), "/") + "/v1/kv/" + strings.Join(segments, "/") + "?recurse"
	client := &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &consulBackend{client, endpoint, prefix, restart, token}, nil
}

type consulSnapshot struct {
	values     map[string]string
	generation string
}

func (b *consulBackend) snapshot(ctx context.Context) (consulSnapshot, error) {
	s := consulSnapshot{values: map[string]string{}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.endpoint, nil)
	if err != nil {
		return s, fmt.Errorf("constructing Consul request: %w", err)
	}
	if b.token != "" {
		req.Header.Set("X-Consul-Token", b.token)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		// Transport errors can contain request headers or URLs.
		if errors.Is(err, context.Canceled) {
			return s, context.Canceled
		}
		return s, fmt.Errorf("Consul KV request failed")
	}
	defer resp.Body.Close()
	if strings.EqualFold(resp.Header.Get("X-Consul-Results-Filtered-By-ACLs"), "true") {
		return s, fmt.Errorf("Consul ACLs filtered the KV response")
	}
	switch resp.StatusCode {
	case http.StatusNotFound:
		return s, nil
	case http.StatusOK:
	default:
		return s, fmt.Errorf("Consul KV request returned HTTP %d", resp.StatusCode)
	}
	var entries []struct {
		Key   string
		Value json.RawMessage
	}
	decoder := json.NewDecoder(resp.Body)
	if err := decoder.Decode(&entries); err != nil || entries == nil || decoder.Decode(new(any)) != io.EOF {
		return s, fmt.Errorf("malformed Consul KV response")
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Key, b.prefix) || entry.Key == b.prefix || seen[entry.Key] || len(entry.Value) == 0 {
			return s, fmt.Errorf("malformed Consul KV response key")
		}
		seen[entry.Key] = true
		var value []byte
		if entry.Value[0] != '"' && !bytes.Equal(entry.Value, []byte("null")) ||
			json.Unmarshal(entry.Value, &value) != nil || !utf8.Valid(value) {
			return s, fmt.Errorf("malformed Consul KV value")
		}
		if entry.Key == b.restart {
			s.generation = string(value)
		} else {
			s.values[strings.TrimPrefix(entry.Key, b.prefix)] = string(value)
		}
	}
	return s, nil
}

func (c *launchConfig) resolve(snapshot consulSnapshot) (*hclconfig.ResolvedDocument, error) {
	overrides := hclconfig.ResolutionOverrides{
		CLI: c.sets, Consul: snapshot.values, Environment: c.environ, EnvPrefix: c.envPrefix,
	}
	if c.consul != nil {
		overrides.RestartKey = strings.TrimPrefix(c.consul.restart, c.consul.prefix)
	}
	return c.source.Resolve(overrides)
}

func (c *launchConfig) snapshot(ctx context.Context) (consulSnapshot, error) {
	if c.consul == nil {
		return consulSnapshot{}, nil
	}
	return c.consul.snapshot(ctx)
}
