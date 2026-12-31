package plot

import (
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/harvester/hvperf/internal/benchmark/config"
	"github.com/harvester/hvperf/internal/benchmark/results"
	"github.com/harvester/hvperf/pkg/suites"
)

// Decode the actual JS payload, not just an occurrence of a metric name in HTML.
func renderedFigures(t *testing.T, text string) []figure {
	t.Helper()
	_, s, ok := strings.Cut(text, "const figures = ")
	if !ok {
		t.Fatal("no figure payload")
	}
	var figs []figure
	if err := json.NewDecoder(strings.NewReader(s)).Decode(&figs); err != nil {
		t.Fatal(err)
	}
	return figs
}

func TestRenderAllSuiteCharts(t *testing.T) {
	runs := summaryRuns(t)
	cfg := &config.Config{Suites: []string{"node-capacity", "vm-density", "storage-kbench", "etcd-benchmark", "network-benchmark"}}
	// Deliberately present versions out of order.
	for _, r := range append([]results.Run(nil), runs...) {
		r.Version = "v1.10.0"
		runs = append(runs, r)
		r.Version = "v1.7.3"
		runs = append(runs, r)
	}
	out := t.TempDir()
	if err := Render(cfg, runs, out); err != nil {
		t.Fatal(err)
	}
	for _, suite := range cfg.Suites {
		t.Run(suite, func(t *testing.T) {
			p := filepath.Join(out, suite, "index.html")
			text := read(t, p)
			figs := renderedFigures(t, text)
			if len(figs) == 0 {
				t.Fatalf("%s has no charts", suite)
			}
			ids := map[string]bool{}
			for _, f := range figs {
				if ids[f.ID] {
					t.Fatalf("duplicate chart ID %s", f.ID)
				}
				ids[f.ID] = true
				axis := f.Layout["xaxis"].(map[string]any)
				if !reflect.DeepEqual(axis["categoryarray"], []any{"v1.7.3", "v1.8.3", "v1.10.0"}) {
					t.Fatalf("wrong x order: %v", axis)
				}
				if len(f.Data) == 0 {
					t.Fatal("no traces")
				}
				for _, tr := range f.Data {
					if len(tr.X) != 3 || len(tr.Y) != 3 {
						t.Fatalf("missing chart points: %+v", tr)
					}
				}
			}
			if strings.Contains(text, "<details") {
				t.Fatal("charts must all be shown, not behind toggles")
			}
			// Same inputs must produce byte-identical output, despite map iteration.
			before, _ := os.ReadFile(p)
			if err := Render(cfg, runs, out); err != nil {
				t.Fatal(err)
			}
			after, _ := os.ReadFile(p)
			if string(before) != string(after) {
				t.Fatal("nondeterministic page")
			}
		})
	}
}

func TestRenderedChartInteraction(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is needed to execute the emitted JavaScript")
	}
	out := t.TempDir()
	runs := append(summaryRuns(t), loadTestRuns(t)...)
	cfg := &config.Config{Suites: []string{"node-capacity", "system-footprint", "vm-density", "storage-kbench", "etcd-benchmark", "network-benchmark"}}
	if err := Render(cfg, runs, out); err != nil {
		t.Fatal(err)
	}
	for _, suite := range cfg.Suites {
		t.Run(suite, func(t *testing.T) {
			b, err := exec.Command(node, "testdata/check-page.cjs", filepath.Join(out, suite, "index.html")).CombinedOutput()
			if err != nil {
				t.Fatalf("%v: %s", err, b)
			}
			t.Log(strings.TrimSpace(string(b)))
		})
	}
}

