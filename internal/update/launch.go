// Package update replaces the running version of Video Plus without touching the
// installed program, which the server usually has no right to change.
//
// A new program is downloaded into the data folder. The installed program then
// starts it and waits for it, so the service, the menu bar app and the container
// keep working as they did. One step back is kept: the program that ran before,
// and a backup of the data made just before the update. A new version that does
// not start is undone on its own.
package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/asticore/videoplus/internal/backup"
	"github.com/asticore/videoplus/internal/config"
)

const (
	childEnv = "VIDEOPLUS_UPDATED" // set for the program that an update started
	restart  = 75                  // its exit code to ask for another version
	attempts = 3                   // starts a new version gets to come up

	folder   = "updates"
	current  = "current"
	previous = "previous"
	next     = "next"

	applying  = "apply"
	reverting = "rollback"
)

// State is what is remembered between starts, in updates/state.json.
type State struct {
	Current  string   `json:"current"`  // "" for the installed program
	Previous string   `json:"previous"` // what rolling back returns to, "" for the installed program
	Next     string   `json:"next"`     // downloaded, waiting for the restart
	Pending  string   `json:"pending"`  // what to do at the restart
	Trying   int      `json:"trying"`   // starts of a new version that has not come up yet
	Backup   string   `json:"backup"`   // made before the update, "" when there is no way back
	Schema   []string `json:"schema"`   // the database migrations before the update
	Problem  string   `json:"problem"`  // why the last update was undone
}

func root(data string) string { return filepath.Join(data, folder) }

func program() string {
	if runtime.GOOS == "windows" {
		return "videoplus.exe"
	}
	return "videoplus"
}

// The path stays the same from version to version, so that a firewall rule for
// it keeps working.
func path(data string) string { return filepath.Join(root(data), current, program()) }

// Load reads the state. A missing or damaged file is an empty one.
func Load(data string) State {
	var s State
	raw, err := os.ReadFile(filepath.Join(root(data), "state.json"))
	if err != nil || json.Unmarshal(raw, &s) != nil {
		return State{}
	}
	return s
}

func save(data string, s State) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(root(data), 0o700); err != nil {
		return err
	}
	file := filepath.Join(root(data), "state.json")
	if err := os.WriteFile(file+".tmp", raw, 0o600); err != nil {
		return err
	}
	return os.Rename(file+".tmp", file)
}

// Ready asks for the downloaded version at the next restart. backupPath and
// schema are what rolling back needs.
func Ready(data, version, running, backupPath string, schema []string) error {
	s := Load(data)
	if s.Backup != "" && s.Backup != backupPath {
		_ = os.Remove(s.Backup) // only one step back is kept
	}
	s.Next, s.Pending, s.Backup, s.Schema, s.Problem = version, applying, backupPath, schema, ""
	// The installed program is "".
	if s.Current != running {
		s.Current = ""
	}
	return save(data, s)
}

// CanRollBack says whether the running version can go back one step.
func (s State) CanRollBack(running string) bool { return s.Backup != "" && s.Current == running }

// RollBack asks for the version before at the next restart. The caller restores
// the backup when the database needs it.
func RollBack(data, running string) error {
	s := Load(data)
	if !s.CanRollBack(running) {
		return errors.New("there is no earlier version to go back to")
	}
	s.Pending, s.Problem = reverting, ""
	return save(data, s)
}

// Started records that this version came up.
func Started(data, version string) error {
	s := Load(data)
	if s.Current != version || s.Trying == 0 {
		return nil
	}
	s.Trying = 0
	return save(data, s)
}

