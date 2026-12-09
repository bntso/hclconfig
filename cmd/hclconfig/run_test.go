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
	"slices"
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
	case "inspect":
		wd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		empty, hasEmpty := os.LookupEnv("EMPTY")
		info := childInfo{
			Name: os.Getenv("MY_PROPERTY_NAME"), Dir: wd, Inherited: os.Getenv("ONLY_SHELL"),
			AppName: os.Getenv("APP_NAME"), AppEnv: os.Getenv("APP_ENV"), AppSecret: os.Getenv("APP_SECRET"),
			Empty: empty, HasEmpty: hasEmpty, ConfigFile: os.Getenv("CONFIG_FILE"), Args: args[1:],
		}
		for _, name := range []string{"APP_SECRET_FILE", "HCLCONFIG_KEY", "HCLCONFIG_KEY_FILE", "CONSUL_HTTP_TOKEN",
			"CONSUL_HTTP_TOKEN_FILE", "CONSUL_TOKEN", "CONSUL_TOKEN_FILE", "_RESTART"} {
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
	Name, Dir, Inherited, Empty, ConfigFile string
	AppName, AppEnv, AppSecret              string
	HasEmpty                                bool
	Args                                    []string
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
			name != "CONFIG_FILE" && name != "APP_NAME" && name != "APP_ENV" && name != "APP_SECRET" && name != "APP_SECRET_FILE" && name != "VALUE" {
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

func TestRunEnvironment(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prefix := "/v1/kv/config/app/workout/dev/"
		if r.Header.Get("X-Consul-Token") != "configured-token" {
			t.Error("missing Consul ACL token")
		}
		if r.URL.Path != prefix {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		json.NewEncoder(w).Encode([]fakeKV{
			{"config/app/workout/dev/my/property/name", []byte("  001  \n")},
			{"config/app/workout/dev/empty", []byte{}},
			{"config/app/workout/dev/app/env", []byte("from-kv")},
			{"config/app/workout/dev/consul-token", []byte("filtered")},
			{"config/app/workout/dev/_restart", []byte("reserved")},
		})
	}))
	defer server.Close()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("CONSUL_ADDR=ftp://invalid\n"), 0600); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secretFile, []byte("file-key\n"), 0600); err != nil {
		t.Fatal(err)
	}
	args := append([]string{"run", "--app-name", "workout", "--app-env", "dev", "--consul-token", "configured-token", "--"},
		childArgs(t, "inspect", "{config}", "two words", "--flag")...)
	cmd := launcherCommand(t, dir, args...)
	cmd.Env = append(cmd.Env, "APP_NAME=ignored", "APP_ENV=ignored", "CONSUL_ADDR="+server.URL,
		"APP_SECRET=key", "APP_SECRET_FILE="+secretFile, "HCLCONFIG_KEY=legacy", "CONSUL_HTTP_TOKEN=token", "CONSUL_HTTP_TOKEN_FILE=tokenfile",
		"CONSUL_TOKEN=alias", "CONSUL_TOKEN_FILE=aliasfile",
		"MY_PROPERTY_NAME=old", "EMPTY=old", "ONLY_SHELL=inherit")
	out, err := cmd.Output()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 23 {
		t.Fatalf("unexpected result %v: %s", err, out)
	}
	var info childInfo
	if err := json.Unmarshal(out, &info); err != nil {
		t.Fatalf("invalid child output %q: %v", out, err)
	}
	if expected, err := filepath.EvalSymlinks(dir); err != nil || info.Dir != expected {
		t.Errorf("child directory %q differs from %q", info.Dir, dir)
	}
	if !slices.Equal(info.Args, []string{"{config}", "two words", "--flag"}) ||
		info.Name != "  001  \n" || !info.HasEmpty || info.Empty != "" ||
		info.Inherited != "inherit" || info.ConfigFile != "" || info.AppName != "workout" || info.AppEnv != "from-kv" || info.AppSecret != "file-key" {
		t.Errorf("unexpected child environment or arguments: %#v", info)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 || files[0].Name() != ".env" {
		t.Fatalf("launcher created files: %v (%v)", files, err)
	}
}

func TestRunLocalEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name      string
		args, env []string
	}{
		{name: "default"},
		{name: "legacy settings", env: []string{"CONSUL_HTTP_ADDR=invalid", "HCLCONFIG_BACKEND=consul"}},
		{name: "empty address flag", args: []string{"--consul-addr="}, env: []string{"CONSUL_ADDR=invalid"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			missingFile := filepath.Join(dir, "missing")
			args := append([]string{"run"}, tc.args...)
			args = append(args, "--app-name=local/name", "--key-file="+missingFile, "--")
			child := []string{"{config}", "two words", "--flag", ""}
			args = append(args, childArgs(t, append([]string{"inspect"}, child...)...)...)
			cmd := launcherCommand(t, dir, args...)
			cmd.Env = append(cmd.Env, tc.env...)
			cmd.Env = append(cmd.Env, "APP_ENV=bad/path", "APP_SECRET=key", "APP_SECRET_FILE="+missingFile,
				"HCLCONFIG_KEY=legacy", "HCLCONFIG_KEY_FILE="+missingFile,
				"CONSUL_HTTP_TOKEN=legacy", "CONSUL_HTTP_TOKEN_FILE="+missingFile,
				"CONSUL_TOKEN=token", "CONSUL_TOKEN_FILE="+missingFile,
				"MY_PROPERTY_NAME=  shell  ", "EMPTY=", "ONLY_SHELL=inherit")
			out, err := cmd.Output()
			if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 23 {
				t.Fatalf("unexpected result %v: %s", err, out)
			}
			var info childInfo
			if err := json.Unmarshal(out, &info); err != nil {
				t.Fatalf("invalid child output %q: %v", out, err)
			}
			if !slices.Equal(info.Args, child) || info.Name != "  shell  " || !info.HasEmpty ||
				info.Empty != "" || info.Inherited != "inherit" || info.AppName != "local/name" || info.AppEnv != "bad/path" || info.AppSecret != "key" {
				t.Errorf("unexpected child environment or arguments: %#v", info)
			}
		})
	}
}

