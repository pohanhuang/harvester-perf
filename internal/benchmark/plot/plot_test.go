package plot

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/harvester/hvperf/internal/benchmark/config"
	"github.com/harvester/hvperf/internal/benchmark/results"
	"github.com/harvester/hvperf/pkg/suites"
)

func loadTestRuns(t *testing.T) []results.Run {
	t.Helper()
	runs, err := results.LoadRuns("testdata/results")
	if err != nil {
		t.Fatal(err)
	}
	return runs
}

func TestSortVersions(t *testing.T) {
	v := []string{"master", "v1.10.0", "v1.9.0", "v1.9.0-rc1", "dev"}
	SortVersions(v)
	want := []string{"v1.9.0-rc1", "v1.9.0", "v1.10.0", "dev", "master"}
	if !reflect.DeepEqual(v, want) {
		t.Fatalf("got %v, want %v", v, want)
	}
}

func seriesByMetric(s []Series) map[string]Series {
	m := map[string]Series{}
	for _, x := range s {
		m[x.Metric] = x
	}
	return m
}

func TestFootprintSeries(t *testing.T) {
	runs := loadTestRuns(t)
	got := seriesByMetric(FootprintSeries(runs))
	if len(got) != 8 {
		t.Fatalf("got %d series, want 8", len(got))
	}
	cpu := got["cpuUsage"]
	if cpu.Traces[0].Name != "total" || !cpu.Traces[0].Visible {
		t.Fatalf("first trace %+v", cpu.Traces[0])
	}
	// sum of the fixture's cpu usage samples (jq: [...value[1]|tonumber]|add)
	if v := cpu.Traces[0].Points["v1.9.0"]; math.Abs(v-1.6966887827872699) > 1e-9 {
		t.Fatalf("cpuUsage total v1.9.0 = %v", v)
	}
	var lh *Trace
	for i := range cpu.Traces {
		if cpu.Traces[i].Name == "longhorn-system" {
			lh = &cpu.Traces[i]
		}
	}
	if lh == nil || lh.Visible || math.Abs(lh.Points["v1.9.0"]-0.13678610343789346) > 1e-9 {
		t.Fatalf("longhorn-system trace %+v", lh)
	}
	// host memory samples carry the exporter's namespace label; no per-namespace split there
	if n := len(got["hostMemTotal"].Traces); n != 1 {
		t.Fatalf("hostMemTotal has %d traces, want 1", n)
	}
	if v := got["hostMemTotal"].Traces[0].Points["v1.9.0"]; math.Abs(v-135005798400.0/(1<<30)) > 1e-9 {
		t.Fatalf("hostMemTotal GiB = %v", v)
	}

	t.Run("errored_case", func(t *testing.T) {
		runs := loadTestRuns(t)
		for i := range runs {
			if runs[i].Version == "v1.10.0" && runs[i].Suite == "system-footprint" {
				runs[i].Result[0].Results[0].State = suites.CaseResultStateErrored
			}
		}
		got := seriesByMetric(FootprintSeries(runs))
		if _, ok := got["cpuUsage"].Traces[0].Points["v1.10.0"]; ok {
			t.Fatal("errored case plotted")
		}
		if _, ok := got["cpuRequests"].Traces[0].Points["v1.10.0"]; !ok {
			t.Fatal("other cases of that version dropped")
		}
	})
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRender(t *testing.T) {
	cfg := &config.Config{Suites: []string{"node-capacity", "system-footprint", "vm-density"}}
	out := t.TempDir()
	if err := Render(cfg, loadTestRuns(t), out); err != nil {
		t.Fatal(err)
	}
	fp := read(t, filepath.Join(out, "system-footprint", "index.html"))
	for _, want := range []string{"plotly-2.35.2.min.js", "hp-43", "cpuUsage", "4a816a7", `href="../vm-density/"`} {
		if !strings.Contains(fp, want) {
			t.Errorf("system-footprint page lacks %q", want)
		}
	}
	if i, j := strings.Index(fp, `"v1.9.0"`), strings.Index(fp, `"v1.10.0"`); i < 0 || j < 0 || i > j {
		t.Errorf("v1.9.0 (%d) not before v1.10.0 (%d)", i, j)
	}
	if strings.Contains(fp, "node-capacity/") {
		t.Error("sidebar links a suite without runs")
	}
	vd := read(t, filepath.Join(out, "vm-density", "index.html"))
	for _, want := range []string{"exited with code 1", "no result.json", "being deleted"} {
		if !strings.Contains(vd, want) {
			t.Errorf("vm-density page lacks %q", want)
		}
	}
	if idx := read(t, filepath.Join(out, "index.html")); !strings.Contains(idx, `<a href="system-footprint/">system-footprint</a>`) {
		t.Errorf("index.html: %s", idx)
	}

	t.Run("missing_result", func(t *testing.T) {
		runs := loadTestRuns(t)
		for i := range runs {
			runs[i].Result = nil
		}
		if err := Render(cfg, runs, t.TempDir()); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("no_runs", func(t *testing.T) {
		out := t.TempDir()
		if err := Render(cfg, nil, out); err != nil {
			t.Fatal(err)
		}
		if idx := read(t, filepath.Join(out, "index.html")); !strings.Contains(idx, "No results yet") {
			t.Errorf("index.html: %s", idx)
		}
	})
}
