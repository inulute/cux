package profile

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/inulute/cux/internal/paths"
	"github.com/inulute/cux/internal/registry"
)

// unreadable makes configDir's live credentials fail to read in a way that
// does not depend on file permissions, which root ignores.
func unreadable(t *testing.T, configDir string) {
	t.Helper()
	if err := os.RemoveAll(paths.ClaudeCredentialsIn(configDir)); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(paths.ClaudeCredentialsIn(configDir), 0o700); err != nil {
		t.Fatal(err)
	}
}

func identity(t *testing.T, configDir, content string) {
	t.Helper()
	if err := os.MkdirAll(paths.ClaudeDirIn(configDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.ClaudeConfigIn(configDir), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestHeldElsewherePassesOverAnUnrelatedUnreadableDirectory(t *testing.T) {
	stored := blob("t1", time.Now())
	for name, id := range map[string]string{
		"logged in as another account": `{"oauthAccount":{"emailAddress":"other@example.com"}}`,
		"names no account":             `{}`,
	} {
		t.Run(name, func(t *testing.T) {
			state, a := seat(t, stored)
			junk := Dir("junk")
			identity(t, junk, id)
			unreadable(t, junk)

			var warn bytes.Buffer
			if _, held, err := HeldElsewhere(state, a.Slot, "", stored, &warn); err != nil || held {
				t.Fatalf("HeldElsewhere = %v, %v; want the directory passed over", held, err)
			}
			if !strings.Contains(warn.String(), junk) {
				t.Errorf("warning does not name %s: %q", junk, warn.String())
			}
		})
	}
}

// A holder further on in the list is still found.
func TestHeldElsewhereLooksPastAnUnreadableDirectory(t *testing.T) {
	stored := blob("t1", time.Now())
	state, a := seat(t, stored)
	identity(t, Dir("aaa"), `{}`)
	unreadable(t, Dir("aaa"))
	login(t, Dir("zzz"), "other@example.com", stored)

	var warn bytes.Buffer
	h, held, err := HeldElsewhere(state, a.Slot, "", stored, &warn)
	if err != nil || !held || h.Dir != Dir("zzz") {
		t.Fatalf("HeldElsewhere = %+v, %v, %v; want %s", h, held, err, Dir("zzz"))
	}
}

// Where the unreadable login may well be the stored one, the answer stays
// "cannot tell".
func TestHeldElsewhereRefusesWhenTheUnreadableDirectoryMayHoldTheSeat(t *testing.T) {
	const other = `{"oauthAccount":{"emailAddress":"other@example.com"}}`
	stored := blob("t1", time.Now())
	cases := map[string]func(t *testing.T) (configDir string){
		"its identity file names the seat": func(t *testing.T) string {
			identity(t, Dir("spare"), `{"oauthAccount":{"emailAddress":"b@example.com"}}`)
			unreadable(t, Dir("spare"))
			return ""
		},
		"it is the seat's own profile": func(t *testing.T) string {
			identity(t, Dir("bb"), other)
			unreadable(t, Dir("bb"))
			return ""
		},
		"its identity file cannot be parsed": func(t *testing.T) string {
			identity(t, Dir("spare"), `{`)
			unreadable(t, Dir("spare"))
			return ""
		},
		// The directories in use are where an identity file can lag the
		// credentials, whatever account it names.
		"it is the shared login": func(t *testing.T) string {
			identity(t, "", other)
			unreadable(t, "")
			return Dir("bb")
		},
		"a running wrapper uses it": func(t *testing.T) string {
			dir := Dir("work")
			identity(t, dir, other)
			unreadable(t, dir)
			registry.UpdateSelf(func(e *registry.Entry) { e.ConfigDir = dir })
			t.Cleanup(registry.RemoveSelf)
			return ""
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			state, a := seat(t, stored)
			configDir := setup(t)
			var warn bytes.Buffer
			if _, held, err := HeldElsewhere(state, a.Slot, configDir, stored, &warn); err == nil {
				t.Fatalf("HeldElsewhere = %v, nil; want an error", held)
			}
		})
	}
}
