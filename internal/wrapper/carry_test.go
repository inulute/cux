package wrapper

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// carryFile writes content at rel under dir with the given modification time.
func carryFile(t *testing.T, dir, rel, content string, mtime time.Time) string {
	t.Helper()
	path := filepath.Join(dir, "projects", "-work", rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	return path
}

func readString(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCarryTranscriptsNeverLosesEitherCopy(t *testing.T) {
	old := time.Now().Add(-time.Hour)
	recent := time.Now()
	// Longer than one comparison chunk, so a difference past the first
	// chunk has to be noticed too.
	long := strings.Repeat("{\"turn\":0}\n", 20000)

	cases := []struct {
		name             string
		src, dst         string
		srcTime, dstTime time.Time
		want             string
		warn             bool
	}{
		{"source continues the destination", "a\nb\n", "a\n", recent, old, "a\nb\n", false},
		{"source continues a newer destination", "a\nb\n", "a\n", old, recent, "a\nb\n", false},
		{"destination continues the source", "a\n", "a\nb\n", recent, old, "a\nb\n", false},
		{"same content", "a\n", "a\n", recent, old, "a\n", false},
		{"diverged, destination older and longer", "a\nA\n", "a\nB-turn-1\n", recent, old, "a\nB-turn-1\n", true},
		{"diverged, destination newer and shorter", "a\nA-turn-1\n", "a\nB\n", old, recent, "a\nB\n", true},
		{"diverged, destination older and shorter", "a\nA-turn-1\n", "a\nB\n", recent, old, "a\nB\n", true},
		{"diverged past the first chunk", long + "A-turn-1\n", long + "B\n", recent, old, long + "B\n", true},
		{"long source continues the destination", long + "A\n", long, recent, old, long + "A\n", false},
	}
	// The transcript and a file of its sidecar directory follow one rule.
	for _, rel := range []string{"s1.jsonl", filepath.Join("s1", "subagents", "agent.jsonl")} {
		for _, tc := range cases {
			t.Run(rel+"/"+tc.name, func(t *testing.T) {
				from, to := t.TempDir(), t.TempDir()
				if rel != "s1.jsonl" {
					carryFile(t, from, "s1.jsonl", "a\n", old)
				}
				src := carryFile(t, from, rel, tc.src, tc.srcTime)
				dst := carryFile(t, to, rel, tc.dst, tc.dstTime)

				var out bytes.Buffer
				carryTranscripts(from, to, &out, "s1")

				if got := readString(t, dst); got != tc.want {
					t.Errorf("destination is %d bytes ending %q, want %d bytes ending %q",
						len(got), tail(got), len(tc.want), tail(tc.want))
				}
				if got := readString(t, src); got != tc.src {
					t.Errorf("source changed: %q", tail(got))
				}
				if !tc.warn && out.Len() != 0 {
					t.Errorf("unexpected output: %s", out.String())
				}
				if tc.warn && (!strings.Contains(out.String(), src) || !strings.Contains(out.String(), dst)) {
					t.Errorf("warning does not name both copies: %q", out.String())
				}
			})
		}
	}
}

func tail(s string) string {
	if len(s) > 20 {
		return s[len(s)-20:]
	}
	return s
}

func TestCarryTranscriptsCopiesAMissingTranscriptAndSidecar(t *testing.T) {
	from, to := t.TempDir(), t.TempDir()
	carryFile(t, from, "s1.jsonl", "a\n", time.Now())
	carryFile(t, from, filepath.Join("s1", "tool-results", "r.txt"), "result", time.Now())

	var out bytes.Buffer
	carryTranscripts(from, to, &out, "s1")

	project := filepath.Join(to, "projects", "-work")
	if got := readString(t, filepath.Join(project, "s1.jsonl")); got != "a\n" {
		t.Errorf("transcript = %q", got)
	}
	if got := readString(t, filepath.Join(project, "s1", "tool-results", "r.txt")); got != "result" {
		t.Errorf("sidecar = %q", got)
	}
	if out.Len() != 0 {
		t.Errorf("unexpected output: %s", out.String())
	}
}
