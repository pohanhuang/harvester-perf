package plot

import (
	"sort"
	"strings"

	"github.com/harvester/hvperf/internal/benchmark/results"
	"github.com/harvester/hvperf/pkg/suites"
)

// FootprintSuite retains its curated resource charts and namespace breakdowns.
const FootprintSuite = "system-footprint"

const gib = 1.0 / (1 << 30)

// Series is one chart: a metric across versions.
type Series struct {
	Metric, Title, Unit string
	Traces              []Trace // total first when present, then namespace/statistic traces
}

// Trace is one line on a chart.
type Trace struct {
	Name    string
	Visible bool               // false = Plotly legendonly (click the legend to show)
	Points  map[string]float64 // version -> value
}

type metricDef struct {
	key, title, unit string
	scale            float64
	byNamespace      bool     // the query sums by namespace; other samples carry the exporter's namespace
	match            []string // substrings of MetricResult.Query, all required
}

// footprintMetrics maps the system-footprint queries
// (hvperf internal/suites/resourcefootprint) to charts.
var footprintMetrics = []metricDef{
	{"cpuUsage", "CPU usage", "cores", 1, true, []string{"container_cpu_usage_seconds_total"}},
	{"memUsage", "Memory usage (working set)", "GiB", gib, true, []string{"container_memory_working_set_bytes"}},
	{"cpuRequests", "CPU requests", "cores", 1, true, []string{"kube_pod_container_resource_requests", `resource="cpu"`}},
	{"memRequests", "Memory requests", "GiB", gib, true, []string{"kube_pod_container_resource_requests", `resource="memory"`}},
	{"hostMemTotal", "Host memory total", "GiB", gib, false, []string{"node_memory_MemTotal_bytes"}},
	{"hostMemAvailable", "Host memory available", "GiB", gib, false, []string{"node_memory_MemAvailable_bytes"}},
	{"allocatableCPU", "Allocatable CPU", "cores", 1, false, []string{`kube_node_status_allocatable{resource="cpu"}`}},
	{"allocatableMem", "Allocatable memory", "GiB", gib, false, []string{`kube_node_status_allocatable{resource="memory"}`}},
}

func matchMetric(query string) *metricDef {
	for i, d := range footprintMetrics {
		ok := true
		for _, m := range d.match {
			ok = ok && strings.Contains(query, m)
		}
		if ok {
			return &footprintMetrics[i]
		}
	}
	return nil
}

// FootprintSeries returns one Series per footprint metric. A version gets no
// point for a metric when its case is not PASS or the query has no samples.
func FootprintSeries(runs []results.Run) []Series {
	traces := map[string]map[string]*Trace{} // metric -> trace name -> trace
	for _, d := range footprintMetrics {
		traces[d.key] = map[string]*Trace{"total": {Name: "total", Visible: true, Points: map[string]float64{}}}
	}
	for _, r := range runs {
		if r.Suite != FootprintSuite {
			continue
		}
		for _, sr := range r.Result {
			for _, c := range sr.Results {
				if c == nil || c.State != suites.CaseResultStatePassed {
					continue
				}
				for _, mr := range c.MetricResults {
					d := matchMetric(mr.Query)
					if d == nil || len(mr.Samples) == 0 {
						continue
					}
					ts := traces[d.key]
					for _, s := range mr.Samples {
						v := float64(s.Value) * d.scale
						ts["total"].Points[r.Version] += v
						if !d.byNamespace {
							continue
						}
						ns := string(s.Metric["namespace"])
						if ts[ns] == nil {
							ts[ns] = &Trace{Name: ns, Points: map[string]float64{}}
						}
						ts[ns].Points[r.Version] += v
					}
				}
			}
		}
	}
	out := make([]Series, 0, len(footprintMetrics))
	for _, d := range footprintMetrics {
		s := Series{Metric: d.key, Title: d.title, Unit: d.unit, Traces: []Trace{*traces[d.key]["total"]}}
		var names []string
		for n := range traces[d.key] {
			if n != "total" {
				names = append(names, n)
			}
		}
		sort.Strings(names)
		for _, n := range names {
			s.Traces = append(s.Traces, *traces[d.key][n])
		}
		out = append(out, s)
	}
	return out
}
