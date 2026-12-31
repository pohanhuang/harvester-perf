package plot

import (
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/harvester/hvperf/internal/benchmark/results"
	"github.com/harvester/hvperf/pkg/suites"
	"github.com/prometheus/common/model"
)

func summaryRuns(t *testing.T) []results.Run {
	t.Helper()
	runs, err := results.LoadRuns("testdata/all-suites")
	if err != nil {
		t.Fatal(err)
	}
	return runs
}

func findSeries(t *testing.T, ss []Series, title string) Series {
	t.Helper()
	for _, s := range ss {
		if s.Title == title {
			return s
		}
	}
	t.Fatalf("missing chart %q", title)
	return Series{}
}

func findTrace(t *testing.T, s Series, name string) Trace {
	t.Helper()
	for _, tr := range s.Traces {
		if tr.Name == name {
			return tr
		}
	}
	t.Fatalf("chart %q has no trace %q", s.Title, name)
	return Trace{}
}

func point(t *testing.T, ss []Series, title, trace, version string) float64 {
	t.Helper()
	v, ok := findTrace(t, findSeries(t, ss, title), trace).Points[version]
	if !ok {
		t.Fatalf("missing point %q / %q / %q", title, trace, version)
	}
	return v
}

// Values are taken from real hvperf output and converted by hand to the
// charted unit; a wrong field, direction, unit or scale fails here.
func TestSuiteSeriesSummaries(t *testing.T) {
	runs := summaryRuns(t)
	tests := []struct {
		suite, title, trace string
		want                float64
	}{
		{"node-capacity", "CPU", "capacity", 48},
		{"node-capacity", "CPU", "allocatable", 46.82},
		{"node-capacity", "Memory", "capacity", 131841592.0 / (1 << 20)},
		{"node-capacity", "Pods", "running", 74},
		{"vm-density", "Max healthy resources", "virtualmachineinstances", 100},
		{"vm-density", "System CPU usage", "total", 3.99667762677678},
		{"vm-density", "System memory usage", "total", 12189231331.555555 / (1 << 30)},
		{"vm-density", "KubeVirt memory usage", "virt-api", 279726762.6666667 / (1 << 30)},
		{"vm-density", "VM start time", "p99", 29.855172413793102},
		{"storage-kbench", "IOPS", "rand-read-iops", 8768.952648},
		{"storage-kbench", "IOPS", "rand-write-iops", 10024.395121},
		{"storage-kbench", "Bandwidth", "seq-read-bandwidth", 426334970.0 / (1 << 20)},
		{"storage-kbench", "Completion latency", "rand-read-lat p99", 1.335296},
		{"storage-kbench", "Completion latency", "rand-read-lat mean", 0.947624131245},
		{"storage-kbench", "Longhorn volume status (1 = yes, 0 = no)", "attached", 1},
		{"storage-kbench", "Longhorn instance manager CPU", "total", 2.884},
		{"etcd-benchmark", "Serial PUT latency", "p50", 1.5844},
		{"etcd-benchmark", "Serial RANGE (linearizable) latency", "p50", .5565},
		{"etcd-benchmark", "Serial RANGE (serializable) latency", "p99", .9796},
		{"etcd-benchmark", "Concurrent PUT latency", "p99", 46.3582},
		{"etcd-benchmark", "etcd database size", "size", 78462976.0 / (1 << 20)},
		{"etcd-benchmark", "etcd health check latency", "latency", 20.64645},
		{"etcd-benchmark", "etcd check perf throughput", "throughput", 151},
		{"etcd-benchmark", "etcd check perf latency", "slowest", 23.866},
		{"network-benchmark", "netperf throughput", "TCP_STREAM", 690.07},
		{"network-benchmark", "netperf transaction rate", "TCP_RR", 15752.15},
		{"network-benchmark", "netperf latency", "TCP_RR p99", 107},
		{"network-benchmark", "iperf3 throughput", "TCP_STREAM", 0.772858869120613},
		{"network-benchmark", "iperf3 TCP retransmits", "TCP_STREAM", 3},
		{"network-benchmark", "iperf3 UDP packet loss", "UDP_STREAM", 0.0781581990261368},
	}
	for _, tt := range tests {
		t.Run(tt.suite+"/"+tt.title+"/"+tt.trace, func(t *testing.T) {
			got := point(t, SuiteSeries(runs, tt.suite), tt.title, tt.trace, "v1.8.3")
			if math.Abs(got-tt.want) > 1e-9*math.Max(1, math.Abs(tt.want)) {
				t.Fatalf("got %v want %v", got, tt.want)
			}
		})
	}
}

