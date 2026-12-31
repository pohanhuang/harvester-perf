package results

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/harvester/hvperf/pkg/suites"
)

func testMeta(version, suite string) Meta {
	start := time.Date(2026, 12, 30, 1, 2, 3, 0, time.UTC)
	return Meta{
		HarvesterVersion: version, HvperfCommit: "abc1234",
		Suite: suite, Cluster: "hvperf-1", Inventories: []string{"hp-43"}, NodeCount: 1,
		RunURL: "https://x/runs/1", StartedAt: start, FinishedAt: start.Add(time.Minute), ExitCode: 0,
	}
}

func TestWriteLoad(t *testing.T) {
	root := t.TempDir()
	ok := testMeta("v1.9.0", "system-footprint")
	if err := Write(root, ok, []byte(`[{"Name":"system-footprint","Results":[{"CaseName":"c","State":"PASS"}]}]`)); err != nil {
		t.Fatal(err)
	}
	bad := testMeta("v1.9.0", "vm-density")
	bad.ExitCode = 1
	if err := Write(root, bad, []byte("panic: boom")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(Dir(root, "v1.9.0", "vm-density"), "result.json")); !os.IsNotExist(err) {
		t.Fatalf("result.json written for invalid JSON: %v", err)
	}

	runs, err := LoadRuns(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 {
		t.Fatalf("got %d runs", len(runs))
	}
	byName := map[string]Run{}
	for _, r := range runs {
		byName[r.Suite] = r
	}
	fp := byName["system-footprint"]
	if fp.Version != "v1.9.0" || !reflect.DeepEqual(fp.Meta, ok) {
		t.Fatalf("meta round-trip: %+v", fp)
	}
	if len(fp.Result) != 1 || fp.Result[0].Results[0].State != suites.CaseResultStatePassed {
		t.Fatalf("result: %+v", fp.Result)
	}
	if vd := byName["vm-density"]; vd.Result != nil || vd.Meta.ExitCode != 1 {
		t.Fatalf("vm-density: %+v", vd)
	}

	t.Run("replaces", func(t *testing.T) {
		stale := filepath.Join(Dir(root, "v1.9.0", "system-footprint"), "stale")
		if err := os.WriteFile(stale, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := Write(root, ok, []byte(`[]`)); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(stale); !os.IsNotExist(err) {
			t.Fatalf("stale file kept: %v", err)
		}
	})

	t.Run("missing meta is an error", func(t *testing.T) {
		if err := os.MkdirAll(Dir(root, "v1.10.0", "x"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadRuns(root); err == nil {
			t.Fatal("want error")
		}
	})
}

// Written files never hold a private address: the results are published.
func TestWriteRedacts(t *testing.T) {
	root := t.TempDir()
	m := testMeta("v1.9.0", "etcd-benchmark")
	m.RunURL = "http://10.0.0.9/runs/1"
	in := `[{"Name":"etcd-benchmark","Results":[{"CaseName":"c","State":"ERROR",` +
		`"Err":"Get \"https://10.115.252.162:6443/api\": EOF","Metric":{"instance":"10.115.252.163:9796"}}]}]`
	if err := Write(root, m, []byte(in)); err != nil {
		t.Fatal(err)
	}
	d := Dir(root, "v1.9.0", "etcd-benchmark")
	for _, f := range []string{"result.json", "meta.json"} {
		b, err := os.ReadFile(filepath.Join(d, f))
		if err != nil {
			t.Fatal(err)
		}
		if s := string(b); strings.Contains(s, "10.") || !strings.Contains(s, "<ip>") || strings.Contains(s, "imageURL") {
			t.Errorf("%s not redacted: %s", f, s)
		}
		if !json.Valid(b) {
			t.Errorf("%s is not valid JSON", f)
		}
	}
	runs, err := LoadRuns(root)
	if err != nil || len(runs) != 1 || runs[0].Result == nil || runs[0].Result[0].Results[0].Err != `Get "https://<ip>:6443/api": EOF` {
		t.Fatalf("read back: %+v %v", runs, err)
	}
}

func TestDecodeResult(t *testing.T) {
	in := []suites.SuiteResult{{Name: "etcd-benchmark", Results: []*suites.CaseResult{{
		CaseName: "c",
		CmdResults: []*suites.CmdResult{
			{Cmd: "benchmark", Stdout: `{"a":1,"big":12345678901234567890}`},
			{Cmd: "echo", Stdout: "plain"},
		},
	}}}}
	b, err := json.MarshalIndent(in, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	out, err := decodeResult(b)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	got := out[0].Results[0].CmdResults
	if got[0].Stdout != `{"a":1,"big":12345678901234567890}` || got[1].Stdout != "plain" || got[0].Cmd != "benchmark" {
		t.Fatalf("got %+v %+v", got[0], got[1])
	}
}
