package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/caster-zip/hclconfig"
)

func cmdRead(args []string) int {
	f := newLauncherFlags("read")
	if err := f.fs.Parse(args); err != nil {
		return flagStatus(err)
	}
	if f.fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: hclconfig read [--resolve] [--format json|yaml|properties] <file>")
		return 1
	}

	path := f.fs.Arg(0)
	var out []byte
	var err error
	if f.resolve {
		out, err = resolvedRead(f, path)
	} else {
		f.fs.Visit(func(fl *flag.Flag) {
			if fl.Name != "format" && fl.Name != "resolve" {
				err = fmt.Errorf("--%s requires --resolve", fl.Name)
			}
		})
		if err == nil {
			out, err = hclconfig.ExportFile(path, f.fs.Lookup("format").Value.String())
		}
	}
	if err == nil {
		_, err = os.Stdout.Write(out)
	}
	return commandStatus(err)
}

func resolvedRead(f *launcherFlags, path string) ([]byte, error) {
	config, err := f.load(path, environment())
	if err != nil {
		return nil, err
	}
	snapshot, err := config.snapshot(context.Background())
	if err != nil {
		return nil, err
	}
	doc, err := config.resolve(snapshot)
	if err != nil {
		return nil, err
	}
	return doc.Encode(config.format)
}

func cmdRun(args []string) int {
	f := newLauncherFlags("run")
	if err := f.fs.Parse(args); err != nil {
		return flagStatus(err)
	}
	app := f.fs.Args()
	if len(app) == 0 {
		fmt.Fprintln(os.Stderr, "usage: hclconfig run [options] <executable> [arguments...]")
		return 1
	}
	path := f.config
	if path == "" {
		name := filepath.Base(app[0])
		if runtime.GOOS == "windows" && strings.EqualFold(filepath.Ext(name), ".exe") {
			name = strings.TrimSuffix(name, filepath.Ext(name))
		}
		path = name + "config.hcl"
	}
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	config, err := f.load(path, environment())
	if err != nil {
		return commandStatus(err)
	}
	return config.run(app, signals)
}

func flagStatus(err error) int {
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	return 2
}

