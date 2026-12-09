package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/joho/godotenv"
)

func cmdRun(args []string) int {
	fs := newLauncherFlags()
	if err := fs.Parse(args); err != nil {
		return flagStatus(err)
	}
	app := fs.Args()
	if len(app) == 0 {
		fs.Usage()
		return 1
	}
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	environ, err := launcherEnvironment()
	if err != nil {
		return commandStatus(err)
	}
	config, err := loadLauncher(fs, app[0], environ)
	if err != nil {
		return commandStatus(err)
	}
	return config.run(app, signals)
}

func launcherEnvironment() ([]string, error) {
	values, err := godotenv.Read(".env")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("loading .env: %w", err)
	}
	shell := os.Environ()
	environ := make([]string, 0, len(values)+len(shell))
	for name, value := range values {
		environ = append(environ, name+"="+value)
	}
	// Both launcher settings and exec.Cmd.Env use the last value for each name.
	return append(environ, shell...), nil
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
		snapshot, err := c.consul.snapshot(ctx)
		result <- snapshotResult{snapshot, err}
	}()
	return result
}

func (c *launchConfig) run(app []string, signals <-chan os.Signal) int {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var initial snapshotResult
	if c.consul != nil {
		select {
		case initial = <-c.requestSnapshot(ctx):
		case sig := <-signals:
			return signalStatus(sig)
		}
		if initial.err != nil {
			return commandStatus(initial.err)
		}
	}

	command, err := c.prepare(app, initial.snapshot)
	if err != nil {
		return commandStatus(err)
	}
	select {
	case sig := <-signals:
		return signalStatus(sig)
	default:
	}
	current, err := startChild(command)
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
			replacement, err := c.prepare(app, result.snapshot)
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
			current, err = startChild(replacement)
			if err != nil {
				return commandStatus(err)
			}
			generation = next
		}
	}
}

func (c *launchConfig) prepare(app []string, snapshot consulSnapshot) (*exec.Cmd, error) {
	values, err := snapshot.environment(c.key)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(app[0], app[1:]...)
	if cmd.Err != nil {
		return nil, cmd.Err
	}
	cmd.Env = make([]string, 0, len(c.environ)+len(c.selectors)+len(values)+1)
	for _, entry := range c.environ {
		name, _, _ := strings.Cut(entry, "=")
		if !launcherCredential(name) {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, c.selectors...)
	if c.consul != nil && c.key != "" {
		cmd.Env = append(cmd.Env, "APP_SECRET="+c.key)
	}
	for name, value := range values {
		if !launcherCredential(name) {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd, nil
}

func launcherCredential(name string) bool {
	switch strings.ToUpper(name) {
	case "APP_SECRET_FILE", "HCLCONFIG_KEY", "HCLCONFIG_KEY_FILE", "CONSUL_HTTP_TOKEN", "CONSUL_HTTP_TOKEN_FILE", "CONSUL_TOKEN", "CONSUL_TOKEN_FILE":
		return true
	default:
		return false
	}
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
