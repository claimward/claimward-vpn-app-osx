package taskfile

import (
	"bufio"
	"os"
	"strings"
	"testing"
)

// The build tasks must not carry a go-task fingerprint (sources/generates): it
// did not list go.mod, go.sum or the embedded assets, so `task bundle` answered
// "up to date" after a dependency bump and shipped the previous binary. go
// build's own cache is the only judge of freshness.
func TestBuildTasksHaveNoFingerprint(t *testing.T) {
	f, err := os.Open("../../Taskfile.yml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "#") {
			continue
		}
		if line == "sources:" || line == "generates:" {
			t.Errorf("Taskfile.yml:%d: %q makes `task` skip a build after go.mod changes", n, line)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if n < 50 {
		t.Fatalf("read %d lines of Taskfile.yml: not the Taskfile", n)
	}
}

// bundle must run once however many tasks reach it: dmg:installer named it
// directly and through bundle:installer, go-task ran both in parallel, and the
// installer's pin could be taken of a helper the other run was rewriting.
func TestBundleRunsOnceAndIsNotDoubleDepended(t *testing.T) {
	b, err := os.ReadFile("../../Taskfile.yml")
	if err != nil {
		t.Fatal(err)
	}
	var task string
	var once bool
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") && strings.HasSuffix(line, ":") {
			task = strings.TrimSpace(line)
		}
		l := strings.TrimSpace(line)
		if task == "bundle:" && l == "run: once" {
			once = true
		}
		if task == "dmg:installer:" && strings.HasPrefix(l, "deps:") && strings.Contains(l, "bundle,") {
			t.Errorf("dmg:installer lists bundle next to bundle:installer: %q", l)
		}
	}
	if !once {
		t.Error("task bundle lacks `run: once`")
	}
}
