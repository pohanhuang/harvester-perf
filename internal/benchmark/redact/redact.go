// Package redact hides private IPv4 addresses (RFC 1918: 10/8, 172.16/12,
// 192.168/16) in what the benchmark CI publishes: result files, rendered pages
// and the CI log. The repo, its pages and its logs are public, and these
// addresses are the lab's (ISO server, node, cluster VIP, pods).
package redact

import (
	"bytes"
	"io"
	"regexp"
	"sync"
)

// Mask replaces each private address. A port after it stays: "https://<ip>:6443".
const Mask = "<ip>"

var private = regexp.MustCompile(`(?:10(?:\.\d{1,3}){3}|192\.168(?:\.\d{1,3}){2}|172\.(?:1[6-9]|2\d|3[01])(?:\.\d{1,3}){2})`)

// Bytes returns b with every private IPv4 address replaced by Mask.
func Bytes(b []byte) []byte { return With(b, Mask) }

// With returns b with every private IPv4 address replaced by mask (an HTML page
// needs an escaped one). A match inside a longer dotted number (v1.10.0.1,
// 10.1.2.3.4) is not an address and stays.
func With(b []byte, mask string) []byte {
	idx := private.FindAllIndex(b, -1)
	if idx == nil {
		return b
	}
	var out bytes.Buffer
	last := 0
	for _, m := range idx {
		start, end := m[0], m[1]
		if start > 0 && (isDigit(b[start-1]) || b[start-1] == '.') ||
			end < len(b) && (isDigit(b[end]) || b[end] == '.' && end+1 < len(b) && isDigit(b[end+1])) {
			continue
		}
		out.Write(b[last:start])
		out.WriteString(mask)
		last = end
	}
	out.Write(b[last:])
	return out.Bytes()
}

// String is Bytes for a string.
func String(s string) string { return string(Bytes([]byte(s))) }

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// maxLine bounds the buffered partial line; a longer one is written as is
// (redacted), so a never-ending line cannot grow the buffer without limit.
const maxLine = 64 << 10

// Writer redacts whole lines before writing them to W, so an address split
// across two Write calls is still caught. Close writes a last partial line.
// It is safe for concurrent use (hvperf's stderr is copied by exec in a goroutine).
type Writer struct {
	W   io.Writer
	mu  sync.Mutex
	buf []byte
}

func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	n := bytes.LastIndexByte(w.buf, '\n') + 1
	if n == 0 && len(w.buf) > maxLine {
		n = len(w.buf)
	}
	if n == 0 {
		return len(p), nil
	}
	_, err := w.W.Write(Bytes(w.buf[:n]))
	w.buf = append(w.buf[:0], w.buf[n:]...)
	return len(p), err
}

// Close writes what is left of the last line.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) == 0 {
		return nil
	}
	_, err := w.W.Write(Bytes(w.buf))
	w.buf = nil
	return err
}
