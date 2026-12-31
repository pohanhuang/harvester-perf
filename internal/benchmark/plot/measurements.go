package plot

import (
	"math"
	"regexp"
	"sort"
	"strings"

	"github.com/harvester/hvperf/internal/benchmark/results"
	"github.com/harvester/hvperf/pkg/suites"
	"k8s.io/apimachinery/pkg/api/resource"
)

const mib = 1.0 / (1 << 20)

// A measurement may be repeated on several nodes. Keep a mean instead of
// silently adding rates/percentiles or splitting comparison lines by machine.
type measurement struct {
	series Series
	traces []string // insertion order
	hidden map[string]bool
	sums   map[string]map[string]float64
	counts map[string]map[string]int
}

// collector keeps charts and traces in the order hvperf reports them, so a
// page reads in the suite's own order (capacity, then usage, then latency...).
type collector struct {
	m     map[string]*measurement
	order []string
}

func newCollector() *collector { return &collector{m: map[string]*measurement{}} }

func (c *collector) get(title, unit string) *measurement {
	key := title + "\x00" + unit
	m := c.m[key]
	if m == nil {
		m = &measurement{series: Series{Metric: title, Title: title, Unit: unit}, hidden: map[string]bool{},
			sums: map[string]map[string]float64{}, counts: map[string]map[string]int{}}
		c.m[key] = m
		c.order = append(c.order, key)
	}
	return m
}

func (c *collector) add(title, unit, trace, version string, value float64) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return
	}
	m := c.get(title, unit)
	if m.sums[trace] == nil {
		m.sums[trace] = map[string]float64{}
		m.counts[trace] = map[string]int{}
		m.traces = append(m.traces, trace)
	}
	m.sums[trace][version] += value
	m.counts[trace][version]++
}

func (c *collector) series() []Series {
	out := make([]Series, 0, len(c.order))
	for _, k := range c.order {
		m := c.m[k]
		s := m.series
		_, hasTotal := m.sums["total"]
		repeated := false
		for _, n := range m.traces {
			// With a total line, the breakdown (namespaces) is opt-in in the legend.
			t := Trace{Name: n, Visible: !m.hidden[n] && (!hasTotal || n == "total"), Points: map[string]float64{}}
			for v, sum := range m.sums[n] {
				t.Points[v] = sum / float64(m.counts[n][v])
				repeated = repeated || m.counts[n][v] > 1
			}
			s.Traces = append(s.Traces, t)
		}
		if repeated {
			s.Title += " (mean across nodes)"
		}
		out = append(out, s)
	}
	return out
}

// SuiteSeries collects benchmark measurements, not command configuration,
// timestamps or object IDs. The hvperf structs remain the result contract.
func SuiteSeries(runs []results.Run, suite string) []Series {
	if suite == FootprintSuite {
		return FootprintSeries(runs)
	}
	c := newCollector()
	for _, r := range runs {
		if r.Suite != suite {
			continue
		}
		for _, sr := range r.Result {
			for _, cr := range sr.Results {
				if cr == nil || cr.State != suites.CaseResultStatePassed {
					continue
				}
				for _, cap := range cr.CapacityResults {
					if cap != nil { // Err is why the ramp stopped; Max is still confirmed
						name, _, _ := strings.Cut(cap.Resource, ".")
						c.add("Max healthy resources", "count", name, r.Version, float64(cap.Max))
					}
				}
				c.nodeResources(r.Version, cr.K8sResourceResults)
				for _, mr := range cr.MetricResults {
					if mr != nil && mr.Err == "" {
						c.prometheus(r.Version, mr)
					}
				}
				for _, cmd := range cr.CmdResults {
					if cmd != nil && cmd.Err == "" {
						c.command(suite, cr.CaseName, r.Version, cmd)
					}
				}
			}
		}
	}
	return c.series()
}

