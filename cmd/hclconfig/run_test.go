package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const launcherTestPattern = "-test.run=^TestLauncherProcess$"

func TestLauncherProcess(t *testing.T) {
	args := testChildArgs(os.Args)
	if len(args) == 0 {
		return
	}
	switch args[0] {
	case "run":
		os.Exit(cmdRun(args[1:]))
	case "read":
		os.Exit(cmdRead(args[1:]))
	case "inspect":
		path := os.Getenv("CONFIG_FILE")
		var body []byte
		if path != "" {
			var err error
			body, err = os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
		}
		wd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		info := childInfo{path, string(body), os.Getenv("APP_NAME"), wd, args[1:]}
		for _, name := range []string{"HCLCONFIG_KEY", "HCLCONFIG_KEY_FILE", "CONSUL_HTTP_TOKEN",
			"CONSUL_HTTP_TOKEN_FILE", "CONSUL_TOKEN", "CONSUL_TOKEN_FILE"} {
			if _, ok := os.LookupEnv(name); ok {
				t.Errorf("child inherited %s", name)
				os.Exit(90)
			}
		}
		if err := json.NewEncoder(os.Stdout).Encode(info); err != nil {
			t.Fatal(err)
		}
		os.Exit(23)
	case "watch", "ignore":
		incoming := make(chan os.Signal, 1)
		if args[0] == "ignore" {
			signal.Ignore(syscall.SIGTERM)
		} else {
			signal.Notify(incoming, syscall.SIGTERM, os.Interrupt)
		}
		value := os.Getenv("VALUE")
		if path := os.Getenv("CONFIG_FILE"); path != "" {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var doc struct{ Value json.Number }
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			value = doc.Value.String()
		}
		appendLog(t, args[1], "start "+value)
		sig := <-incoming
		appendLog(t, args[1], "stop "+sig.String())
		os.Exit(23)
	}
}

func testChildArgs(args []string) []string {
	for i, arg := range args {
		if arg == "--" && i+1 < len(args) {
			return args[i+1:]
		}
	}
	return nil
}

type childInfo struct {
	Path, Body, Name, Dir string
	Args                  []string
}

func launcherCommand(t *testing.T, dir string, args ...string) *exec.Cmd {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binary, append([]string{launcherTestPattern, "--"}, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{}
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		name = strings.ToUpper(name)
		if !strings.HasPrefix(name, "HCLCONFIG_") && !strings.HasPrefix(name, "CONSUL_") &&
			name != "CONFIG_FILE" && name != "APP_NAME" && name != "VALUE" {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	return cmd
}

func childArgs(t *testing.T, args ...string) []string {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return append([]string{binary, launcherTestPattern, "--"}, args...)
}

func TestRunDelivery(t *testing.T) {
	for _, tc := range []struct {
		name, delivery, format, expected string
		fixed                            bool
	}{
		{"json", "file", "json", `"name": "  001  "`, false},
		{"yaml", "file", "yaml", `"name": "  001  "`, false},
		{"properties", "file", "properties", `name=\  001  `, false},
		{"exact", "file", "json", `"name": "  001  "`, true},
		{"environment", "env", "json", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			app := childArgs(t, "inspect", "{config}", "prefix-{config}", "two words", "{config}")
			configName := strings.TrimSuffix(filepath.Base(app[0]), ".exe") + "config.hcl"
			writeFixture(t, filepath.Join(dir, configName), `name = "local"`)
			writeFixture(t, filepath.Join(dir, "key"), "  ignored key  \n")
			flags := []string{"run", "--delivery", tc.delivery, "--format", tc.format, "--env-prefix", "APP_",
				"--set", "name=  001  "}
			exact := filepath.Join(dir, "exact location")
			switch {
			case tc.fixed:
				flags = append(flags, "--output", "exact location")
			case tc.delivery == "file":
				flags = append(flags, "--output-dir", ".")
			}
			cmd := launcherCommand(t, dir, append(flags, app...)...)
			cmd.Env = append(cmd.Env, "HCLCONFIG_KEY_FILE="+filepath.Join(dir, "key"), "HCLCONFIG_KEY=key",
				"CONSUL_HTTP_TOKEN=token", "CONSUL_HTTP_TOKEN_FILE=tokenfile", "CONSUL_TOKEN=alias", "CONSUL_TOKEN_FILE=aliasfile")
			out, err := cmd.Output()
			if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 23 {
				t.Fatalf("unexpected result %v: %s", err, out)
			}
			var info childInfo
			if err := json.Unmarshal(out, &info); err != nil {
				t.Fatalf("invalid child output %q: %v", out, err)
			}
			if got, _ := filepath.EvalSymlinks(info.Dir); !samePath(got, dir) {
				t.Errorf("child directory %q differs from %q", got, dir)
			}
			if len(info.Args) != 4 || info.Args[1] != "prefix-{config}" || info.Args[2] != "two words" {
				t.Fatalf("child arguments = %#v", info.Args)
			}
			if tc.delivery == "env" {
				if info.Path != "" || info.Name != "  001  " || info.Args[0] != "{config}" {
					t.Fatalf("unexpected env delivery: %#v", info)
				}
				return
			}
			if !filepath.IsAbs(info.Path) || info.Args[0] != info.Path || info.Args[3] != info.Path ||
				!strings.Contains(info.Body, tc.expected) || info.Name != "" {
				t.Fatalf("unexpected file delivery: %#v", info)
			}
			if tc.fixed && !samePath(info.Path, exact) || !tc.fixed && filepath.Ext(info.Path) != "."+tc.format {
				t.Errorf("file path = %q", info.Path)
			}
			if _, err := os.Stat(info.Path); !os.IsNotExist(err) {
				t.Fatalf("generated config still present: %v", err)
			}
			if !tc.fixed {
				if _, err := os.Stat(filepath.Dir(info.Path)); !os.IsNotExist(err) {
					t.Fatalf("temporary directory still present: %v", err)
				}
			}
			if tc.fixed {
				writeFixture(t, exact, "preexisting")
				cmd := launcherCommand(t, dir, append(flags, app...)...)
				if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "already exists") {
					t.Fatalf("existing path accepted: %v %q", err, out)
				}
				data, err := os.ReadFile(exact)
				if err != nil || string(data) != "preexisting" {
					t.Fatalf("existing output altered: %q (%v)", data, err)
				}
			}
		})
	}
}

