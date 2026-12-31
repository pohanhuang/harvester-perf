package redact

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestString(t *testing.T) {
	cases := []struct{ in, want string }{
		{`Get "https://10.115.252.162:6443/api/v1/namespaces": EOF`, `Get "https://<ip>:6443/api/v1/namespaces": EOF`},
		{`"instance": "10.115.252.163:9796"`, `"instance": "<ip>:9796"`},
		{"http://10.115.1.6/iso/v1.9.1/", "http://<ip>/iso/v1.9.1/"},
		{"to 10.52.0.210 () port 42424, from 172.16.0.1 and 192.168.122.30", "to <ip> () port 42424, from <ip> and <ip>"},
		{"172.31.255.255 172.15.0.1 172.32.0.1", "<ip> 172.15.0.1 172.32.0.1"},
		// public and documentation addresses stay
		{"192.0.2.10 8.8.8.8 registry.suse.com", "192.0.2.10 8.8.8.8 registry.suse.com"},
		// dotted numbers that are not exactly four octets stay
		{"v1.10.0.1 1.10.0.0.1 10.1.2.3.4 10.1.2.3456 10.1.2", "v1.10.0.1 1.10.0.0.1 10.1.2.3.4 10.1.2.3456 10.1.2"},
		{"10.0.0.1.", "<ip>."},
	}
	for _, tc := range cases {
		if got := String(tc.in); got != tc.want {
			t.Errorf("String(%q)\n got %q\nwant %q", tc.in, got, tc.want)
		}
	}
}

func TestWriter(t *testing.T) {
	var out bytes.Buffer
	w := &Writer{W: &out}
	// an address split across writes, two lines in one write, a last partial line
	for _, p := range []string{"dial tcp 10.115.25", "2.162:6443: refused\n", "a 10.0.0.1\nb 192.168.1.1\nc 10.", "0.0.2"} {
		if n, err := w.Write([]byte(p)); n != len(p) || err != nil {
			t.Fatalf("Write(%q) = %d, %v", p, n, err)
		}
	}
	if got, want := out.String(), "dial tcp <ip>:6443: refused\na <ip>\nb <ip>\n"; got != want {
		t.Fatalf("before Close:\n got %q\nwant %q", got, want)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "dial tcp <ip>:6443: refused\na <ip>\nb <ip>\nc <ip>"; got != want {
		t.Fatalf("after Close:\n got %q\nwant %q", got, want)
	}
}

// TestNoPrivateIPsInRepo keeps lab addresses out of the benchmark CI sources,
// config, workflow and fixtures (fixtures use 192.0.2.0/24, RFC 5737).
// *_test.go files are skipped: they feed private addresses to the redaction.
func TestNoPrivateIPsInRepo(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	var files []string
	for _, dir := range []string{"internal/benchmark", "cmd/runner", "cmd/plotter", "hack/benchmark"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && !strings.HasSuffix(p, "_test.go") {
				files = append(files, p)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	files = append(files, filepath.Join(root, ".github", "workflows", "benchmark.yml"))
	dotted := regexp.MustCompile(`\d+(?:\.\d+){3,}`)
	for _, p := range files {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range dotted.FindAll(b, -1) {
			if !bytes.Equal(Bytes(m), m) {
				t.Errorf("%s: private address %s", p, m)
			}
		}
	}
	if len(files) < 20 {
		t.Fatalf("walked only %d files", len(files))
	}
}
