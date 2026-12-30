package switcher

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/inulute/cux/internal/creds"
	"github.com/inulute/cux/internal/paths"
	"github.com/inulute/cux/internal/store"
)

const mcpKeys = `"mcpOAuth":{"server":{"accessToken":"mcp-token"}}`

// withMCP is blobFor(token) with an MCP server login stored next to it.
func withMCP(token string) string {
	return blobFor(token)[:len(blobFor(token))-1] + "," + mcpKeys + "}"
}

// assertLogin checks that blob carries token's account login and, when
// wantMCP, still the MCP server login.
func assertLogin(t *testing.T, what, blob, token string, wantMCP bool) {
	t.Helper()
	if got, err := creds.ExtractAccessToken(blob); err != nil || got != token {
		t.Errorf("%s account token = %q, %v; want %q", what, got, err, token)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(blob), &doc); err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	if _, ok := doc["mcpOAuth"]; ok != wantMCP {
		t.Errorf("%s has mcpOAuth = %v, want %v: %s", what, ok, wantMCP, blob)
	}
}

func reloginAs(t *testing.T, a store.Account, token string) (ReloginResult, error) {
	t.Helper()
	return Relogin("1", func(dir, email string) error {
		writeLogin(t, dir, a.Email, a.UUID, a.OrgUUID, token)
		return nil
	}, &bytes.Buffer{})
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReloginKeepsTheOtherKeysOfTheLiveLoginAndTheBackup(t *testing.T) {
	live, _ := twoSeats(t)
	writeFile(t, paths.ClaudeCredentials(), withMCP("token-work"))
	if err := creds.WriteBackup(live.Slot, live.Email, withMCP("token-work")); err != nil {
		t.Fatal(err)
	}

	if _, err := reloginAs(t, live, "token-work-new"); err != nil {
		t.Fatalf("Relogin: %v", err)
	}
	assertLogin(t, "live", readLiveCreds(t), "token-work-new", true)
	backup, err := creds.ReadBackup(live.Slot, live.Email)
	if err != nil {
		t.Fatal(err)
	}
	assertLogin(t, "backup", backup, "token-work-new", true)
}

// Claude Code can be left with only the MCP server logins: the account login
// is what relogin adds back.
func TestReloginKeepsTheKeysOfALiveLoginWithoutAnAccountToken(t *testing.T) {
	live, _ := twoSeats(t)
	writeFile(t, paths.ClaudeCredentials(), "{"+mcpKeys+"}")

	if _, err := reloginAs(t, live, "token-work-new"); err != nil {
		t.Fatalf("Relogin: %v", err)
	}
	assertLogin(t, "live", readLiveCreds(t), "token-work-new", true)
}

func TestReloginWritesALiveLoginThatIsMissing(t *testing.T) {
	live, _ := twoSeats(t)
	if err := os.Remove(paths.ClaudeCredentials()); err != nil {
		t.Fatal(err)
	}

	if _, err := reloginAs(t, live, "token-work-new"); err != nil {
		t.Fatalf("Relogin: %v", err)
	}
	assertLogin(t, "live", readLiveCreds(t), "token-work-new", false)
}

// Credentials cux cannot parse may still hold logins a person can recover,
// so they are left alone. The slot is saved all the same.
func TestReloginLeavesALiveLoginItCannotParse(t *testing.T) {
	live, _ := twoSeats(t)
	broken := "{" + mcpKeys
	writeFile(t, paths.ClaudeCredentials(), broken)

	if _, err := reloginAs(t, live, "token-work-new"); err == nil {
		t.Fatal("Relogin succeeded without being able to write the live login")
	}
	if got := readLiveCreds(t); got != broken {
		t.Errorf("live credentials changed: %q", got)
	}
	backup, err := creds.ReadBackup(live.Slot, live.Email)
	if err != nil {
		t.Fatal(err)
	}
	assertLogin(t, "backup", backup, "token-work-new", false)
}
