package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/caster-zip/hclconfig"
)

type launcherFlags struct {
	fs                   *flag.FlagSet
	config, key, keyFile string
	resolve              bool
	sets                 map[string]string
}

type launcherSetting struct {
	path, flag, env, defaultValue, help string
}

var launcherSettings = []launcherSetting{
	{"consul.addr", "consul-addr", "CONSUL_ADDR", "", "Consul HTTP address"},
	{"consul.prefix", "consul-prefix", "CONSUL_PREFIX", "", "Consul KV prefix"},
	{"consul.token", "consul-token", "CONSUL_HTTP_TOKEN", "", "Consul ACL token"},
	{"consul.token_file", "consul-token-file", "CONSUL_HTTP_TOKEN_FILE", "", "file containing the Consul ACL token"},
	{"consul.restart_key", "consul-restart-key", "CONSUL_RESTART_KEY", "_restart", "restart key under the Consul prefix"},
	{"hclconfig.backend", "backend", "HCLCONFIG_BACKEND", "", "configuration backend (local or consul)"},
	{"hclconfig.delivery", "delivery", "HCLCONFIG_DELIVERY", "file", "application delivery (file or env)"},
	{"hclconfig.format", "format", "HCLCONFIG_FORMAT", "json", "file format (json, yaml, properties)"},
	{"hclconfig.env_prefix", "env-prefix", "HCLCONFIG_ENV_PREFIX", "", "prefix for application environment names"},
	{"hclconfig.output_dir", "output-dir", "HCLCONFIG_OUTPUT_DIR", "", "parent directory for generated configuration"},
	{"hclconfig.output", "output", "HCLCONFIG_OUTPUT", "", "exact generated configuration path"},
	{"hclconfig.watch", "watch", "HCLCONFIG_WATCH", "false", "watch for Consul restart requests"},
	{"hclconfig.watch_interval", "watch-interval", "HCLCONFIG_WATCH_INTERVAL", "5s", "interval between Consul polls"},
	{"hclconfig.shutdown_timeout", "shutdown-timeout", "HCLCONFIG_SHUTDOWN_TIMEOUT", "10s", "time to wait before killing the child"},
}

func newLauncherFlags(command string) *launcherFlags {
	f := &launcherFlags{fs: flag.NewFlagSet(command, flag.ContinueOnError), sets: map[string]string{}}
	for _, setting := range launcherSettings {
		if command == "read" && (setting.path == "hclconfig.watch" || setting.path == "hclconfig.watch_interval" ||
			setting.path == "hclconfig.shutdown_timeout" || strings.HasPrefix(setting.path, "hclconfig.output") ||
			setting.path == "hclconfig.delivery") {
			continue
		}
		if setting.flag == "watch" {
			f.fs.Bool(setting.flag, false, setting.help)
		} else {
			f.fs.String(setting.flag, setting.defaultValue, setting.help)
		}
	}
	f.fs.StringVar(&f.key, "key", "", "base64-encoded decryption key")
	f.fs.StringVar(&f.keyFile, "key-file", "", "file containing the decryption key")
	if command == "run" {
		f.fs.StringVar(&f.config, "c", "", "local HCL file")
	} else {
		f.fs.BoolVar(&f.resolve, "resolve", false, "apply launcher overrides")
	}
	f.fs.Func("set", "override a setting (path=value, repeatable)", func(arg string) error {
		key, value, ok := splitSetting(arg)
		if !ok || key == "" {
			// flag.Func includes the full argument in its error, so defer validation.
			f.sets[""] = ""
			return nil
		}
		f.sets[key] = value
		return nil
	})
	return f
}

func splitSetting(arg string) (string, string, bool) {
	quoted, escaped := false, false
	for i, r := range arg {
		switch {
		case escaped:
			escaped = false
		case quoted && r == '\\':
			escaped = true
		case r == '"':
			quoted = !quoted
		case r == '=' && !quoted:
			return arg[:i], arg[i+1:], true
		}
	}
	return "", "", false
}

type launchConfig struct {
	source                                         *hclconfig.ResolutionSource
	consul                                         *consulBackend
	environ, sets                                  map[string]string
	envPrefix, delivery, format, outputDir, output string
	watch                                          bool
	interval, shutdown                             time.Duration
}

func environment() map[string]string {
	env := map[string]string{}
	for _, entry := range os.Environ() {
		name, value, ok := strings.Cut(entry, "=")
		if ok {
			env[name] = value
		}
	}
	return env
}