// nodeResources charts the node quantities ("cpu.capacity", "memory.allocatable",
// ...) summed over nodes: one chart per resource, one line per field.
func (c *collector) nodeResources(version string, krs []*suites.K8sResourceResult) {
	totals := map[string]float64{}
	for _, kr := range krs {
		if kr == nil || kr.Err != "" {
			continue
		}
		for key, text := range kr.Data {
			if q, err := resource.ParseQuantity(text); err == nil { // skips os.image, kernel.version, ...
				totals[key] += q.AsApproximateFloat64()
			}
		}
	}
	keys := make([]string, 0, len(totals))
	for k := range totals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		res, field, ok := strings.Cut(key, ".")
		if !ok {
			res, field = key, "total"
		}
		title, unit, scale := res, "count", 1.0
		switch res {
		case "cpu":
			title, unit = "CPU", "cores"
		case "memory":
			title, unit, scale = "Memory", "GiB", gib
		case "ephemeral-storage":
			title, unit, scale = "Ephemeral storage", "GiB", gib
		case "pods":
			title = "Pods"
		}
		c.add(title, unit, field, version, totals[key]*scale)
	}
}

// promRule names a known hvperf PromQL query. Queries are matched by
// substrings, so run-specific windows and PVC names do not matter.
type promRule struct {
	match              []string
	title, trace, unit string
	scale              float64
	hidden, skip       bool
}

var promRules = []promRule{
	// vm-density repeats the namespace totals grouped by node; lines are not split by machine.
	{match: []string{"sum by (node)", "container_"}, skip: true},
	{match: []string{"by (namespace", "container_cpu_usage_seconds_total"}, title: "System CPU usage", trace: "total", unit: "cores", scale: 1},
	{match: []string{"by (namespace", "container_memory_working_set_bytes"}, title: "System memory usage", trace: "total", unit: "GiB", scale: gib},
	{match: []string{"virt-api-", "container_cpu_usage"}, title: "KubeVirt CPU usage", trace: "virt-api", unit: "cores", scale: 1},
	{match: []string{"virt-controller-", "container_cpu_usage"}, title: "KubeVirt CPU usage", trace: "virt-controller", unit: "cores", scale: 1},
	{match: []string{"avg_over_time", "virt-api-", "memory"}, title: "KubeVirt memory usage", trace: "virt-api", unit: "GiB", scale: gib},
	{match: []string{"max_over_time", "virt-api-", "memory"}, title: "KubeVirt memory usage", trace: "virt-api max", unit: "GiB", scale: gib, hidden: true},
	{match: []string{"min_over_time", "virt-api-", "memory"}, title: "KubeVirt memory usage", trace: "virt-api min", unit: "GiB", scale: gib, hidden: true},
	{match: []string{"avg_over_time", "virt-controller-", "memory"}, title: "KubeVirt memory usage", trace: "virt-controller", unit: "GiB", scale: gib},
	{match: []string{"max_over_time", "virt-controller-", "memory"}, title: "KubeVirt memory usage", trace: "virt-controller max", unit: "GiB", scale: gib, hidden: true},
	{match: []string{"min_over_time", "virt-controller-", "memory"}, title: "KubeVirt memory usage", trace: "virt-controller min", unit: "GiB", scale: gib, hidden: true},
	{match: []string{"histogram_quantile(0.50", "kubevirt_vmi_phase_transition"}, title: "VM start time", trace: "p50", unit: "seconds", scale: 1},
	{match: []string{"histogram_quantile(0.95", "kubevirt_vmi_phase_transition"}, title: "VM start time", trace: "p95", unit: "seconds", scale: 1},
	{match: []string{"histogram_quantile(0.99", "kubevirt_vmi_phase_transition"}, title: "VM start time", trace: "p99", unit: "seconds", scale: 1},
	{match: []string{"longhorn_volume_robustness"}, title: "Longhorn volume status (1 = yes, 0 = no)", trace: "healthy", unit: "", scale: 1},
	{match: []string{"longhorn_volume_state"}, title: "Longhorn volume status (1 = yes, 0 = no)", trace: "attached", unit: "", scale: 1},
	{match: []string{"longhorn_instance_manager_cpu_usage_millicpu"}, title: "Longhorn instance manager CPU", trace: "total", unit: "cores", scale: .001},
	{match: []string{"longhorn_instance_manager_memory_usage_bytes"}, title: "Longhorn instance manager memory", trace: "total", unit: "GiB", scale: gib},
	{match: []string{"etcd_disk_wal_fsync_duration"}, title: "etcd disk latency p99", trace: "WAL fsync", unit: "ms", scale: 1000},
	{match: []string{"etcd_disk_backend_commit_duration"}, title: "etcd disk latency p99", trace: "backend commit", unit: "ms", scale: 1000},
	{match: []string{"etcd_disk_wal_write_bytes_total"}, title: "etcd WAL write rate", trace: "total", unit: "MiB/s", scale: mib},
	{match: []string{"etcd_network_peer_round_trip_time"}, title: "etcd peer round-trip p99", trace: "total", unit: "ms", scale: 1000},
	{match: []string{"etcd_network_peer_sent_failures_total"}, title: "etcd peer failures", trace: "sent", unit: "per second", scale: 1},
	{match: []string{"etcd_network_peer_received_failures_total"}, title: "etcd peer failures", trace: "received", unit: "per second", scale: 1},
}