func TestRunDotenv(t *testing.T) {
	dir := t.TempDir()
	dotenv := "APP_NAME=from-dotenv\nAPP_ENV=dev\nMY_PROPERTY_NAME='two words'\nEMPTY=from-dotenv\nONLY_SHELL=from-dotenv\n"
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(dotenv), 0600); err != nil {
		t.Fatal(err)
	}
	args := append([]string{"run", "--"}, childArgs(t, "inspect")...)
	cmd := launcherCommand(t, dir, args...)
	cmd.Env = append(cmd.Env, "APP_ENV=qa", "ONLY_SHELL=from-shell", "EMPTY=")
	out, err := cmd.Output()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 23 {
		t.Fatalf("unexpected result %v: %s", err, out)
	}
	var info childInfo
	if err := json.Unmarshal(out, &info); err != nil {
		t.Fatalf("invalid child output %q: %v", out, err)
	}
	if info.AppName != "from-dotenv" || info.AppEnv != "qa" || info.Name != "two words" ||
		info.Inherited != "from-shell" || !info.HasEmpty || info.Empty != "" {
		t.Errorf("unexpected child environment: %#v", info)
	}
}

func TestRunRejectsBackendAndLocalWatch(t *testing.T) {
	for _, tc := range []struct {
		name      string
		args, env []string
		status    int
		message   string
	}{
		{"single dash backend", []string{"-backend=consul"}, nil, 2, "flag provided but not defined"},
		{"double dash backend", []string{"--backend=local"}, nil, 2, "flag provided but not defined"},
		{"watch flag", []string{"--watch"}, nil, 1, "watch requires a Consul address"},
		{"watch environment", nil, []string{"HCLCONFIG_WATCH=true"}, 1, "watch requires a Consul address"},
		{"watch with empty address override", []string{"--consul-addr="}, []string{"HCLCONFIG_WATCH=true", "CONSUL_ADDR=localhost:8500"}, 1, "watch requires a Consul address"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"run"}, tc.args...)
			args = append(args, "--")
			args = append(args, childArgs(t, "inspect")...)
			cmd := launcherCommand(t, t.TempDir(), args...)
			cmd.Env = append(cmd.Env, tc.env...)
			out, err := cmd.CombinedOutput()
			if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != tc.status ||
				!strings.Contains(string(out), tc.message) {
				t.Fatalf("unexpected result %v: %s", err, out)
			}
		})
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
	if r.URL.Path != "/v1/kv/config/app/app/default/" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	if f.status != 0 {
		w.WriteHeader(f.status)
		return
	}
	items := []fakeKV{{"config/app/app/default/value", []byte(f.value)}}
	if f.generation != "" {
		items = append(items, fakeKV{"config/app/app/default/_restart", []byte(f.generation)})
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
	args := append([]string{"run", "--app-name", "app", "--consul-addr", server.URL,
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
	fixture.waitPolls(t, fixture.update("second", "invalid\x00", 0), 8)
	waitFor(t, func() bool {
		x, _ := os.ReadFile(a.stderr)
		y, _ := os.ReadFile(b.stderr)
		return strings.Contains(string(x), "contains NUL") && strings.Contains(string(y), "contains NUL")
	}, "both replicas to reject the candidate")
	checkStarts(1, a, b)
	fixture.waitPolls(t, fixture.update("second", "1", 403), 8)
	checkStarts(1, a, b)

	fixture.update("second", "2", 0)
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
	if err != nil || string(log) != fmt.Sprintf("start 1\nstop %[1]s\nstart 2\nstop %[1]s\n", syscall.SIGTERM) {
		t.Fatalf("old child was not stopped before replacement: %s (%v)", log, err)
	}
}

func TestRunShutdownTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX process signals")
	}
	dir := t.TempDir()
	fixture := &watchFixture{value: "1"}
	server := httptest.NewServer(http.HandlerFunc(fixture.serve))
	defer server.Close()
	args := append([]string{"run", "--app-name", "app", "--consul-addr", server.URL, "--shutdown-timeout", "50ms"}, childArgs(t, "ignore")...)
	p := startWatchProcess(t, dir, args...)
	waitFor(t, func() bool { return p.starts() == 1 }, "child startup")
	p.stop(t, 128+int(syscall.SIGKILL))
}

func TestRunInitialSnapshotFailure(t *testing.T) {
	fixture := &watchFixture{status: http.StatusForbidden}
	server := httptest.NewServer(http.HandlerFunc(fixture.serve))
	dir := t.TempDir()
	args := append([]string{"run", "--app-name", "app", "--consul-addr", server.URL}, childArgs(t, "inspect")...)
	cmd := launcherCommand(t, dir, args...)
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "HTTP 403") || strings.Contains(string(out), "\"Name\"") {
		t.Fatalf("unexpected initial response: %q (%v)", out, err)
	}
	server.Close()
	cmd = launcherCommand(t, dir, args...)
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "Consul KV request failed") {
		t.Fatalf("unexpected transport error: %q (%v)", out, err)
	}
}
