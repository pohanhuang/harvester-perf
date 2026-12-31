package plot

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/harvester/hvperf/internal/benchmark/config"
)

// The home page is an overview, not a redirect: every suite with what it
// measures, the versions it covers and when it last ran, plus the servers.
func TestHomePage(t *testing.T) {
	cfg := &config.Config{Suites: []string{"node-capacity", "system-footprint", "vm-density"}}
	out := t.TempDir()
	if err := Render(cfg, append(summaryRuns(t), loadTestRuns(t)...), out); err != nil {
		t.Fatal(err)
	}
	home := read(t, filepath.Join(out, "index.html"))
	if strings.Contains(home, "http-equiv") {
		t.Fatal("home page still redirects")
	}
	row := func(suite string) string {
		return regexp.MustCompile(`<tr><td><a href="` + suite + `/">` + suite + `</a></td>[^\n]*</tr>`).FindString(home)
	}
	for suite, want := range map[string][]string{
		"node-capacity":    {"pod capacity", "v1.8.3", "2026-12-30 19:48"},
		"system-footprint": {"system namespaces", "v1.9.0 – master (3)"},
		"vm-density":       {"saturates", "v1.8.3 – master (3)"},
	} {
		r := row(suite)
		if r == "" {
			t.Errorf("no row for %s", suite)
		}
		for _, w := range want {
			if !strings.Contains(r, w) {
				t.Errorf("%s row lacks %q: %s", suite, w, r)
			}
		}
	}
	if !strings.Contains(home, `<a href="servers/hp-43/">hp-43</a>`) {
		t.Error("home page does not link the server")
	}

	t.Run("no runs", func(t *testing.T) {
		out := t.TempDir()
		if err := Render(cfg, nil, out); err != nil {
			t.Fatal(err)
		}
		if home := read(t, filepath.Join(out, "index.html")); !strings.Contains(home, "No results yet") {
			t.Errorf("index.html: %s", home)
		}
	})
}

// A server page shows what people recorded in config.yaml next to what
// node-capacity detected on each version.
func TestServerPage(t *testing.T) {
	cfg := &config.Config{
		Suites: []string{"node-capacity", "vm-density"},
		Servers: map[string]map[string]string{
			"hp-43":    {"CPU model": "test <b>", "Location": "lab"},
			"spare-01": {"Location": "rack 2"},
		},
	}
	out := t.TempDir()
	if err := Render(cfg, append(summaryRuns(t), loadTestRuns(t)...), out); err != nil {
		t.Fatal(err)
	}
	page := read(t, filepath.Join(out, "servers", "hp-43", "index.html"))
	for _, want := range []string{
		"<th>CPU model</th><td>test &lt;b&gt;</td>", "<th>Location</th><td>lab</td>",
		// detected on v1.8.3 by node-capacity
		"<td>v1.8.3</td><td>Harvester v1.8.3</td><td>6.12.0-160000.42-default</td><td>v1.35.10&#43;rke2r1</td><td>48</td><td>126 GiB</td>",
		"<td>sda</td><td>1.4T</td><td>LOGICAL VOLUME</td><td>HDD</td>",
		"<td>nvme0n1</td><td>931.5G</td><td>Samsung SSD 990 EVO 1TB</td><td>SSD</td>",
		`href="../../vm-density/"`, `href="../../"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("hp-43 page lacks %q", want)
		}
	}
	for _, gone := range []string{"VIRTUAL-DISK", "loop0", "test <b>"} { // Longhorn volumes, the OS image, raw HTML
		if strings.Contains(page, gone) {
			t.Errorf("hp-43 page shows %q", gone)
		}
	}
	// recorded but never ran: still has its page
	if spare := read(t, filepath.Join(out, "servers", "spare-01", "index.html")); !strings.Contains(spare, "rack 2") || !strings.Contains(spare, "No node-capacity results") {
		t.Errorf("spare-01 page: %s", spare)
	}
	// ran but nothing recorded: the page says where to record it
	cfg.Servers = nil
	out = t.TempDir()
	if err := Render(cfg, summaryRuns(t), out); err != nil {
		t.Fatal(err)
	}
	if p := read(t, filepath.Join(out, "servers", "hp-43", "index.html")); !strings.Contains(p, "servers:") {
		t.Errorf("empty server page does not say where to record: %s", p)
	}
	// every page's sidebar lists the servers
	suite := read(t, filepath.Join(out, "vm-density", "index.html"))
	if !strings.Contains(suite, `<a href="../servers/hp-43/"`) || !strings.Contains(suite, `<a href="../">Overview</a>`) {
		t.Error("suite sidebar lacks Overview / server links")
	}
}