// The page shows every chart at once, so each suite keeps a short list of
// readable charts instead of one chart per raw field or PromQL string.
func TestSuiteSeriesChartSet(t *testing.T) {
	runs := summaryRuns(t)
	want := map[string][]string{
		"node-capacity": {"CPU", "Ephemeral storage", "Memory", "Pods"},
		"vm-density":    {"Max healthy resources", "System CPU usage", "System memory usage", "KubeVirt CPU usage", "KubeVirt memory usage", "VM start time"},
		"storage-kbench": {"IOPS", "Bandwidth", "Completion latency",
			"Longhorn volume status (1 = yes, 0 = no)", "Longhorn instance manager CPU", "Longhorn instance manager memory"},
		"etcd-benchmark": {"etcd database size", "etcd health check latency",
			"Serial PUT latency", "Serial RANGE (linearizable) latency", "Serial RANGE (serializable) latency",
			"Concurrent PUT latency", "Concurrent RANGE (linearizable) latency", "Concurrent RANGE (serializable) latency",
			"etcd check perf throughput", "etcd check perf latency"},
		"network-benchmark": {"netperf throughput", "netperf transaction rate", "netperf latency",
			"iperf3 throughput", "iperf3 TCP retransmits", "iperf3 UDP packet loss", "iperf3 UDP jitter"},
	}
	for suite, titles := range want {
		var got []string
		for _, s := range SuiteSeries(runs, suite) {
			got = append(got, s.Title)
		}
		if !reflect.DeepEqual(got, titles) {
			t.Errorf("%s charts:\n got %q\nwant %q", suite, got, titles)
		}
	}
}

func TestSummaryUnits(t *testing.T) {
	runs := summaryRuns(t)
	tests := []struct{ suite, title, unit string }{
		{"node-capacity", "CPU", "cores"},
		{"node-capacity", "Memory", "GiB"},
		{"vm-density", "System memory usage", "GiB"},
		{"vm-density", "VM start time", "seconds"},
		{"storage-kbench", "Bandwidth", "MiB/s"},
		{"storage-kbench", "Completion latency", "ms"},
		{"etcd-benchmark", "Serial PUT latency", "ms"},
		{"etcd-benchmark", "etcd database size", "MiB"},
		{"network-benchmark", "netperf throughput", "Mbit/s"},
		{"network-benchmark", "netperf latency", "µs"},
		{"network-benchmark", "iperf3 throughput", "Gbit/s"},
		{"network-benchmark", "iperf3 UDP packet loss", "%"},
	}
	for _, tt := range tests {
		if got := findSeries(t, SuiteSeries(runs, tt.suite), tt.title).Unit; got != tt.unit {
			t.Errorf("%s/%s unit %q want %q", tt.suite, tt.title, got, tt.unit)
		}
	}
}

// Min/max memory lines are opt-in, average lines show by default.
func TestKubeVirtMemoryVisibility(t *testing.T) {
	s := findSeries(t, SuiteSeries(summaryRuns(t), "vm-density"), "KubeVirt memory usage")
	for name, visible := range map[string]bool{"virt-api": true, "virt-controller": true, "virt-api max": false, "virt-controller min": false} {
		if got := findTrace(t, s, name).Visible; got != visible {
			t.Errorf("%s visible=%v want %v", name, got, visible)
		}
	}
}

