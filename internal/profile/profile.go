// Package profile knows where a seat's login can be live.
//
// Claude Code keeps a login per configuration directory: the shared one
// ($HOME/.claude, or $CLAUDE_CONFIG_DIR) and a seat's own profile,
// $HOME/.claude-<alias>, that a terminal-scoped switch points a terminal
// at. A refresh token must be live in one of them at most. The OAuth server
// rotates the refresh token on every refresh and revokes the old one, so
// two directories holding one token sign each other out: whichever
// refreshes first revokes the other.
//
// cux's own backup of a seat is the one copy allowed beside the live one,
// and only because cux never refreshes it while another directory it can
// find runs on the same token: the monitor refreshes a backup only when no
// directory but its own process's, which it can hand the new token to,
// holds that token. This package is where that is decided: which directories hold a seat, whether a stored login may be
// copied into a profile, and how a profile's login and the backup follow
// each other.
package profile

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/inulute/cux/internal/claudecfg"
	"github.com/inulute/cux/internal/creds"
	"github.com/inulute/cux/internal/hookinstall"
	"github.com/inulute/cux/internal/paths"
	"github.com/inulute/cux/internal/registry"
	"github.com/inulute/cux/internal/store"
)

const (
	// EnvScope marks a process that runs on a seat's own profile because of
	// a terminal-scoped switch.
	EnvScope = "CUX_SCOPE"
	// ScopeTerminal is EnvScope's value in such a process.
	ScopeTerminal = "terminal"
	// EnvSharedConfigDir records the CLAUDE_CONFIG_DIR a terminal had before
	// a terminal-scoped switch pointed it at a profile ("" for the default),
	// so the shared login can still be found from inside the profile.
	EnvSharedConfigDir = "CUX_SHARED_CONFIG_DIR"
)

// TerminalScoped reports whether this process runs on a seat's own profile
// through a terminal-scoped switch.
func TerminalScoped() bool {
	return os.Getenv(EnvScope) == ScopeTerminal
}

// SharedDir is the configuration directory whose login every session of
// this terminal shares: CLAUDE_CONFIG_DIR until a terminal-scoped switch,
// and the directory that switch recorded afterwards ("" for the default).
func SharedDir() string {
	if TerminalScoped() {
		return os.Getenv(EnvSharedConfigDir)
	}
	return os.Getenv(paths.EnvClaudeConfigDir)
}

// Dir is a seat's own profile directory, $HOME/.claude-<alias>.
func Dir(alias string) string {
	return filepath.Join(paths.Home(), ".claude-"+alias)
}

// Label names a configuration directory for messages.
func Label(configDir string) string {
	if configDir == "" {
		return "the default " + paths.ClaudeDirIn("")
	}
	return configDir
}

// Check returns the seat's profile directory once it is ready to run a
// claude on: it exists, Claude Code initialised it (.claude.json), and cux
// setup ran there. A claude started on a profile reads its hooks and slash
// commands from that profile only; without cux's, the session would lose
// /switch and the automatic switching with nothing to say so.
func Check(a store.Account) (string, error) {
	if a.Alias == "" {
		return "", fmt.Errorf("slot %d (%s) has no alias, so it has no profile directory — "+
			"set one with `cux alias %d <name>`, then create ~/.claude-<name>", a.Slot, a.Email, a.Slot)
	}
	dir := Dir(a.Alias)
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("profile directory %s for slot %d (%s) does not exist — "+
			"create it with `CLAUDE_CONFIG_DIR=%s claude` once", dir, a.Slot, a.Email, dir)
	}
	if _, err := os.Stat(filepath.Join(dir, ".claude.json")); err != nil {
		return "", fmt.Errorf("%s has no .claude.json yet — run `CLAUDE_CONFIG_DIR=%s claude` once to set it up", dir, dir)
	}
	hooks, err := hookinstall.InstalledIn(dir)
	if err != nil {
		return "", fmt.Errorf("reading %s's cux hooks: %w", dir, err)
	}
	_, cmdErr := os.Stat(filepath.Join(dir, "commands", "switch.md"))
	if !hooks || cmdErr != nil {
		return "", fmt.Errorf("%s has no cux hooks or /switch, so a session moved there could not switch again — "+
			"run `CLAUDE_CONFIG_DIR=%s cux setup` once", dir, dir)
	}
	return dir, nil
}