func (f *launcherFlags) load(path string, env map[string]string) (*launchConfig, error) {
	if _, invalid := f.sets[""]; invalid {
		return nil, fmt.Errorf("--set requires path=value")
	}
	flags := map[string]string{}
	f.fs.Visit(func(fl *flag.Flag) { flags[fl.Name] = fl.Value.String() })
	key, err := loadDecryptionKey(flags, env)
	if err != nil {
		return nil, err
	}

	// Overlay each source in order and keep the source rank for paired credentials.
	higher := map[string]string{}
	ranks := map[string]int{}
	values := map[string]string{}
	for _, spec := range launcherSettings {
		values[spec.path] = spec.defaultValue
		names := []string{spec.env}
		switch spec.flag {
		case "consul-addr":
			names = append(names, "CONSUL_HTTP_ADDR")
		case "consul-token":
			names = append(names, "CONSUL_TOKEN")
		case "consul-token-file":
			names = append(names, "CONSUL_TOKEN_FILE")
		}
		for _, name := range names {
			if val := env[name]; val != "" {
				higher[spec.path], ranks[spec.path] = val, 2
				break
			}
		}
		if val, ok := flags[spec.flag]; ok {
			higher[spec.path], ranks[spec.path] = val, 3
		}
	}
	source, bootstrap, err := hclconfig.OpenResolution(path, key, higher)
	if err != nil {
		return nil, err
	}
	for name, value := range bootstrap {
		if _, ok := values[name]; !ok {
			return nil, fmt.Errorf("unknown bootstrap setting %q", name)
		}
		values[name] = value
		if ranks[name] == 0 {
			ranks[name] = 1
		}
	}
	for name, value := range higher {
		values[name] = value
	}

	c := &launchConfig{source: source, environ: env, sets: f.sets,
		envPrefix: values["hclconfig.env_prefix"], delivery: values["hclconfig.delivery"], format: values["hclconfig.format"],
		outputDir: values["hclconfig.output_dir"], output: values["hclconfig.output"]}
	if strings.ContainsAny(c.envPrefix, "=\x00") {
		return nil, fmt.Errorf("invalid environment prefix")
	}
	if c.delivery != "file" && c.delivery != "env" {
		return nil, fmt.Errorf("expected delivery file or env")
	}
	switch c.format {
	case "json", "yaml", "properties":
	default:
		return nil, fmt.Errorf("expected format json, yaml, or properties")
	}
	if c.outputDir != "" && c.output != "" {
		return nil, fmt.Errorf("--output and --output-dir are mutually exclusive")
	}
	if c.delivery == "env" && (c.output != "" || c.outputDir != "") {
		return nil, fmt.Errorf("output paths require file delivery")
	}
	if c.watch, err = strconv.ParseBool(values["hclconfig.watch"]); err != nil {
		return nil, fmt.Errorf("watch must be a boolean")
	}
	if c.interval, err = positiveDuration("watch-interval", values["hclconfig.watch_interval"]); err != nil {
		return nil, err
	}
	if c.shutdown, err = positiveDuration("shutdown-timeout", values["hclconfig.shutdown_timeout"]); err != nil {
		return nil, err
	}

	addr, backend := values["consul.addr"], values["hclconfig.backend"]
	switch backend {
	case "":
		if addr != "" {
			backend = "consul"
		}
	case "local":
	case "consul":
		if addr == "" {
			addr = "http://127.0.0.1:8500"
		}
	default:
		return nil, fmt.Errorf("expected backend local or consul")
	}
	if backend == "consul" {
		token, file := values["consul.token"], values["consul.token_file"]
		if file != "" && ranks["consul.token_file"] >= ranks["consul.token"] {
			token, err = readKeyFile("Consul token file", file)
			if err != nil {
				return nil, err
			}
		} else if file == "" && ranks["consul.token_file"] == 3 {
			return nil, fmt.Errorf("Consul token file path is empty")
		}
		prefix := values["consul.prefix"]
		if prefix == "" {
			base := filepath.Base(path)
			base = strings.TrimSuffix(base, filepath.Ext(base))
			if app := strings.TrimSuffix(base, "config"); app != "" {
				base = app
			}
			prefix = "config/" + base
		}
		c.consul, err = newConsulBackend(addr, prefix, values["consul.restart_key"], token)
		if err != nil {
			return nil, err
		}
	}
	if c.watch && c.consul == nil && f.fs.Name() == "run" {
		return nil, fmt.Errorf("watch requires the Consul backend")
	}
	return c, nil
}

func positiveDuration(name, value string) (time.Duration, error) {
	duration, err := time.ParseDuration(value)
	if err != nil || duration <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration", name)
	}
	return duration, nil
}

func loadDecryptionKey(flags, env map[string]string) (string, error) {
	key, hasKey := flags["key"]
	file, hasFile := flags["key-file"]
	switch {
	case hasKey && hasFile:
		return "", fmt.Errorf("--key and --key-file are mutually exclusive")
	case hasKey:
		return key, nil
	case hasFile:
		return readKeyFile("decryption key file", file)
	case env["HCLCONFIG_KEY_FILE"] != "":
		return readKeyFile("decryption key file", env["HCLCONFIG_KEY_FILE"])
	case env["HCLCONFIG_KEY"] != "":
		return env["HCLCONFIG_KEY"], nil
	}
	const mounted = "/run/secrets/hclconfig_key"
	if _, err := os.Lstat(mounted); os.IsNotExist(err) {
		return "", nil
	}
	return readKeyFile("mounted decryption key file", mounted)
}

func readKeyFile(label, path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", label, err)
	}
	return strings.TrimSpace(string(data)), nil
}
