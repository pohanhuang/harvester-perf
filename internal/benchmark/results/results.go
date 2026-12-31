// Package results owns the results layout. cmd/runner writes it and cmd/plotter
// reads it, through the same code and the same Meta struct:
//
//	<root>/release/<version>/<suite>/result.json  hvperf -o json output, only if valid JSON
//	<root>/release/<version>/<suite>/meta.json    how the run was made
package results

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/harvester/hvperf/internal/benchmark/redact"
	"github.com/harvester/hvperf/pkg/suites"
)

// Meta is meta.json.
type Meta struct {
	HarvesterVersion string    `json:"harvesterVersion"`
	HvperfCommit     string    `json:"hvperfCommit"`
	Suite            string    `json:"suite"`
	Cluster          string    `json:"cluster"`
	Inventories      []string  `json:"inventories"`
	NodeCount        int       `json:"nodeCount"`
	RunURL           string    `json:"runURL"`
	StartedAt        time.Time `json:"startedAt"`
	FinishedAt       time.Time `json:"finishedAt"`
	// ExitCode is hvperf's exit code: 0 even when cases fail, -1 when hvperf
	// did not run (e.g. the namespace wait timed out).
	ExitCode int `json:"exitCode"`
}

// Run is one version x suite directory.
type Run struct {
	Version, Suite string
	Meta           Meta
	Result         []suites.SuiteResult // nil if result.json is missing or does not decode
}

// Dir is the directory of one version x suite.
func Dir(root, version, suite string) string {
	return filepath.Join(root, "release", version, suite)
}

// Write replaces the directory for m's version and suite. result.json is written
// only when result is valid JSON. Private addresses in both files become
// redact.Mask: the results are published.
func Write(root string, m Meta, result []byte) error {
	d := Dir(root, m.HarvesterVersion, m.Suite)
	if err := os.RemoveAll(d); err != nil {
		return err
	}
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	if json.Valid(result) {
		if err := os.WriteFile(filepath.Join(d, "result.json"), redact.Bytes(result), 0o644); err != nil {
			return err
		}
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(d, "meta.json"), append(redact.Bytes(b), '\n'), 0o644)
}

// LoadRuns reads every <root>/release/<version>/<suite>/ directory. A missing or
// invalid meta.json is an error; a bad result.json only leaves Result nil.
func LoadRuns(root string) ([]Run, error) {
	dirs, err := filepath.Glob(filepath.Join(root, "release", "*", "*"))
	if err != nil {
		return nil, err
	}
	sort.Strings(dirs)
	var runs []Run
	for _, d := range dirs {
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
			continue
		}
		r := Run{Version: filepath.Base(filepath.Dir(d)), Suite: filepath.Base(d)}
		b, err := os.ReadFile(filepath.Join(d, "meta.json"))
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &r.Meta); err != nil {
			return nil, fmt.Errorf("%s/meta.json: %w", d, err)
		}
		if b, err := os.ReadFile(filepath.Join(d, "result.json")); err == nil {
			r.Result, _ = decodeResult(b)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		runs = append(runs, r)
	}
	return runs, nil
}

// decodeResult decodes hvperf -o json output. hvperf writes a CmdResult Stdout
// that is valid JSON as a raw value but has no UnmarshalJSON to read it back, so
// such values are turned back into their compact JSON text first.
func decodeResult(b []byte) ([]suites.SuiteResult, error) {
	var raw []map[string]any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber() // keep numbers (timestamps, large counters) exact
	if err := dec.Decode(&raw); err != nil {
		return nil, err
	}
	for _, s := range raw {
		cases, _ := s["Results"].([]any)
		for _, c := range cases {
			cm, _ := c.(map[string]any)
			cmds, _ := cm["CmdResults"].([]any)
			for _, cmd := range cmds {
				m, _ := cmd.(map[string]any)
				if v, ok := m["Stdout"]; ok && v != nil {
					if _, isString := v.(string); !isString {
						text, err := json.Marshal(v)
						if err != nil {
							return nil, err
						}
						m["Stdout"] = string(text)
					}
				}
			}
		}
	}
	norm, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var out []suites.SuiteResult
	if err := json.Unmarshal(norm, &out); err != nil {
		return nil, err
	}
	return out, nil
}
