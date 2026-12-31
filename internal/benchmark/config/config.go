// Package config reads config.yaml, shared by cmd/runner and cmd/plotter.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"time"

	"go.yaml.in/yaml/v4"
)

// DefaultCooldown is the sleep between suites when config.yaml sets none.
const DefaultCooldown = 300 * time.Second

// Config is config.yaml: the suites CI runs, in order, the sleep between them,
// and what people recorded about each server (plotter only).
type Config struct {
	Cooldown time.Duration `yaml:"cooldown"`
	Suites   []string      `yaml:"suites"`
	// Servers maps a seeder inventory to free-form facts, shown on its server page.
	Servers map[string]map[string]string `yaml:"servers"`
}

// Load strictly decodes path: unknown keys, no suites and duplicate suites are errors.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var cfg Config
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if cfg.Cooldown == 0 {
		cfg.Cooldown = DefaultCooldown
	}
	if len(cfg.Suites) == 0 {
		return nil, fmt.Errorf("%s: no suites", path)
	}
	seen := map[string]bool{}
	for _, s := range cfg.Suites {
		if seen[s] {
			return nil, fmt.Errorf("%s: duplicate suite %s", path, s)
		}
		seen[s] = true
	}
	return &cfg, nil
}

// Select returns the config suites to run, in config order. An empty only means
// all of them; otherwise only those also in only. Names in only that are not in
// the config become warnings. An empty result is an error.
func Select(cfg *Config, only []string) ([]string, []string, error) {
	inConfig := map[string]bool{}
	for _, s := range cfg.Suites {
		inConfig[s] = true
	}
	want := map[string]bool{}
	var warnings []string
	for _, s := range only {
		if !inConfig[s] {
			warnings = append(warnings, fmt.Sprintf("suite %s is not in config.yaml; skipped", s))
			continue
		}
		want[s] = true
	}
	var run []string
	for _, s := range cfg.Suites {
		if len(only) == 0 || want[s] {
			run = append(run, s)
		}
	}
	if len(run) == 0 {
		return nil, warnings, errors.New("no suites selected")
	}
	return run, warnings, nil
}