// ConfigDirs returns every Claude Code configuration directory a login can
// be live in on this machine, as far as cux can tell: the default one,
// $HOME/.claude named explicitly, the shared directory a scoped terminal
// came from, this process's own, every directory a running cux wrapper
// launched claude on, and every initialised $HOME/.claude-* directory. A
// claude started without cux on a directory outside these is not seen. Two
// directories that store their login in one place count once.
func ConfigDirs() []string {
	cands := dirsInUse()
	matches, _ := filepath.Glob(filepath.Join(paths.Home(), ".claude-*"))
	sort.Strings(matches)
	for _, m := range matches {
		if fi, err := os.Stat(filepath.Join(m, ".claude.json")); err == nil && !fi.IsDir() {
			cands = append(cands, m)
		}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(cands))
	for i, d := range cands {
		if d == "" && i > 0 {
			continue
		}
		loc := creds.LiveLocation(d)
		if seen[loc] {
			continue
		}
		seen[loc] = true
		out = append(out, d)
	}
	return out
}

// dirsInUse are the configuration directories something runs on, as far as
// cux can tell, the default one ("") first: ConfigDirs without the profiles
// that are only found on disk.
func dirsInUse() []string {
	return append([]string{
		"",
		paths.ClaudeDirIn(""),
		os.Getenv(EnvSharedConfigDir),
		os.Getenv(paths.EnvClaudeConfigDir),
	}, registry.ConfigDirs()...)
}

// Holder is a configuration directory logged in as a seat.
type Holder struct {
	Dir  string
	Blob string
}

// Holders returns the directories logged in as slot with a login that can
// refresh. A login without a refresh token cannot rotate, so it cannot
// revoke anyone and is left out.
func Holders(state *store.State, slot int) ([]Holder, error) {
	var out []Holder
	for _, d := range ConfigDirs() {
		blob, ok, err := loginIn(state, slot, d)
		if err != nil {
			return nil, err
		}
		if ok && creds.HasRefreshToken(blob) {
			out = append(out, Holder{Dir: d, Blob: blob})
		}
	}
	return out, nil
}

// loginIn returns configDir's live login when that directory says it is
// logged in as slot.
func loginIn(state *store.State, slot int, configDir string) (string, bool, error) {
	_, id, err := claudecfg.ReadOAuthBlockIn(configDir)
	if err != nil || state.FindByIdentity(id.EmailAddress, id.OrganizationUUID) != slot {
		return "", false, nil
	}
	blob, err := creds.ReadLiveIn(configDir)
	switch {
	case err == nil:
		return blob, true, nil
	case errors.Is(err, creds.ErrNotFound), errors.Is(err, creds.ErrNoAccountToken):
		return "", false, nil
	default:
		return "", false, fmt.Errorf("reading the login in %s: %w", Label(configDir), err)
	}
}

// Copy is what a terminal switch does with a seat's stored login
// (PlanCopy).
type Copy int

const (
	// NoCopy moves the switch onto the profile's own login.
	NoCopy Copy = iota
	// CopyLogin copies the stored login into a profile that holds no login
	// of the seat. Without the copy there is nothing to switch to, so a
	// switch that cannot make it refuses.
	CopyLogin
	// RepairLogin copies the stored login over a login of the seat cux
	// revoked (repairsDeadLogin). It only replaces a dead login, so a
	// switch that cannot make the copy moves onto that login instead of
	// refusing, as it did before the repair existed.
	RepairLogin
)

// NeedsCopy reports whether PlanCopy copies anything into dir.
func NeedsCopy(state *store.State, target store.Account, dir string) (bool, error) {
	c, err := PlanCopy(state, target, dir)
	return c != NoCopy, err
}

