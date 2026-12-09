package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type launcherSetting struct {
	flag, fallback, help, env string
}

var launcherSettings = []launcherSetting{
	{"app-name", "", "application selector (defaults to executable basename)", "APP_NAME"},
	{"app-env", "default", "environment selector", "APP_ENV"},
	{"consul-addr", "", "Consul HTTP address (empty selects local mode)", "CONSUL_ADDR"},
	{"consul-token", "", "Consul ACL token", "CONSUL_TOKEN"},
	{"consul-token-file", "", "file containing the Consul ACL token", "CONSUL_TOKEN_FILE"},
	{"watch", "false", "watch for Consul restart requests", "HCLCONFIG_WATCH"},
	{"watch-interval", "5s", "interval between Consul polls", "HCLCONFIG_WATCH_INTERVAL"},
	{"shutdown-timeout", "10s", "time to wait before killing the child", "HCLCONFIG_SHUTDOWN_TIMEOUT"},
}

type launchConfig struct {
	consul             *consulBackend
	key                string
	selectors          []string
	environ            []string
	watch              bool
	interval, shutdown time.Duration
}

func newLauncherFlags() *flag.FlagSet {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: hclconfig run [options] -- <executable> [arguments...]")
		fmt.Fprintln(fs.Output(), "Local mode inherits the shell environment. Set --consul-addr or CONSUL_ADDR for Consul mode.")
		fs.PrintDefaults()
	}
	for _, setting := range launcherSettings {
		help := setting.help + " (env " + setting.env + ")"
		if setting.flag == "watch" {
			fs.Bool(setting.flag, false, help)
		} else {
			fs.String(setting.flag, setting.fallback, help)
		}
	}
	fs.String("key", "", "base64-encoded decryption key (env APP_SECRET)")
	fs.String("key-file", "", "file containing the decryption key (env APP_SECRET_FILE)")
	return fs
}

func loadLauncher(fs *flag.FlagSet, executable string, environ []string) (*launchConfig, error) {
	env := make(map[string]string, len(environ))
	for _, entry := range environ {
		name, value, ok := strings.Cut(entry, "=")
		if ok {
			if runtime.GOOS == "windows" {
				name = strings.ToUpper(name)
			}
			env[name] = value
		}
	}
	flags := map[string]string{}
	fs.Visit(func(fl *flag.Flag) { flags[fl.Name] = fl.Value.String() })
	values := map[string]string{}
	for _, spec := range launcherSettings {
		values[spec.flag] = spec.fallback
		if val := env[spec.env]; val != "" {
			values[spec.flag] = val
		}
		if val, ok := flags[spec.flag]; ok {
			values[spec.flag] = val
		}
	}
	c := &launchConfig{environ: environ}
	var err error
	if c.watch, err = strconv.ParseBool(values["watch"]); err != nil {
		return nil, fmt.Errorf("watch must be a boolean")
	}
	if c.interval, err = positiveDuration("watch-interval", values["watch-interval"]); err != nil {
		return nil, err
	}
	if c.shutdown, err = positiveDuration("shutdown-timeout", values["shutdown-timeout"]); err != nil {
		return nil, err
	}
	addr := values["consul-addr"]
	if addr == "" {
		if c.watch {
			return nil, fmt.Errorf("watch requires a Consul address (--consul-addr or CONSUL_ADDR)")
		}
		if name, ok := flags["app-name"]; ok {
			c.selectors = append(c.selectors, "APP_NAME="+name)
		}
		if scope, ok := flags["app-env"]; ok {
			c.selectors = append(c.selectors, "APP_ENV="+scope)
		}
		return c, nil
	}

	if c.key, err = loadDecryptionKey(flags, env); err != nil {
		return nil, err
	}
	app, explicitApp := flags["app-name"]
	if !explicitApp {
		app = values["app-name"]
		if app == "" {
			app = filepath.Base(executable)
			if runtime.GOOS == "windows" && strings.EqualFold(filepath.Ext(app), ".exe") {
				app = strings.TrimSuffix(app, filepath.Ext(app))
			}
		}
	}
	scope := values["app-env"]
	if !validSelector(app) {
		return nil, fmt.Errorf("app-name must be a single nonempty Consul KV path segment")
	}
	if !validSelector(scope) {
		return nil, fmt.Errorf("app-env must be a single nonempty Consul KV path segment")
	}

	token, file := values["consul-token"], values["consul-token-file"]
	_, tokenFlag := flags["consul-token"]
	_, fileFlag := flags["consul-token-file"]
	if fileFlag && file == "" {
		return nil, fmt.Errorf("Consul token file path is empty")
	}
	if file != "" && (fileFlag || !tokenFlag) {
		token, err = readKeyFile("Consul token file", file)
		if err != nil {
			return nil, err
		}
	}
	c.selectors = []string{"APP_NAME=" + app, "APP_ENV=" + scope}
	c.consul, err = newConsulBackend(addr, app, scope, token)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func validSelector(value string) bool {
	return strings.TrimSpace(value) != "" && value != "." && value != ".." &&
		!strings.ContainsAny(value, "/\\") && utf8.ValidString(value) &&
		strings.IndexFunc(value, unicode.IsControl) < 0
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
	case env["APP_SECRET_FILE"] != "":
		return readKeyFile("decryption key file", env["APP_SECRET_FILE"])
	case env["APP_SECRET"] != "":
		return env["APP_SECRET"], nil
	}
	const mounted = "/run/secrets/APP_SECRET"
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