func samePath(a, b string) bool {
	x, errA := filepath.EvalSymlinks(a)
	y, errB := filepath.EvalSymlinks(b)
	if errA == nil && errB == nil {
		return x == y
	}
	return a == b
}

func TestReadResolvePreview(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, "app.hcl"), `value = { "a=b" = 1 }
hclconfig { format = "properties" }`)
	cmd := launcherCommand(t, dir, "read", "--resolve", "--set", `value["a=b"]=4`, "app.hcl")
	out, err := cmd.CombinedOutput()
	if err != nil || string(out) != "value[\"a\\=b\"]=4\n" {
		t.Fatalf("resolved read = %q (%v)", out, err)
	}
	cmd = launcherCommand(t, dir, "read", "app.hcl")
	if out, err = cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), `"hclconfig"`) ||
		!strings.Contains(string(out), `"a=b": 1`) {
		t.Fatalf("plain read = %q (%v)", out, err)
	}
}

func appendLog(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = fmt.Fprintln(f, line)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("writing process log: %v %v", err, closeErr)
	}
}

func waitFor(t *testing.T, check func() bool, description string) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + description)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type watchFixture struct {
	mu                sync.Mutex
	requests, status  int
	generation, value string
}

func (f *watchFixture) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	if f.status != 0 {
		w.WriteHeader(f.status)
		return
	}
	items := []fakeKV{{"config/app/value", []byte(f.value)}}
	if f.generation != "" {
		items = append(items, fakeKV{"config/app/_restart", []byte(f.generation)})
	}
	json.NewEncoder(w).Encode(items)
}

func (f *watchFixture) update(generation, value string, status int) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.generation, f.value, f.status = generation, value, status
	return f.requests
}

func (f *watchFixture) waitPolls(t *testing.T, after, n int) {
	t.Helper()
	waitFor(t, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.requests >= after+n
	}, "Consul polls")
}

type watchProcess struct {
	cmd         *exec.Cmd
	done        chan error
	log, stderr string
}

func startWatchProcess(t *testing.T, dir string, args ...string) *watchProcess {
	t.Helper()
	log := filepath.Join(t.TempDir(), "child.log")
	errLog := filepath.Join(t.TempDir(), "launcher.log")
	stderr, err := os.Create(errLog)
	if err != nil {
		t.Fatal(err)
	}
	cmd := launcherCommand(t, dir, append(args, log)...)
	cmd.Stderr = stderr
	err = cmd.Start()
	stderr.Close()
	if err != nil {
		t.Fatal(err)
	}
	result := &watchProcess{cmd, make(chan error, 1), log, errLog}
	reaped := make(chan struct{})
	go func() {
		result.done <- cmd.Wait()
		close(reaped)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-reaped:
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
			<-reaped
		}
	})
	return result
}

func (p *watchProcess) starts() int {
	data, _ := os.ReadFile(p.log)
	return strings.Count(string(data), "start ")
}

func (p *watchProcess) stop(t *testing.T, want int) {
	t.Helper()
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-p.done:
		if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != want {
			log, _ := os.ReadFile(p.stderr)
			t.Fatalf("launcher exit = %v, want %d (%s)", err, want, log)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("launcher did not exit after SIGTERM")
	}
}

