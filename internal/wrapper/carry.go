package wrapper

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/inulute/cux/internal/atomicfile"
)

// carryTranscripts copies each named session's transcript, and its sidecar
// directory when there is one, from one Claude Code configuration directory
// to another under the same project subdirectory. A terminal-scoped swap
// relaunches claude on the seat's own profile, and Claude Code can only
// --resume a conversation from the projects/ of the directory it runs on.
//
// The transcript is found by session id across projects/ rather than by
// re-encoding the working directory, so a difference between cux's encoding
// and Claude Code's cannot lose it. No copy drops anything a destination
// holds; see carryCopy.
func carryTranscripts(fromDir, toDir string, w io.Writer, ids ...string) {
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		matches, _ := filepath.Glob(filepath.Join(fromDir, "projects", "*", id+".jsonl"))
		for _, src := range matches {
			srcProject := filepath.Dir(src)
			dstProject := filepath.Join(toDir, "projects", filepath.Base(srcProject))
			dst := filepath.Join(dstProject, id+".jsonl")
			switch err := carryCopy(src, dst); {
			case errors.Is(err, errDiverged):
				warnDiverged(w, src, dst)
			case err != nil:
				fmt.Fprintf(w, "cux: could not carry transcript %s to %s: %v\n", id, toDir, err)
				continue
			}
			side := filepath.Join(srcProject, id)
			if fi, err := os.Stat(side); err != nil || !fi.IsDir() {
				continue
			}
			_ = filepath.Walk(side, func(path string, info os.FileInfo, err error) error {
				if err != nil || info.IsDir() {
					return nil
				}
				rel, relErr := filepath.Rel(srcProject, path)
				if relErr != nil {
					return nil
				}
				dst := filepath.Join(dstProject, rel)
				switch err := carryCopy(path, dst); {
				case errors.Is(err, errDiverged):
					warnDiverged(w, path, dst)
				case err != nil:
					fmt.Fprintf(w, "cux: could not carry %s: %v\n", rel, err)
				}
				return nil
			})
		}
	}
}

// errDiverged reports that the source and the destination each hold
// something the other does not.
var errDiverged = errors.New("the two copies have diverged")

func warnDiverged(w io.Writer, src, dst string) {
	fmt.Fprintf(w, "cux: %s and %s have diverged; both are left as they are, "+
		"and the session on the second does not have what only the first holds\n", src, dst)
}

// carryCopy copies src to dst when dst does not exist or is the beginning of
// src, and does nothing when src is the beginning of dst. Transcripts are
// append-only, so that is how an older and a newer copy of one conversation
// relate. Anything else returns errDiverged and writes nothing. Size and
// modification time cannot decide this: the same session continued in two
// directories yields a copy that is newer, or longer, and still lacks the
// other's turns.
//
// Sidecar files follow the same rule. Those that are not append-only can
// differ without either being a beginning of the other, and cux cannot tell
// which to keep, so the destination's stays.
func carryCopy(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	f, err := os.Open(dst)
	switch {
	case err == nil:
		extends, err := isBeginningOf(f, b)
		// Closed before the write: Windows cannot replace an open file.
		f.Close()
		if err != nil || !extends {
			return err
		}
	case !os.IsNotExist(err):
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(dst, b, 0o600)
}

// isBeginningOf reads dst a chunk at a time against src. It reports true when
// src holds all of dst and more, false with no error when dst holds all of
// src, and errDiverged otherwise.
func isBeginningOf(dst io.Reader, src []byte) (bool, error) {
	buf := make([]byte, 64*1024)
	for {
		n, err := io.ReadFull(dst, buf)
		common := min(n, len(src))
		if !bytes.Equal(buf[:common], src[:common]) {
			return false, errDiverged
		}
		if n > len(src) {
			return false, nil
		}
		src = src[n:]
		switch {
		case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
			return len(src) > 0, nil
		case err != nil:
			return false, err
		}
	}
}