var (
	// hvperf inserts elapsed seconds into these selectors. Fixed windows such as
	// [2m] and subquery resolution stay distinct; only the measurement window varies.
	measuredWindow = regexp.MustCompile(`\[[0-9]+s(:[0-9]+s)?\]`)
	pvcSelector    = regexp.MustCompile(`\bpvc\s*=\s*('[^']*'|"[^"]*")`)
	namespaceSet   = regexp.MustCompile(`namespace=~"[^"]*"`)
)

func normalizedQuery(q string) string {
	q = measuredWindow.ReplaceAllString(q, "[window$1]")
	q = pvcSelector.ReplaceAllString(q, `pvc="<run-pvc>"`)
	return namespaceSet.ReplaceAllString(q, `namespace=~"<system-namespaces>"`)
}

// ruleFor names a query; an unknown query keeps its normalized PromQL as title.
func ruleFor(q string) promRule {
	for _, r := range promRules {
		ok := true
		for _, m := range r.match {
			ok = ok && strings.Contains(q, m)
		}
		if ok {
			return r
		}
	}
	r := promRule{title: normalizedQuery(q), trace: "total", unit: "value", scale: 1}
	switch {
	case strings.Contains(q, "memory") && strings.Contains(q, "bytes"):
		r.unit, r.scale = "GiB", gib
	case strings.Contains(q, "millicpu"):
		r.unit, r.scale = "cores", .001
	case strings.Contains(q, "cpu_usage_seconds_total"):
		r.unit = "cores"
	case strings.Contains(q, "seconds"):
		r.unit = "seconds"
	}
	return r
}

func (c *collector) prometheus(version string, mr *suites.MetricResult) {
	rule := ruleFor(mr.Query)
	if rule.skip {
		return
	}
	// Sums of resource usage are additive; sums inside histogram_quantile are
	// bucket aggregation, NOT permission to add the resulting percentiles.
	additive := strings.Contains(mr.Query, "sum") && !strings.Contains(mr.Query, "histogram_quantile")
	type aggregate struct {
		sum float64
		n   int
	}
	groups := map[string]aggregate{}
	total := aggregate{}
	for _, sample := range mr.Samples {
		if sample == nil {
			continue
		}
		v := float64(sample.Value) * rule.scale
		if math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}
		total.sum += v
		total.n++
		// Namespace labels on exporter samples are not necessarily grouping labels.
		if strings.Contains(mr.Query, "by (namespace") {
			if ns := string(sample.Metric["namespace"]); ns != "" {
				g := groups[ns]
				g.sum += v
				g.n++
				groups[ns] = g
			}
		}
	}
	if total.n == 0 {
		return
	}
	if !additive {
		total.sum /= float64(total.n)
	}
	c.add(rule.title, rule.unit, rule.trace, version, total.sum)
	m := c.get(rule.title, rule.unit)
	m.hidden[rule.trace] = rule.hidden
	if !additive && total.n > 1 && !strings.Contains(m.series.Title, "mean") {
		m.series.Title += " (mean across samples)"
	}
	names := make([]string, 0, len(groups))
	for ns := range groups {
		names = append(names, ns)
	}
	sort.Strings(names)
	for _, ns := range names {
		g := groups[ns]
		if !additive {
			g.sum /= float64(g.n)
		}
		c.add(rule.title, rule.unit, ns, version, g.sum)
	}
}
