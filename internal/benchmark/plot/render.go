package plot

import (
	"bytes"
	_ "embed"
	"fmt"
	"html/template"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/harvester/hvperf/internal/benchmark/config"
	"github.com/harvester/hvperf/internal/benchmark/redact"
	"github.com/harvester/hvperf/internal/benchmark/results"
)

//go:embed page.html.tmpl
var pageTmpl string

var page = template.Must(template.New("page").Parse(pageTmpl))

// nav is the sidebar every page shares. Root is the path from the page back
// to release/ ("./", "../" or "../../").
type nav struct {
	Title, Root, Current string
	Suites, Servers      []string
}

type pageData struct {
	nav
	Suite    string
	Status   []statusRow
	HasNotes bool // show the Note column only when some run needs one
	Notes    []versionNotes
	Figures  []figure
}

type statusRow struct {
	Version, RunAt, Commit, RunURL, NoteLabel string
	Inventories                               []string
}

// versionNotes are a version's full error messages, shown in the Notes section.
type versionNotes struct {
	Version string
	Notes   []note
}

// figure is a Plotly figure; html/template JSON-encodes it in the script.
type figure struct {
	Title  string         `json:"-"`
	Metric string         `json:"metric"`
	ID     string         `json:"id"`
	Data   []plotlyTrace  `json:"data"`
	Layout map[string]any `json:"layout"`
}

type plotlyTrace struct {
	X             []string   `json:"x"`
	Y             []*float64 `json:"y"`
	Name          string     `json:"name"`
	Type          string     `json:"type"`
	Mode          string     `json:"mode"`
	Visible       any        `json:"visible"` // true or "legendonly"
	CustomData    []string   `json:"customdata"`
	HoverText     []string   `json:"hovertext"`
	HoverTemplate string     `json:"hovertemplate"`
}

// Render writes the site under outDir: index.html (overview), <suite>/index.html
// for every config suite that has runs, and servers/<inventory>/index.html.
func Render(cfg *config.Config, runs []results.Run, outDir string) error {
	bySuite := map[string]map[string]results.Run{} // suite -> version -> run
	for _, r := range runs {
		if bySuite[r.Suite] == nil {
			bySuite[r.Suite] = map[string]results.Run{}
		}
		bySuite[r.Suite][r.Version] = r
	}
	var present []string
	for _, s := range cfg.Suites {
		if len(bySuite[s]) > 0 {
			present = append(present, s)
		}
	}
	servers := serverNames(cfg, runs)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	for _, s := range present {
		n := nav{Title: s, Root: "../", Current: s, Suites: present, Servers: servers}
		if err := writePage(filepath.Join(outDir, s), "suite", suitePage(n, bySuite[s], runs)); err != nil {
			return fmt.Errorf("render %s: %w", s, err)
		}
	}
	for _, name := range servers {
		n := nav{Title: name, Root: "../../", Current: "server/" + name, Suites: present, Servers: servers}
		if err := writePage(filepath.Join(outDir, "servers", name), "server", serverPage(n, cfg.Servers[name], runs)); err != nil {
			return fmt.Errorf("render server %s: %w", name, err)
		}
	}
	n := nav{Title: "hvperf benchmarks", Root: "./", Current: "home", Suites: present, Servers: servers}
	return writePage(outDir, "home", homePage(n, bySuite))
}

func writePage(dir, tmpl string, data any) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var b bytes.Buffer
	if err := page.ExecuteTemplate(&b, tmpl, data); err != nil {
		return err
	}
	// also covers results written before the runner redacted them
	return os.WriteFile(filepath.Join(dir, "index.html"), redact.With(b.Bytes(), "&lt;ip&gt;"), 0o644)
}

func sortedVersions(byVersion map[string]results.Run) []string {
	versions := make([]string, 0, len(byVersion))
	for v := range byVersion {
		versions = append(versions, v)
	}
	SortVersions(versions)
	return versions
}