// PlanCopy reports whether target's stored login has to be copied into
// dir, its profile, and refuses when that copy would give the login a
// second live holder, rewrite the login this terminal's sessions share, or
// replace another login dir holds. A profile already logged in as the seat
// needs no copy, unless its login is one cux revoked (RepairLogin). It
// writes nothing.
func PlanCopy(state *store.State, target store.Account, dir string) (Copy, error) {
	if own, ok, err := loginIn(state, target.Slot, dir); err != nil {
		return NoCopy, err
	} else if ok {
		// The profile's own claude keeps this login fresh; nothing to copy,
		// unless cux revoked it.
		if repairsDeadLogin(state, target, dir, own, time.Now()) {
			return RepairLogin, nil
		}
		return NoCopy, nil
	}
	if creds.LiveLocation(dir) == creds.LiveLocation(SharedDir()) {
		return NoCopy, fmt.Errorf(
			"%s is the directory every session of this terminal shares, and it is not logged in as slot %d (%s); "+
				"copying the seat's login there would move all of them — run `cux switch --all %s` for that, "+
				"or log in there with `CLAUDE_CONFIG_DIR=%s claude` and /login",
			dir, target.Slot, target.Email, target.Alias, dir)
	}
	stored, err := creds.ReadBackup(target.Slot, target.Email)
	if err != nil && !errors.Is(err, creds.ErrNotFound) {
		return NoCopy, err
	}
	switch live, err := creds.ReadLiveIn(dir); {
	case err == nil:
		// A login that can refresh is some claude's; replacing it would sign
		// that claude out and drop the token, whichever seat it belongs to.
		if creds.HasRefreshToken(live) && !creds.SameLogin(live, stored) {
			return NoCopy, fmt.Errorf(
				"%s is logged in as %s, not slot %d (%s); copying the seat's login there would sign that login out — "+
					"log out there first (`CLAUDE_CONFIG_DIR=%s claude`, then /logout)",
				dir, accountIn(dir), target.Slot, target.Email, dir)
		}
	case errors.Is(err, creds.ErrNotFound), errors.Is(err, creds.ErrNoAccountToken):
	default:
		return NoCopy, fmt.Errorf("reading the login in %s: %w", dir, err)
	}
	if stored != "" {
		// The identity file can lag the credentials (mid-switch, issue #46),
		// so look for the token itself too.
		if h, ok, err := HeldElsewhere(state, target.Slot, dir, stored, os.Stderr); err != nil {
			return NoCopy, err
		} else if ok {
			return NoCopy, fmt.Errorf(
				"slot %d (%s)'s stored login is live at %s; copying it into %s would leave one refresh token in two "+
					"places, and whichever refreshes first signs the other out — run `CLAUDE_CONFIG_DIR=%s claude` "+
					"and /login once instead",
				target.Slot, target.Email, Label(h.Dir), dir, dir)
		}
	}
	holders, err := Holders(state, target.Slot)
	if err != nil {
		return NoCopy, err
	}
	for _, h := range holders {
		if creds.LiveLocation(h.Dir) != creds.LiveLocation(dir) {
			return NoCopy, fmt.Errorf(
				"slot %d (%s) is logged in at %s and %s is not; copying cux's stored login into %s would leave "+
					"one refresh token in two places, and whichever refreshes first signs the other out — "+
					"run `CLAUDE_CONFIG_DIR=%s claude` and /login once instead",
				target.Slot, target.Email, Label(h.Dir), dir, dir, dir)
		}
	}
	return CopyLogin, nil
}

// CopySource reads what a copy of target's stored login into a profile
// takes: the stored login, which must carry an access token, and the
// oauthAccount block that names the seat in the profile. PlanCopy plans a
// repair only when this succeeds, and a terminal switch copies what it
// returns.
func CopySource(target store.Account) (string, json.RawMessage, error) {
	blob, err := creds.ReadBackup(target.Slot, target.Email)
	if err != nil {
		return "", nil, fmt.Errorf("target credentials missing: %w", err)
	}
	if _, err := creds.ExtractAccessToken(blob); err != nil {
		return "", nil, fmt.Errorf(
			"slot %d (%s) has no usable stored login — run `claude login` as %s, then `cux add` to recapture the slot",
			target.Slot, target.Email, target.Email)
	}
	oauth, err := store.ReadOAuthBlockBackup(target.Slot, target.Email)
	if err != nil {
		return "", nil, fmt.Errorf("target oauthAccount missing: %w", err)
	}
	return blob, oauth, nil
}