func TestWatchReplicasAndInvalidGeneration(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX process signals")
	}
	fixture := &watchFixture{generation: "first", value: "1"}
	server := httptest.NewServer(http.HandlerFunc(fixture.serve))
	defer server.Close()
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, "appconfig.hcl"), "value = 0")
	args := append([]string{"run", "-c", "appconfig.hcl", "--delivery", "env", "--consul-addr", server.URL,
		"--watch", "--watch-interval", "30ms", "--shutdown-timeout", "1s"}, childArgs(t, "watch")...)
	a := startWatchProcess(t, dir, args...)
	b := startWatchProcess(t, dir, args...)
	waitFor(t, func() bool { return a.starts() >= 1 && b.starts() >= 1 }, "both startup children")

	checkStarts := func(want int, processes ...*watchProcess) {
		t.Helper()
		for _, p := range processes {
			if count := p.starts(); count != want {
				log, _ := os.ReadFile(p.log)
				t.Fatalf("child starts = %d, want %d (%s)", count, want, log)
			}
		}
	}
	fixture.waitPolls(t, fixture.update("first", "2", 0), 8)
	checkStarts(1, a, b)
	fixture.waitPolls(t, fixture.update("", "2", 0), 8)
	checkStarts(1, a, b)
	fixture.waitPolls(t, fixture.update("second", "invalid", 0), 8)
	waitFor(t, func() bool {
		x, _ := os.ReadFile(a.stderr)
		y, _ := os.ReadFile(b.stderr)
		return strings.Contains(string(x), "invalid override") && strings.Contains(string(y), "invalid override")
	}, "both replicas to reject the candidate")
	checkStarts(1, a, b)
	fixture.waitPolls(t, fixture.update("second", "1", 403), 8)
	checkStarts(1, a, b)

	fixture.update("second", "1", 0)
	waitFor(t, func() bool { return a.starts() >= 2 && b.starts() >= 2 }, "both replicas to restart")
	c := startWatchProcess(t, dir, args...)
	waitFor(t, func() bool { return c.starts() >= 1 }, "new replica startup")
	fixture.waitPolls(t, fixture.update("second", "9", 0), 9)
	checkStarts(2, a, b)
	checkStarts(1, c)
	for _, p := range []*watchProcess{a, b, c} {
		p.stop(t, 23)
	}
	log, err := os.ReadFile(a.log)
	if err != nil || string(log) != fmt.Sprintf("start 1\nstop %[1]s\nstart 1\nstop %[1]s\n", syscall.SIGTERM) {
		t.Fatalf("old child was not stopped before replacement: %s (%v)", log, err)
	}
}

func TestRunShutdownTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX process signals")
	}
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, "app.hcl"), "value = 1")
	args := append([]string{"run", "-c", "app.hcl", "--delivery", "env", "--shutdown-timeout", "50ms"}, childArgs(t, "ignore")...)
	p := startWatchProcess(t, dir, args...)
	waitFor(t, func() bool { return p.starts() == 1 }, "child startup")
	p.stop(t, 128+int(syscall.SIGKILL))
}

func TestWatchReplacesGeneratedFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX process signals")
	}
	fixture := &watchFixture{generation: "first", value: "1"}
	server := httptest.NewServer(http.HandlerFunc(fixture.serve))
	defer server.Close()
	dir := t.TempDir()
	output := filepath.Join(dir, "resolved.json")
	writeFixture(t, filepath.Join(dir, "appconfig.hcl"), "value = 0")
	args := append([]string{"run", "-c", "appconfig.hcl", "--consul-addr", server.URL, "--output", output,
		"--watch", "--watch-interval", "30ms", "--shutdown-timeout", "1s"}, childArgs(t, "watch")...)
	p := startWatchProcess(t, dir, args...)
	waitFor(t, func() bool { return p.starts() >= 1 }, "first launch")
	writeFixture(t, filepath.Join(dir, "appconfig.hcl"), "invalid after startup")
	fixture.update("second", "2", 0)
	waitFor(t, func() bool { return p.starts() >= 2 }, "replacement launch")
	p.stop(t, 23)
	log, err := os.ReadFile(p.log)
	if err != nil || string(log) != fmt.Sprintf("start 1\nstop %[1]s\nstart 2\nstop %[1]s\n", syscall.SIGTERM) {
		t.Fatalf("child did not consume staged file: %s (%v)", log, err)
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatalf("generated file still present: %v", err)
	}
}

func TestRunInitialSnapshotFailure(t *testing.T) {
	fixture := &watchFixture{status: http.StatusForbidden}
	server := httptest.NewServer(http.HandlerFunc(fixture.serve))
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, "appconfig.hcl"), "value = 0")
	args := append([]string{"run", "-c", "appconfig.hcl", "--consul-addr", server.URL}, childArgs(t, "inspect")...)
	cmd := launcherCommand(t, dir, args...)
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "HTTP 403") || strings.Contains(string(out), "\"Path\"") {
		t.Fatalf("unexpected initial response: %q (%v)", out, err)
	}
	server.Close()
	cmd = launcherCommand(t, dir, args...)
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "Consul KV request failed") {
		t.Fatalf("unexpected transport error: %q (%v)", out, err)
	}
}
