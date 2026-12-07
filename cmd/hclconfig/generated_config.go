package main

import (
	"fmt"
	"os"
	"path/filepath"
)

type generatedConfig struct {
	dir, path string
	owned     os.FileInfo
}

func newGeneratedConfig(parent, exact, format string) (*generatedConfig, error) {
	if exact != "" {
		var err error
		exact, err = filepath.Abs(exact)
		if err != nil {
			return nil, err
		}
		parent = filepath.Dir(exact)
	}
	dir, err := os.MkdirTemp(parent, "hclconfig-")
	if err != nil {
		return nil, err
	}
	g := &generatedConfig{dir: dir, path: exact}
	if exact == "" {
		g.path, err = filepath.Abs(filepath.Join(dir, "config."+format))
	}
	if err == nil {
		err = g.checkOwnership()
	}
	if err != nil {
		g.cleanup()
		return nil, err
	}
	return g, nil
}

func (g *generatedConfig) checkOwnership() error {
	info, err := os.Lstat(g.path)
	if g.owned != nil {
		if err == nil && os.SameFile(info, g.owned) {
			return nil
		}
		return fmt.Errorf("generated config path %q changed while the app was running", g.path)
	}
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("output path %q already exists", g.path)
}

func (g *generatedConfig) stage(data []byte) (string, error) {
	file, err := os.CreateTemp(g.dir, "staged-")
	if err != nil {
		return "", err
	}
	_, err = file.Write(data)
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}

func (g *generatedConfig) install(staged string) error {
	if err := g.checkOwnership(); err != nil {
		return err
	}
	info, err := os.Stat(staged)
	if err != nil {
		return err
	}
	if g.owned == nil {
		// Link publishes the staged file atomically and fails if the target exists.
		err = os.Link(staged, g.path)
		if err == nil {
			_ = os.Remove(staged)
		}
	} else {
		err = os.Rename(staged, g.path)
	}
	if err == nil {
		g.owned = info
	}
	return err
}

func (g *generatedConfig) cleanup() {
	if g.owned != nil && g.checkOwnership() == nil {
		_ = os.Remove(g.path)
	}
	_ = os.RemoveAll(g.dir)
}
