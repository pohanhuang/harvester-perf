package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoad(t *testing.T) {
	cases := []struct {
		name, body, wantErr string
		want                *Config
	}{
		{name: "defaults", body: "suites: [a, b]\n", want: &Config{Cooldown: 300 * time.Second, Suites: []string{"a", "b"}}},
		{name: "cooldown", body: "cooldown: 1m\nsuites: [a]\n", want: &Config{Cooldown: time.Minute, Suites: []string{"a"}}},
		{name: "unknown key", body: "suites: [a]\nmetrics: [x]\n", wantErr: "metrics"},
		{name: "empty suites", body: "cooldown: 1s\n", wantErr: "no suites"},
		{name: "duplicate", body: "suites: [a, a]\n", wantErr: "duplicate suite a"},
		{name: "servers", body: "suites: [a]\nservers:\n  hp-43:\n    CPU: 2x Xeon\n    Location: lab\n",
			want: &Config{Cooldown: 300 * time.Second, Suites: []string{"a"}, Servers: map[string]map[string]string{"hp-43": {"CPU": "2x Xeon", "Location": "lab"}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Load(write(t, tc.body))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("want error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestSelect(t *testing.T) {
	cfg := &Config{Suites: []string{"system-footprint", "vm-density", "etcd-benchmark"}}
	cases := []struct {
		name     string
		only     []string
		want     []string
		wantWarn string
		wantErr  string
	}{
		{name: "all", only: nil, want: cfg.Suites},
		{name: "config order", only: []string{"vm-density", "system-footprint"}, want: []string{"system-footprint", "vm-density"}},
		{name: "unknown warns", only: []string{"bogus", "vm-density"}, want: []string{"vm-density"}, wantWarn: "bogus"},
		{name: "none selected", only: []string{"bogus"}, wantWarn: "bogus", wantErr: "no suites selected"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, warns, err := Select(cfg, tc.only)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("want error %q, got %v", tc.wantErr, err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if tc.wantErr == "" && !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			if tc.wantWarn != "" && (len(warns) != 1 || !strings.Contains(warns[0], tc.wantWarn)) {
				t.Fatalf("warnings %v, want one naming %q", warns, tc.wantWarn)
			}
			if tc.wantWarn == "" && len(warns) != 0 {
				t.Fatalf("unexpected warnings %v", warns)
			}
		})
	}
}