func TestRenderCaseDiagnostics(t *testing.T) {
	r := results.Run{Version: "v1.7.3", Suite: "vm-density", Result: []suites.SuiteResult{{Results: []*suites.CaseResult{
		{CaseName: "vmi-warmup", State: suites.CaseResultStateErrored, Err: `VM <warmup> not found`, CmdResults: []*suites.CmdResult{nil, {Err: "exec failed"}}, MetricResults: []*suites.MetricResult{nil, {Err: "query failed", Warnings: []string{"partial response"}}}, CapacityResults: []*suites.CapacityResult{nil, {CleanupErr: "cleanup failed"}}},
	}}}}
	out := t.TempDir()
	if err := Render(&config.Config{Suites: []string{"vm-density"}}, []results.Run{r}, out); err != nil {
		t.Fatal(err)
	}
	text := read(t, filepath.Join(out, "vm-density", "index.html"))
	for _, want := range []string{"VM &lt;warmup&gt; not found", "vmi-warmup", "exec failed", "query failed", "partial response", "cleanup failed", "vmi-warmup (ERROR)", "<th>Note</th>", "No plottable measurements"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing explanation %q", want)
		}
	}
	if strings.Contains(text, `VM <warmup>`) {
		t.Error("unescaped error HTML")
	}
	if len(renderedFigures(t, text)) != 0 {
		t.Error("failed case has chart data")
	}
}

// Failed intermediate releases must break a line rather than imply a measured
// trend through an unmeasured version.
func TestFiguresWithoutFiniteMeasurements(t *testing.T) {
	for _, series := range [][]Series{
		FootprintSeries(nil),
		{{Metric: "bad", Traces: []Trace{{Name: "bad", Points: map[string]float64{"v1.8.3": math.NaN()}}}}},
	} {
		if got := figures(series, []string{"v1.8.3"}, map[string]results.Run{}); len(got) != 0 {
			t.Errorf("empty/non-finite charts emitted: %d", len(got))
		}
	}
}

// Hover shows only the value and the machine; the axis shows plain numbers.
func TestFiguresHoverAndAxis(t *testing.T) {
	run := results.Run{Version: "v1.8.3", Meta: results.Meta{Inventories: []string{"hp-43"}}}
	tests := []struct {
		unit  string
		value float64
		want  string
	}{
		{"cores", 3.99667762677678, "4 cores · hp-43"},
		{"GiB", 11.352, "11.4 GiB · hp-43"},
		{"IOPS", 10024.395121, "10,024 IOPS · hp-43"},
		{"%", 0.0781581990261368, "0.0782 % · hp-43"},
		{"ms", 1.335296, "1.34 ms · hp-43"},
		{"count", 200, "200 · hp-43"},
		{"", 1, "1 · hp-43"},
	}
	for _, tt := range tests {
		f := figures([]Series{{Title: "x", Unit: tt.unit, Traces: []Trace{{Name: "total", Visible: true, Points: map[string]float64{"v1.8.3": tt.value}}}}},
			[]string{"v1.8.3"}, map[string]results.Run{"v1.8.3": run})
		if got := f[0].Data[0].HoverText[0]; got != tt.want {
			t.Errorf("hover %q want %q", got, tt.want)
		}
		y := f[0].Layout["yaxis"].(map[string]any)
		// The hover box holds only the value; the line's name is in the legend,
		// which must show even for a one-line chart (Plotly hides it by default).
		if tmpl := f[0].Data[0].HoverTemplate; tmpl != "%{hovertext}<extra></extra>" {
			t.Errorf("hover template %q adds a name box", tmpl)
		}
		if f[0].Layout["showlegend"] != true {
			t.Errorf("one-line chart hides its legend: %v", f[0].Layout["showlegend"])
		}
		if y["exponentformat"] != "none" || y["separatethousands"] != true {
			t.Errorf("y axis not plain numbers: %v", y)
		}
		wantTitle := "x (" + tt.unit + ")"
		if tt.unit == "" {
			wantTitle = "x"
		}
		if title := f[0].Layout["title"].(map[string]any)["text"]; title != wantTitle {
			t.Errorf("chart title %v", title)
		}
	}
}

func TestFiguresMissingReleaseGap(t *testing.T) {
	versions := []string{"v1.7.3", "v1.8.3", "v1.10.0"}
	data := map[string]results.Run{}
	for _, v := range versions {
		data[v] = results.Run{Version: v}
	}
	f := figures([]Series{{Metric: "latency", Title: "Latency", Unit: "ms", Traces: []Trace{{Name: "p99", Visible: true, Points: map[string]float64{"v1.7.3": 2, "v1.10.0": 4}}}}}, versions, data)
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"y":[2,null,4]`) {
		t.Fatalf("missing release not represented as null: %s", b)
	}
}