// forward switches to the downloaded version.
func forward(data string, s *State) error {
	at := func(name string) string { return filepath.Join(root(data), name) }
	s.Pending = ""
	if _, err := os.Stat(filepath.Join(at(next), program())); err != nil {
		s.Problem = "The downloaded update was not found."
		return nil
	}
	if err := os.RemoveAll(at(previous)); err != nil {
		return err
	}
	s.Previous = s.Current
	if s.Current != "" {
		if err := os.Rename(at(current), at(previous)); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(at(current)); err != nil {
		return err
	}
	if err := os.Rename(at(next), at(current)); err != nil {
		return err
	}
	s.Current, s.Next, s.Trying = s.Next, "", 1
	return nil
}

// back returns to the version before the last update.
func back(data string, s *State) error {
	at := func(name string) string { return filepath.Join(root(data), name) }
	if err := os.RemoveAll(at(current)); err != nil {
		return err
	}
	if s.Previous != "" {
		if err := os.Rename(at(previous), at(current)); err != nil {
			return err
		}
	}
	s.Current, s.Previous, s.Pending, s.Trying, s.Backup, s.Schema = s.Previous, "", "", 0, "", nil
	return nil
}

// failed undoes an update whose program does not start. The new version may have
// changed the database, so the backup goes back too.
func failed(ctx context.Context, data, installed string, s *State) error {
	bad := s.Current
	var restored error
	if s.Backup != "" {
		restored = backup.Stage(ctx, s.Backup, data, func(string) error { return nil })
	}
	if err := back(data, s); err != nil {
		return err
	}
	to := s.Current
	if to == "" {
		to = installed
	}
	s.Problem = fmt.Sprintf("Version %s did not start, so Video Plus went back to %s.", bad, to)
	if restored != nil {
		s.Problem += fmt.Sprintf(" The backup from before the update could not be restored: %v.", restored)
	}
	return nil
}

// choose does what is waiting and returns the program to start, or "" for the
// installed one.
func choose(ctx context.Context, data, installed string) (string, error) {
	if _, err := os.Stat(root(data)); err != nil {
		return "", nil // never updated
	}
	s := Load(data)
	var err error
	switch s.Pending {
	case applying:
		err = forward(data, &s)
	case reverting:
		err = back(data, &s)
	default:
		if s.Trying > attempts {
			err = failed(ctx, data, installed, &s)
		}
	}
	if err != nil {
		return "", err
	}
	use := ""
	if s.Current != "" {
		// An installer may have brought a version at least as new.
		if _, err := os.Stat(path(data)); err == nil && Newer(s.Current, installed) {
			use = path(data)
		} else {
			if err := errors.Join(os.RemoveAll(filepath.Join(root(data), current)), os.RemoveAll(filepath.Join(root(data), previous))); err != nil {
				return "", err
			}
			s.Current, s.Previous, s.Trying, s.Backup, s.Schema = "", "", 0, "", nil
		}
	}
	return use, save(data, s)
}

// Launch runs Video Plus: this program, or the update in the data folder. run
// is this program's own server, and wants says that it returned because another
// version is waiting.
func Launch(ctx context.Context, installed string, args []string, run func(context.Context, []string) error, wants func(error) bool) error {
	if os.Getenv(childEnv) != "" {
		// The starting program closes this pipe to stop us.
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			cancel()
		}()
		err := run(ctx, args)
		if wants(err) {
			os.Exit(restart)
		}
		return err
	}
	for {
		use := ""
		cfg, err := config.Parse(args)
		if err == nil && Released(installed) {
			if use, err = choose(ctx, cfg.DataDir, installed); err != nil {
				fmt.Fprintln(os.Stderr, "Video Plus could not switch versions, so it runs the installed one:", err)
				use = ""
			}
		}
		if use == "" {
			err := run(ctx, args)
			switch {
			case !wants(err):
				return err
			case ctx.Err() != nil:
				return nil // stopped on the way to the new version
			}
			continue
		}
		err = start(ctx, use, args)
		var exit *exec.ExitError
		switch {
		case ctx.Err() != nil:
			return nil
		case errors.As(err, &exit) && exit.ExitCode() == restart:
			continue
		case err == nil:
			return nil
		}
		s := Load(cfg.DataDir)
		if s.Trying == 0 {
			return fmt.Errorf("version %s stopped: %w", s.Current, err)
		}
		if err := failed(ctx, cfg.DataDir, installed, &s); err != nil {
			return err
		}
		if err := save(cfg.DataDir, s); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, s.Problem)
	}
}

// start runs an update and waits for it. It counts the start of a new version.
func start(ctx context.Context, use string, args []string) error {
	data := filepath.Dir(filepath.Dir(filepath.Dir(use)))
	if s := Load(data); s.Trying > 0 {
		s.Trying++
		if err := save(data, s); err != nil {
			return err
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, use, args...)
	cmd.Env = append(os.Environ(), childEnv+"=1", config.HomeEnv+"="+filepath.Dir(exe))
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	cmd.Cancel = in.Close
	cmd.WaitDelay = 30 * time.Second // then it is killed
	return cmd.Run()
}