// repairsDeadLogin reports whether own, the login dir holds of target, is
// one cux itself revoked and the stored login can take its place. That is
// the login a refresh of the backup rotated away (creds.RecordRevoked)
// while dir still held it, because SyncRefreshed could not hand dir the new
// token: its claude can no longer refresh it, and only the backup holds the
// seat's working login. A login dir's claude made or refreshed on its own
// is never on that list, so it is left alone however long it sat idle.
//
// The repair only ever adds a copy where the switch would otherwise land on
// a dead login. Whenever it is not sure (the login has not expired yet, dir
// is this terminal's shared directory, the revocation record, the backup or
// its oauthAccount block cannot be read, the backup has no access token, own
// is another managed seat's stored login, or the backup's token or another
// login of the seat is live in another directory) it returns false, and the
// switch moves onto dir's own login as it did before the repair existed:
// dir's claude then asks for /login.
func repairsDeadLogin(state *store.State, target store.Account, dir, own string, now time.Time) bool {
	if expires := creds.ExpiresAt(own); expires == 0 || expires > now.UnixMilli() {
		return false
	}
	// The shared login is the shared swap's to repair, never a terminal
	// switch's.
	if creds.LiveLocation(dir) == creds.LiveLocation(SharedDir()) {
		return false
	}
	if revoked, err := creds.RevokedByRefresh(target.Slot, target.Email, own); err != nil || !revoked {
		return false
	}
	stored, _, err := CopySource(target)
	if err != nil || !creds.HasRefreshToken(stored) || creds.SameLogin(own, stored) ||
		creds.ExpiresAt(stored) <= now.UnixMilli() {
		return false
	}
	if foreign, err := anotherSeatsLogin(state, target, own); err != nil || foreign {
		return false
	}
	// One place per refresh token: the copy would give the backup's token,
	// or the seat, a second live holder.
	if _, held, err := HeldElsewhere(state, target.Slot, dir, stored, io.Discard); err != nil || held {
		return false
	}
	if _, elsewhere, err := LiveElsewhere(state, target.Slot, dir); err != nil || elsewhere {
		return false
	}
	return true
}

// anotherSeatsLogin reports whether own, the login a directory's identity
// file says is target's, is provably another managed seat's: that seat's
// stored login. The identity file can lag the credentials (mid-switch,
// issue #46); a directory in that state is the user's to sort out with
// /login, not cux's to overwrite.
func anotherSeatsLogin(state *store.State, target store.Account, own string) (bool, error) {
	// Every stored account, not the rotation order: a seat missing from the
	// sequence still owns its login.
	slots := make([]int, 0, len(state.Accounts))
	for slot := range state.Accounts {
		slots = append(slots, slot)
	}
	sort.Ints(slots)
	for _, slot := range slots {
		a := state.Accounts[slot]
		if slot == target.Slot || a.Slot == target.Slot {
			continue
		}
		b, err := creds.ReadBackup(a.Slot, a.Email)
		switch {
		case errors.Is(err, creds.ErrNotFound):
			continue
		case err != nil:
			return false, fmt.Errorf("reading slot %d (%s)'s stored login: %w", a.Slot, a.Email, err)
		}
		if creds.SameLogin(b, own) {
			return true, nil
		}
	}
	return false, nil
}

// LiveElsewhere returns a directory other than configDir that holds slot's
// login, or "" and false. A copy of slot's stored login into configDir
// would give that login a second holder.
func LiveElsewhere(state *store.State, slot int, configDir string) (string, bool, error) {
	holders, err := Holders(state, slot)
	if err != nil {
		return "", false, err
	}
	for _, h := range holders {
		if creds.LiveLocation(h.Dir) != creds.LiveLocation(configDir) {
			return h.Dir, true, nil
		}
	}
	return "", false, nil
}

// HeldElsewhere returns a directory other than configDir whose live login
// is stored's, the same refresh token; stored is slot's. That directory's
// claude runs on the token, so refreshing stored anywhere else would revoke
// it there, and only configDir's own login can be handed the new one. It
// checks by token, not by identity file: a directory logged in as the seat on
// its own, with another token, is not affected by a refresh of stored, and a
// directory whose identity file lags its credentials still is.
//
// A directory whose login cannot be read is an error when it may hold the
// token (mayHold). Any other is named on warn and passed over, so that one
// stray ~/.claude-* does not stop every switch and poll.
func HeldElsewhere(state *store.State, slot int, configDir, stored string, warn io.Writer) (Holder, bool, error) {
	if !creds.HasRefreshToken(stored) {
		return Holder{}, false, nil
	}
	here := creds.LiveLocation(configDir)
	for _, d := range ConfigDirs() {
		if creds.LiveLocation(d) == here {
			continue
		}
		blob, err := creds.ReadLiveIn(d)
		switch {
		case err == nil:
		case errors.Is(err, creds.ErrNotFound), errors.Is(err, creds.ErrNoAccountToken):
			continue
		case mayHold(state, slot, d):
			return Holder{}, false, fmt.Errorf("reading the login in %s: %w", Label(d), err)
		default:
			fmt.Fprintf(warn, "cux: cannot read the login in %s, passing over it: nothing cux knows of runs there "+
				"and it does not say it is slot %d (%v)\n", Label(d), slot, err)
			continue
		}
		if creds.SameLogin(blob, stored) {
			return Holder{Dir: d, Blob: blob}, true, nil
		}
	}
	return Holder{}, false, nil
}

