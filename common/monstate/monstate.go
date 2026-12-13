// Package monstate reads and writes the files in which the pmon monitor
// records the state of its command: state.json, replaced atomically on every
// change, and exits.jsonl, one line per run end. The files live in the
// command's data directory. Their format is private to cmdman and pmon and
// may change between versions.
package monstate

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/ngicks/cmdman/common/model"
)

const (
	StateFileName = "state.json"
	ExitsFileName = "exits.jsonl"
)

// Version is the format version WriteState records and ReadState accepts.
const Version = 1

// TimestampLayout is the layout [NewExit] writes [Exit.Timestamp] in.
// Nanoseconds keep two run ends within one second apart, which a
// strictly-later cut needs. The fraction keeps its trailing zeros, unlike
// time.RFC3339Nano, so timestamps of one layout sort as strings.
// [ReadExits] parses any RFC 3339 timestamp.
const TimestampLayout = "2006-01-02T15:04:05.000000000Z07:00"

// ErrUnsupportedVersion reports a state.json written in another format
// version.
var ErrUnsupportedVersion = errors.New("monstate: unsupported state file version")

// State is the content of state.json.
type State struct {
	Version  int                `json:"version"`
	State    model.EventType    `json:"state"`
	ExitCode *int               `json:"exit_code"`
	Detail   model.CommandState `json:"detail"`
}

// Exit is one line of exits.jsonl.
type Exit struct {
	Timestamp string `json:"timestamp"`
	ExitCode  int    `json:"exit_code"`
}

// NewExit returns the Exit of a run that ended at t with exitCode.
func NewExit(t time.Time, exitCode int) Exit {
	return Exit{Timestamp: t.UTC().Format(TimestampLayout), ExitCode: exitCode}
}

// ReadState reads state.json in commandDir. A missing file yields an error
// that satisfies errors.Is(err, fs.ErrNotExist).
func ReadState(commandDir string) (State, error) {
	b, err := os.ReadFile(filepath.Join(commandDir, StateFileName))
	if err != nil {
		return State{}, fmt.Errorf("monstate: read state: %w", err)
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		return State{}, fmt.Errorf("monstate: decode state: %w", err)
	}
	if s.Version != Version {
		return State{}, fmt.Errorf("%w: %d", ErrUnsupportedVersion, s.Version)
	}
	return s, nil
}

// WriteState replaces state.json in commandDir with s, stamped with
// [Version]. A reader sees either the old or the new file, never a partial
// one: the content goes to a temporary file in the same directory, which is
// synced and then renamed over state.json.
func WriteState(commandDir string, s State) (err error) {
	s.Version = Version
	b, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("monstate: encode state: %w", err)
	}
	f, err := os.CreateTemp(commandDir, "."+StateFileName+".*.tmp")
	if err != nil {
		return fmt.Errorf("monstate: write state: %w", err)
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	if _, err := f.Write(b); err != nil {
		return fmt.Errorf("monstate: write state: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("monstate: sync state: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("monstate: close state: %w", err)
	}
	if err := os.Rename(f.Name(), filepath.Join(commandDir, StateFileName)); err != nil {
		return fmt.Errorf("monstate: replace state: %w", err)
	}
	return nil
}

// AppendExit appends e as one line to exits.jsonl in commandDir, creating
// the file when it is missing.
func AppendExit(commandDir string, e Exit) error {
	line, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("monstate: encode exit: %w", err)
	}
	f, err := os.OpenFile(
		filepath.Join(commandDir, ExitsFileName),
		os.O_RDWR|os.O_CREATE|os.O_APPEND,
		0o600,
	)
	if err != nil {
		return fmt.Errorf("monstate: open exits: %w", err)
	}
	defer f.Close()

	// A crash during an earlier append can leave a torn last line. Starting
	// a new line keeps this exit from being glued onto it and lost.
	torn, err := endsTorn(f)
	if err != nil {
		return fmt.Errorf("monstate: append exit: %w", err)
	}
	buf := make([]byte, 0, len(line)+2)
	if torn {
		buf = append(buf, '\n')
	}
	buf = append(buf, line...)
	buf = append(buf, '\n')
	// One write per line: O_APPEND then places the whole line at the end.
	if _, err := f.Write(buf); err != nil {
		return fmt.Errorf("monstate: append exit: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("monstate: close exits: %w", err)
	}
	return nil
}

// ReadExits returns the lines of exits.jsonl in commandDir whose timestamp
// is strictly later than after, in file order. A zero after returns every
// line, and a missing file returns none.
//
// Lines that do not decode are skipped: a torn last line is a crash during
// its append, and failing on it would fail every later read of the file.
func ReadExits(commandDir string, after time.Time) ([]Exit, error) {
	f, err := os.Open(filepath.Join(commandDir, ExitsFileName))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("monstate: open exits: %w", err)
	}
	defer f.Close()

	var exits []Exit
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var e Exit
		if err := json.Unmarshal(line, &e); err != nil {
			continue
		}
		ts, err := time.Parse(time.RFC3339Nano, e.Timestamp)
		if err != nil {
			continue
		}
		if !after.IsZero() && !ts.After(after) {
			continue
		}
		exits = append(exits, e)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("monstate: read exits: %w", err)
	}
	return exits, nil
}

func endsTorn(f *os.File) (bool, error) {
	info, err := f.Stat()
	if err != nil {
		return false, err
	}
	if info.Size() == 0 {
		return false, nil
	}
	var last [1]byte
	if _, err := f.ReadAt(last[:], info.Size()-1); err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	return last[0] != '\n', nil
}
