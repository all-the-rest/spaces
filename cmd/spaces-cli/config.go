package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Config is stored in ~/.config/spaces/config.json (mode 0600).
// APIKey is a credential and must never be logged or printed.
type Config struct {
	Server string `json:"server"`
	APIKey string `json:"api_key"`
}

// ProjectConfig is the per-directory project binding written by `spaces init`.
type ProjectConfig struct {
	Server    string `json:"server,omitempty"`
	Project   string `json:"project"`
	Workspace string `json:"workspace,omitempty"`
	Mode      string `json:"mode,omitempty"`
	Dir       string `json:"dir,omitempty"`
}

const projectConfigFile = ".spaces.json"

func configPath() (string, error) {
	if p := os.Getenv("SPACES_CONFIG"); p != "" {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "spaces", "config.json"), nil
}

func loadConfig() (Config, error) {
	p, err := configPath()
	if err != nil {
		return Config{}, err
	}
	var cfg Config
	data, err := os.ReadFile(p)
	if err == nil {
		if err := json.Unmarshal(data, &cfg); err != nil {
			return Config{}, fmt.Errorf("parse %s: %w", p, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Config{}, fmt.Errorf("read %s: %w", p, err)
	}
	if v := os.Getenv("SPACES_SERVER"); v != "" {
		cfg.Server = v
	}
	if v := os.Getenv("SPACES_API_KEY"); v != "" {
		cfg.APIKey = v
	}
	cfg.Server = strings.TrimRight(cfg.Server, "/")
	return cfg, nil
}

func saveConfig(cfg Config) (string, error) {
	p, err := configPath()
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create config directory: %w", err)
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", err
	}
	data = append(data, '\n')
	// Write atomically with owner-only permissions; never expose the API key.
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return "", err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpName, p); err != nil {
		return "", err
	}
	return p, nil
}

func loadProjectConfig(dir string) (ProjectConfig, error) {
	var cfg ProjectConfig
	data, err := os.ReadFile(filepath.Join(dir, projectConfigFile))
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parse %s: %w", filepath.Join(dir, projectConfigFile), err)
	}
	return cfg, nil
}

func saveProjectConfig(dir string, cfg ProjectConfig) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	p := filepath.Join(dir, projectConfigFile)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		return err
	}
	return nil
}

func requireAuth(cfg Config) (*Client, error) {
	if cfg.Server == "" {
		return nil, errors.New("no server configured: run `spaces login --server <url> --key <api-key>`")
	}
	if cfg.APIKey == "" {
		return nil, errors.New("no API key configured: run `spaces login` or set SPACES_API_KEY")
	}
	return newClient(cfg), nil
}

// readSecret reads a line from stdin with terminal echo disabled when possible.
func readSecret(in *os.File, out *os.File, prompt string) (string, error) {
	fmt.Fprint(out, prompt)
	if out == os.Stderr {
		// stty is a best-effort UX improvement; failure is not fatal.
		if err := exec.Command("stty", "-echo").Run(); err == nil {
			defer exec.Command("stty", "echo").Run()
		}
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	fmt.Fprintln(out)
	return strings.TrimSpace(line), nil
}