// mayHold reports whether configDir, whose login cannot be read, may be
// where slot's stored token is live: it is in use (where an identity file can
// lag the credentials, so what it names proves nothing), it is the seat's
// profile, its identity file names the seat's email, or that file cannot be
// read either. What is left is a directory found only on disk that names
// another account or none.
func mayHold(state *store.State, slot int, configDir string) bool {
	a := state.Accounts[slot]
	cands := dirsInUse()
	if a.Alias != "" {
		cands = append(cands, Dir(a.Alias))
	}
	loc := creds.LiveLocation(configDir)
	for _, d := range cands {
		if creds.LiveLocation(d) == loc {
			return true
		}
	}
	_, id, err := claudecfg.ReadOAuthBlockIn(configDir)
	switch {
	case err == nil:
		return strings.EqualFold(id.EmailAddress, a.Email)
	case errors.Is(err, claudecfg.ErrNoConfig), errors.Is(err, claudecfg.ErrNoOAuthAccount):
		return false
	}
	return true
}

// NewerElsewhere returns a directory other than configDir logged in as slot
// whose access token outlives stored's. The seat's claude there has
// refreshed since cux last saw it, so stored's refresh token is most likely
// revoked: refreshing it from here can only fail.
func NewerElsewhere(state *store.State, slot int, configDir, stored string) (Holder, bool, error) {
	holders, err := Holders(state, slot)
	if err != nil {
		return Holder{}, false, err
	}
	here := creds.LiveLocation(configDir)
	for _, h := range holders {
		if creds.LiveLocation(h.Dir) != here && creds.ExpiresAt(h.Blob) > creds.ExpiresAt(stored) {
			return h, true, nil
		}
	}
	return Holder{}, false, nil
}

// accountIn names the account configDir's identity file says it is logged
// in as, for messages.
func accountIn(configDir string) string {
	if _, id, err := claudecfg.ReadOAuthBlockIn(configDir); err == nil && id.EmailAddress != "" {
		return id.EmailAddress
	}
	return "another account"
}

// Reconcile brings a seat's backup up to date with its own profile when the
// profile's claude refreshed the login since cux last saw it. Until then
// the backup holds a refresh token the server already revoked, and any
// later copy or poll from it would sign the profile out.
//
// It adopts the profile's login only when the profile is the seat's sole
// holder. A seat also live somewhere else was logged in there separately;
// the backup follows that one, and the profile's own claude keeps the
// profile's login.
//
// owned reports whether the profile is logged in as the seat with a login
// that can refresh, so a caller polling the seat need not read it again.
func Reconcile(state *store.State, a store.Account) (owned bool, err error) {
	if a.Alias == "" {
		return false, nil
	}
	dir := Dir(a.Alias)
	live, ok, err := loginIn(state, a.Slot, dir)
	if err != nil || !ok || !creds.HasRefreshToken(live) {
		return false, err
	}
	backup, err := creds.ReadBackup(a.Slot, a.Email)
	if err != nil {
		if errors.Is(err, creds.ErrNotFound) {
			return true, nil
		}
		return true, err
	}
	if creds.SameLogin(live, backup) || creds.ExpiresAt(live) <= creds.ExpiresAt(backup) {
		return true, nil
	}
	if _, elsewhere, err := LiveElsewhere(state, a.Slot, dir); err != nil || elsewhere {
		return true, err
	}
	merged, err := creds.WithAccountLogin(backup, live)
	if err != nil {
		return true, err
	}
	return true, creds.WriteBackup(a.Slot, a.Email, merged)
}

// SyncRefreshed hands a token cux just refreshed from the backup to the
// seat's own profile, when the profile still holds the token that refresh
// revoked. A profile holding another login of the seat is left alone: it
// was logged in on its own and its claude refreshes it. A profile this
// handover misses keeps the revoked token; the refresh recorded it
// (creds.RecordRevoked), and the next switch to the seat repairs the
// profile (repairsDeadLogin).
func SyncRefreshed(state *store.State, a store.Account, old, fresh string) error {
	if a.Alias == "" {
		return nil
	}
	dir := Dir(a.Alias)
	live, ok, err := loginIn(state, a.Slot, dir)
	if err != nil || !ok {
		return err
	}
	if creds.SameLogin(live, fresh) || !creds.SameLogin(live, old) {
		return nil
	}
	_, err = creds.CopyAccountLoginIn(dir, fresh)
	return err
}