func TestPrometheusSeriesIdentityAndGaps(t *testing.T) {
	sample := func(value float64, ns string) *model.Sample {
		return &model.Sample{Metric: model.Metric{"namespace": model.LabelValue(ns)}, Value: model.SampleValue(value)}
	}
	run := func(v, window, pvc string, state suites.CaseResultState) results.Run {
		return results.Run{Version: v, Suite: "storage-kbench", Result: []suites.SuiteResult{{Results: []*suites.CaseResult{{CaseName: "monitoring", State: state, MetricResults: []*suites.MetricResult{
			{Query: "sum(cpu_usage{pvc='" + pvc + "'}[" + window + "]) by (namespace)", Samples: model.Vector{sample(2, "system"), sample(3, "apps"), sample(math.NaN(), "bad")}},
			{Query: "histogram_quantile(0.99, rate(latency_seconds_bucket[" + window + "]))", Samples: model.Vector{sample(2, ""), sample(4, "")}},
		}}}}}}
	}
	runs := []results.Run{run("v1.8.3", "263s", "run-a", suites.CaseResultStatePassed), run("v1.9.0", "289s", "run-b", suites.CaseResultStatePassed), run("v1.10.0", "300s", "run-c", suites.CaseResultStateErrored)}
	ss := SuiteSeries(runs, "storage-kbench")
	if len(ss) != 2 {
		t.Fatalf("got %d charts, want 2 stable query identities", len(ss))
	}
	for _, s := range ss {
		tr := s.Traces[0]
		want := 5.0
		if strings.Contains(s.Metric, "histogram_quantile") {
			want = 3
			if !strings.Contains(s.Title, "mean") {
				t.Error("multi-sample quantile reduction must be labeled mean")
			}
		}
		for _, v := range []string{"v1.8.3", "v1.9.0"} {
			if tr.Points[v] != want {
				t.Errorf("%s %s got %v want %v", s.Metric, v, tr.Points[v], want)
			}
		}
		for _, tr := range s.Traces {
			if _, ok := tr.Points["v1.10.0"]; ok {
				t.Error("failed case plotted")
			}
			for _, p := range tr.Points {
				if math.IsNaN(p) || math.IsInf(p, 0) {
					t.Error("non-finite sample plotted")
				}
			}
		}
	}
}

func TestCapacitySaturationIsAMeasurement(t *testing.T) {
	r := results.Run{Version: "v1.8.3", Suite: "vm-density", Result: []suites.SuiteResult{{Results: []*suites.CaseResult{{CaseName: "ramp", State: suites.CaseResultStatePassed, CapacityResults: []*suites.CapacityResult{{Resource: "vmi", Max: 50, Err: "Insufficient memory"}}}}}}}
	if got := point(t, SuiteSeries([]results.Run{r}, "vm-density"), "Max healthy resources", "vmi", "v1.8.3"); got != 50 {
		t.Fatalf("got %v", got)
	}
}

func TestPrometheusSampleCountDoesNotSplitSeries(t *testing.T) {
	runs := []results.Run{}
	for i, v := range []string{"v1.8.3", "v1.9.0"} {
		vector := model.Vector{&model.Sample{Value: 2}}
		if i == 1 {
			vector = append(vector, &model.Sample{Value: 4})
		}
		runs = append(runs, results.Run{Version: v, Suite: "etcd-benchmark", Result: []suites.SuiteResult{{Results: []*suites.CaseResult{{CaseName: "latency", State: suites.CaseResultStatePassed, MetricResults: []*suites.MetricResult{{Query: "histogram_quantile(0.99, rate(latency_seconds_bucket[263s]))", Samples: vector}}}}}}})
	}
	ss := SuiteSeries(runs, "etcd-benchmark")
	if len(ss) != 1 {
		t.Fatalf("sample count split chart into %d", len(ss))
	}
	if got := ss[0].Traces[0].Points; got["v1.8.3"] != 2 || got["v1.9.0"] != 3 {
		t.Fatalf("means: %v", got)
	}
}

func TestSuiteSeriesRejectsInvalidMeasurements(t *testing.T) {
	runs := []results.Run{{Version: "v1.8.3", Suite: "network-benchmark", Result: []suites.SuiteResult{{Results: []*suites.CaseResult{
		nil,
		{CaseName: "netperf TCP_STREAM", State: suites.CaseResultStatePassed, CmdResults: []*suites.CmdResult{nil, {Stdout: "THROUGHPUT=NaN\nTHROUGHPUT_UNITS=10^6bits/s\nP99_LATENCY=-1\n"}}},
		{CaseName: "iperf3 TCP_STREAM", State: suites.CaseResultStatePassed, CmdResults: []*suites.CmdResult{{Stdout: `{"end":{"sum_received":{"bits_per_second":123}}}`, Err: "command failed"}, {Stdout: "not json"}}},
	}}}}}
	if got := SuiteSeries(runs, "network-benchmark"); len(got) != 0 {
		t.Fatalf("invalid data plotted: %+v", got)
	}
}
