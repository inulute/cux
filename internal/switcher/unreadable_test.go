package switcher

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/inulute/cux/internal/paths"
)

// A directory that has nothing to do with the seat must not stop a shared
// switch just because its credentials cannot be read.
func TestSwitchToSurvivesAnUnrelatedUnreadableDirectory(t *testing.T) {
	isolate(t)
	addSeatForUnreadableTest(t, "a@example.com", "uuid-a", "token-a")
	addSeatForUnreadableTest(t, "b@example.com", "uuid-b", "token-b")

	junk := filepath.Join(paths.Home(), ".claude-junk")
	if err := os.MkdirAll(filepath.Join(junk, ".credentials.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(junk, ".claude.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, to, err := SwitchTo("1"); err != nil || to.Email != "a@example.com" {
		t.Fatalf("SwitchTo = %q, %v", to.Email, err)
	}
}

func addSeatForUnreadableTest(t *testing.T, email, uuid, token string) {
	t.Helper()
	setLive(t, email, uuid, token)
	if _, _, err := AddCurrent(0, "", true, false); err != nil {
		t.Fatalf("add %s: %v", email, err)
	}
}
