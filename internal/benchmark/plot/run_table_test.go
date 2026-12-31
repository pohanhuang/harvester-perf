package plot

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/harvester/hvperf/internal/benchmark/config"
	"github.com/harvester/hvperf/internal/benchmark/results"
	"github.com/harvester/hvperf/pkg/suites"
)

// One small row per version: what ran, when, on which machine, and its CI log.
// The machine links to its server page; errors link to the Notes section.
func TestRunTable(t *testing.T) {
	out := t.TempDir()
	if err := Render(&config.Config{Suites: []string{"system-footprint", "vm-density"}}, append(summaryRuns(t), loadTestRuns(t)...), out); err != nil {
		t.Fatal(err)
	}
	header := regexp.MustCompile(`<tr>(<th>[^<]*</th>)+</tr>`)
	text := read(t, filepath.Join(out, "system-footprint", "index.html"))
	if n := strings.Count(text, "<table>"); n != 1 {
		t.Fatalf("got %d tables", n)
	}
	if got, want := header.FindString(text), "<tr><th>Version</th><th>Run at (UTC)</th><th>hvperf</th><th>Inventory</th><th>CI log</th></tr>"; got != want {
		t.Fatalf("header\n got %s\nwant %s", got, want)
	}
	rows := regexp.MustCompile(`<tr><td>[^\n]*</tr>`).FindAllString(text, -1)
	if len(rows) != 3 {
		t.Fatalf("got %d version rows", len(rows))
	}
	for _, row := range rows {
		for _, want := range []string{"2026-", "4a816a7", `<a href="../servers/hp-43/">hp-43</a>`, ">log</a>"} {
			if !strings.Contains(row, want) {
				t.Errorf("row missing %q: %s", want, row)
			}
		}
	}
	for _, gone := range []string{"PASS", "result.json", "<th>Nodes</th>", "<th>Result</th>", "<h2>Notes</h2>"} {
		if strings.Contains(text, gone) {
			t.Errorf("page still shows %q", gone)
		}
	}

	// A version with an error gets a Note cell linking to its full text.
	vd := read(t, filepath.Join(out, "vm-density", "index.html"))
	if !strings.Contains(header.FindString(vd), "<th>CI log</th><th>Note</th>") {
		t.Errorf("vm-density lacks Note column: %s", header.FindString(vd))
	}
	row := regexp.MustCompile(`<tr><td>v1\.9\.0</td>[^\n]*</tr>`).FindString(vd)
	if !strings.Contains(row, `<a href="#note-v1.9.0">`) || strings.Contains(row, "being deleted") {
		t.Errorf("note cell must link to the note, not hold its text: %s", row)
	}
	_, notes, ok := strings.Cut(vd, "<h2>Notes</h2>")
	if !ok || !strings.Contains(notes, `id="note-v1.9.0"`) || !strings.Contains(notes, "being deleted") {
		t.Errorf("Notes section lacks the v1.9.0 error")
	}
}

// Notes are never cut: the whole error is on the page.
func TestRenderFullNotes(t *testing.T) {
	long := "denied: " + strings.Repeat("x", 300) + " END"
	r := results.Run{Version: "v1.7.3", Suite: "vm-density", Meta: results.Meta{Inventories: []string{"hp-43"}},
		Result: []suites.SuiteResult{{Results: []*suites.CaseResult{{CaseName: "vmi-warmup", State: suites.CaseResultStateErrored, Err: long}}}}}
	out := t.TempDir()
	if err := Render(&config.Config{Suites: []string{"vm-density"}}, []results.Run{r}, out); err != nil {
		t.Fatal(err)
	}
	text := read(t, filepath.Join(out, "vm-density", "index.html"))
	if !strings.Contains(text, long) {
		t.Error("full error text missing")
	}
	if strings.Contains(text, "…") {
		t.Error("note was cut")
	}
	if row := regexp.MustCompile(`<tr><td>v1\.7\.3</td>[^\n]*</tr>`).FindString(text); !strings.Contains(row, "vmi-warmup (ERROR)") {
		t.Errorf("note cell lacks the case label: %s", row)
	}
}

// Pages never show a private address, also from results written before the
// runner redacted them.
func TestRenderRedacts(t *testing.T) {
	r := results.Run{Version: "v1.7.3", Suite: "etcd-benchmark", Meta: results.Meta{Inventories: []string{"hp-43"}},
		Result: []suites.SuiteResult{{Results: []*suites.CaseResult{{CaseName: "etcd monitoring", State: suites.CaseResultStateErrored,
			Err: `retrying: Get "https://10.115.252.162:6443/api/v1/namespaces"`}}}}}
	out := t.TempDir()
	if err := Render(&config.Config{Suites: []string{"etcd-benchmark"}}, []results.Run{r}, out); err != nil {
		t.Fatal(err)
	}
	text := read(t, filepath.Join(out, "etcd-benchmark", "index.html"))
	if strings.Contains(text, "10.115.252.162") || !strings.Contains(text, "https://&lt;ip&gt;:6443") && !strings.Contains(text, "https://<ip>:6443") {
		t.Errorf("address not redacted:\n%s", regexp.MustCompile(`.*6443.*`).FindString(text))
	}
}