func suitePage(n nav, byVersion map[string]results.Run, all []results.Run) pageData {
	versions := sortedVersions(byVersion)
	d := pageData{nav: n, Suite: n.Current}
	for _, v := range versions {
		r := byVersion[v]
		row := statusRow{
			Version: v, RunAt: r.Meta.StartedAt.UTC().Format("2006-01-02 15:04"),
			Commit: short(r.Meta.HvperfCommit), Inventories: r.Meta.Inventories, RunURL: r.Meta.RunURL,
		}
		var notes []note
		if r.Meta.ExitCode != 0 {
			notes = append(notes, note{"hvperf", fmt.Sprintf("exited with code %d", r.Meta.ExitCode)})
		}
		if r.Result == nil {
			notes = append(notes, note{"hvperf", "no result.json"})
		}
		for _, sr := range r.Result {
			if sr.Err != "" {
				notes = append(notes, note{"suite", sr.Err})
			}
			for _, c := range sr.Results {
				if c != nil {
					notes = append(notes, caseNotes(c)...)
				}
			}
		}
		if len(notes) > 0 {
			row.NoteLabel = noteLabel(notes)
			d.HasNotes = true
			d.Notes = append(d.Notes, versionNotes{Version: v, Notes: notes})
		}
		d.Status = append(d.Status, row)
	}
	d.Figures = figures(SuiteSeries(all, d.Suite), versions, byVersion)
	return d
}

func figures(series []Series, versions []string, byVersion map[string]results.Run) []figure {
	var out []figure
	for _, s := range series {
		hasPoint := false
		for _, t := range s.Traces {
			for _, v := range versions {
				if y, ok := t.Points[v]; ok && !math.IsNaN(y) && !math.IsInf(y, 0) {
					hasPoint = true
				}
			}
		}
		if !hasPoint {
			continue
		}
		title := s.Title
		if s.Unit != "" {
			title += " (" + s.Unit + ")"
		}
		fig := figure{ID: fmt.Sprintf("chart-%d", len(out)), Metric: s.Metric, Title: title, Layout: map[string]any{
			"title": map[string]any{"text": title, "x": 0, "xanchor": "left"},
			"xaxis": map[string]any{"type": "category", "categoryorder": "array", "categoryarray": versions},
			// plain numbers ("10,024", "1.5"), not SI suffixes like "135G"
			"yaxis":  map[string]any{"title": map[string]any{"text": s.Unit}, "rangemode": "tozero", "exponentformat": "none", "separatethousands": true},
			"margin": map[string]any{"t": 40},
			// Plotly hides the legend of a one-line chart; keep it, it names the line
			"showlegend": true,
		}}
		for _, t := range s.Traces {
			pt := plotlyTrace{Name: t.Name, Type: "scatter", Mode: "lines+markers", Visible: true,
				HoverTemplate: "%{hovertext}<extra></extra>"} // the line name is in the legend
			if !t.Visible {
				pt.Visible = "legendonly"
			}
			for _, v := range versions {
				y, ok := t.Points[v]
				m := byVersion[v].Meta
				pt.X = append(pt.X, v)
				pt.CustomData = append(pt.CustomData, m.RunURL)
				if !ok || math.IsNaN(y) || math.IsInf(y, 0) {
					pt.Y = append(pt.Y, nil)
					pt.HoverText = append(pt.HoverText, "")
					continue
				}
				pt.Y = append(pt.Y, &y)
				value := formatValue(y)
				if s.Unit != "" && s.Unit != "count" {
					value += " " + s.Unit
				}
				pt.HoverText = append(pt.HoverText, value+" · "+strings.Join(m.Inventories, ", "))
			}
			fig.Data = append(fig.Data, pt)
		}
		out = append(out, fig)
	}
	return out
}

// formatValue rounds for reading: 10,024 / 773 / 12.2 / 4 / 1.34 / 0.0782.
func formatValue(v float64) string {
	a := math.Abs(v)
	switch {
	case a >= 1000:
		s := strconv.FormatFloat(math.Round(a), 'f', 0, 64)
		for i := len(s) - 3; i > 0; i -= 3 {
			s = s[:i] + "," + s[i:]
		}
		if v < 0 {
			s = "-" + s
		}
		return s
	case a >= 100:
		return strconv.FormatFloat(v, 'f', 0, 64)
	case a >= 10:
		return trimZeros(strconv.FormatFloat(v, 'f', 1, 64))
	case a >= 1:
		return trimZeros(strconv.FormatFloat(v, 'f', 2, 64))
	default:
		return strconv.FormatFloat(v, 'g', 3, 64)
	}
}

func trimZeros(s string) string {
	return strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
}

func short(commit string) string {
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}