func commandStatus(err error) int {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

type snapshotResult struct {
	snapshot consulSnapshot
	err      error
}

func (c *launchConfig) requestSnapshot(ctx context.Context) <-chan snapshotResult {
	result := make(chan snapshotResult, 1)
	go func() {
		snapshot, err := c.snapshot(ctx)
		result <- snapshotResult{snapshot, err}
	}()
	return result
}

func (c *launchConfig) run(app []string, signals <-chan os.Signal) int {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var initial snapshotResult
	select {
	case initial = <-c.requestSnapshot(ctx):
	case sig := <-signals:
		return signalStatus(sig)
	}
	if initial.err != nil {
		return commandStatus(initial.err)
	}

	var output *generatedConfig
	if c.delivery == "file" {
		var err error
		output, err = newGeneratedConfig(c.outputDir, c.output, c.format)
		if err != nil {
			return commandStatus(err)
		}
		defer output.cleanup()
	}

	candidate, err := c.prepare(app, output, initial.snapshot)
	if err != nil {
		return commandStatus(err)
	}
	if err := candidate.install(output); err != nil {
		return commandStatus(err)
	}
	select {
	case sig := <-signals:
		return signalStatus(sig)
	default:
	}
	current, err := startChild(candidate.command)
	if err != nil {
		return commandStatus(err)
	}

	var tick <-chan time.Time
	if c.watch {
		ticker := time.NewTicker(c.interval)
		defer ticker.Stop()
		tick = ticker.C
	}
	var pending <-chan snapshotResult
	generation := initial.snapshot.generation
	for {
		select {
		case err := <-current.done:
			return childStatus(err)
		case sig := <-signals:
			return childStatus(current.stop(sig, c.shutdown))
		case <-tick:
			if pending == nil {
				pending = c.requestSnapshot(ctx)
			}
		case result := <-pending:
			pending = nil
			if result.err != nil {
				fmt.Fprintln(os.Stderr, "watch:", result.err)
				continue
			}
			next := result.snapshot.generation
			if next == "" || next == generation {
				continue
			}
			staged, err := c.prepare(app, output, result.snapshot)
			if err != nil {
				fmt.Fprintln(os.Stderr, "watch:", err)
				continue
			}
			select {
			case err := <-current.done:
				return childStatus(err)
			case sig := <-signals:
				return childStatus(current.stop(sig, c.shutdown))
			default:
			}
			stopped, signaled := current.terminate(syscall.SIGTERM, c.shutdown)
			if !signaled {
				return childStatus(stopped)
			}
			select {
			case sig := <-signals:
				return signalStatus(sig)
			default:
			}
			if err := staged.install(output); err != nil {
				return commandStatus(err)
			}
			current, err = startChild(staged.command)
			if err != nil {
				return commandStatus(err)
			}
			generation = next
		}
	}
}

type launchCandidate struct {
	command *exec.Cmd
	staged  string
}

func (c *launchConfig) prepare(app []string, output *generatedConfig, snapshot consulSnapshot) (launchCandidate, error) {
	var candidate launchCandidate
	doc, err := c.resolve(snapshot)
	if err != nil {
		return candidate, err
	}
	env := make(map[string]string, len(c.environ))
	for name, value := range c.environ {
		if !launcherCredential(name) {
			env[name] = value
		}
	}
	executable, err := exec.LookPath(app[0])
	if err != nil {
		return candidate, err
	}
	args := append([]string(nil), app[1:]...)
	if output != nil {
		data, err := doc.Encode(c.format)
		if err != nil {
			return candidate, err
		}
		if err := output.checkOwnership(); err != nil {
			return candidate, err
		}
		candidate.staged, err = output.stage(data)
		if err != nil {
			return candidate, err
		}
		env["CONFIG_FILE"] = output.path
		for i, arg := range args {
			if arg == "{config}" {
				args[i] = output.path
			}
		}
	} else {
		for name, value := range doc.Environment {
			if launcherCredential(name) {
				continue
			}
			if strings.ContainsRune(value, 0) {
				return candidate, fmt.Errorf("environment value for %q contains NUL", name)
			}
			env[name] = value
		}
	}
	cmd := exec.Command(executable, args...)
	cmd.Args[0] = app[0]
	cmd.Env = make([]string, 0, len(env))
	for name, value := range env {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	candidate.command = cmd
	return candidate, nil
}

func launcherCredential(name string) bool {
	switch strings.ToUpper(name) {
	case "HCLCONFIG_KEY", "HCLCONFIG_KEY_FILE", "CONSUL_HTTP_TOKEN", "CONSUL_HTTP_TOKEN_FILE", "CONSUL_TOKEN", "CONSUL_TOKEN_FILE":
		return true
	default:
		return false
	}
}

func (c launchCandidate) install(output *generatedConfig) error {
	if output == nil {
		return nil
	}
	return output.install(c.staged)
}

type runningChild struct {
	process *os.Process
	done    <-chan error
}

func startChild(cmd *exec.Cmd) (runningChild, error) {
	if err := cmd.Start(); err != nil {
		return runningChild{}, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	return runningChild{cmd.Process, done}, nil
}

func (c runningChild) stop(sig os.Signal, timeout time.Duration) error {
	err, _ := c.terminate(sig, timeout)
	return err
}

func (c runningChild) terminate(sig os.Signal, timeout time.Duration) (error, bool) {
	err := c.process.Signal(sig)
	if errors.Is(err, os.ErrProcessDone) {
		return <-c.done, false
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-c.done:
		return err, true
	case <-timer.C:
		_ = c.process.Kill()
		return <-c.done, true
	}
}

func childStatus(err error) int {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return signalStatus(status.Signal())
		}
		return exit.ExitCode()
	}
	return commandStatus(err)
}

func signalStatus(sig os.Signal) int {
	if value, ok := sig.(syscall.Signal); ok {
		return 128 + int(value)
	}
	return 1
}
