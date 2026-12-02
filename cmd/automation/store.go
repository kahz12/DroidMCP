package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kahz12/droidmcp/internal/logger"
)

// task is a scheduled script. NextRun is saved with the task, and openStore
// moves a past one forward along the same prev + k*every grid, so an interval
// task keeps its grid across restarts; sched is rebuilt from
// Cron/IntervalSeconds.
type task struct {
	ID              string            `json:"id"`
	Name            string            `json:"name,omitempty"`
	Script          string            `json:"script"`
	Cron            string            `json:"cron,omitempty"`
	IntervalSeconds int               `json:"interval_seconds,omitempty"`
	Cwd             string            `json:"cwd,omitempty"`
	EnvExtra        map[string]string `json:"env_extra,omitempty"`
	TimeoutSeconds  int               `json:"timeout_seconds"`
	CreatedAt       time.Time         `json:"created_at"`
	NextRun         time.Time         `json:"next_run"`

	sched schedule
}

// runRecord is one execution of a task, as kept in its history.
type runRecord struct {
	Trigger    string    `json:"trigger"` // "schedule" or "manual"
	StartedAt  time.Time `json:"started_at"`
	DurationMs int64     `json:"duration_ms"`
	ExitCode   int       `json:"exit_code"`
	TimedOut   bool      `json:"timed_out,omitempty"`
	Cancelled  bool      `json:"cancelled,omitempty"`
	Error      string    `json:"error,omitempty"`
	Stdout     string    `json:"stdout"`
	Stderr     string    `json:"stderr"`
	Truncated  bool      `json:"truncated,omitempty"`
}

func (r runRecord) ok() bool {
	return r.ExitCode == 0 && !r.TimedOut && !r.Cancelled && r.Error == ""
}

// storeVersion is the layout saveLocked writes: tasks only, each task's
// history in a file of its own. A version 1 file holds every task's history
// inline as well; openStore moves it into the history files.
const storeVersion = 2

// storeFile is the on-disk layout of the tasks file. History is only read, from
// a version 1 file.
type storeFile struct {
	Version int                    `json:"version"`
	Tasks   []*task                `json:"tasks"`
	History map[string][]runRecord `json:"history,omitempty"`
}

// store keeps the tasks in one JSON file and each task's run history in a file
// of its own under histDir, every file rewritten atomically. The tasks file
// changes only when a task is added or removed; a finished run rewrites only
// its own task's history. That file is bounded (historyPerTask runs, each
// stream trimmed to storedOutputBytes), so what a run writes does not grow
// with the number of tasks.
type store struct {
	path    string
	histDir string
	mu      sync.Mutex
	tasks   map[string]*task
	history map[string][]runRecord // oldest first
}

var errTaskNotFound = errors.New("task not found")

// taskIDRe bounds task ids to what can safely name a history file. Ids
// newTaskID makes always match; one read from an edited store that does not
// is refused.
var taskIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// historyDirFor names the directory that holds the history files of the store
// at path: "tasks.json" keeps them in "tasks-history".
func historyDirFor(path string) string {
	return strings.TrimSuffix(path, filepath.Ext(path)) + "-history"
}

func (s *store) historyPath(id string) string {
	return filepath.Join(s.histDir, id+".json")
}

// storePath is where tasks live: DROIDMCP_AUTOMATION_DB if set, otherwise
// ~/.droidmcp/automation-tasks.json.
func storePath() string {
	if p := strings.TrimSpace(os.Getenv(storeEnv)); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = os.TempDir()
	}
	return filepath.Join(home, ".droidmcp", "automation-tasks.json")
}

// openStore loads path. A missing file is an empty store; an unreadable or
// corrupt one is an error, because carrying on would overwrite the operator's
// tasks with an empty list on the next save. Runs missed while the server was
// down are skipped, as cron does: NextRun moves to the next time after now.
func openStore(path string, loc *time.Location, now time.Time) (*store, error) {
	s := &store{path: path, histDir: historyDirFor(path), tasks: map[string]*task{}, history: map[string][]runRecord{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read task store: %w", err)
	}
	var file storeFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("task store %s is corrupt (move it aside to start empty): %w", path, err)
	}
	for _, t := range file.Tasks {
		if t == nil || t.ID == "" {
			continue
		}
		if !taskIDRe.MatchString(t.ID) {
			return nil, fmt.Errorf("task id %q in %s is not a valid id", t.ID, path)
		}
		sched, err := parseSchedule(t.Cron, time.Duration(t.IntervalSeconds)*time.Second, loc)
		if err != nil {
			return nil, fmt.Errorf("task %s in %s: %w", t.ID, path, err)
		}
		t.sched = sched
		if !t.NextRun.After(now) {
			t.NextRun = sched.next(now, t.NextRun)
		}
		s.tasks[t.ID] = t
	}
	for id := range s.tasks {
		runs, err := readHistory(s.historyPath(id))
		if err != nil {
			// History is a record of past runs, not configuration: losing an
			// unreadable one must not keep the tasks from running.
			logger.Warn("task history is unreadable; starting it empty", "task", id, "error", err.Error())
			continue
		}
		if runs != nil {
			s.history[id] = runs
		}
	}
	if file.Version < storeVersion {
		if err := s.migrate(file.History); err != nil {
			return nil, fmt.Errorf("upgrade task store %s: %w", path, err)
		}
	}
	return s, nil
}

// migrate moves the history a version 1 file holds inline into the history
// files, then rewrites the tasks file without it. A history file already
// present wins: it can only be newer.
func (s *store) migrate(inline map[string][]runRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, runs := range inline {
		if _, ok := s.tasks[id]; !ok {
			continue
		}
		if _, have := s.history[id]; have {
			continue
		}
		s.history[id] = runs
		if err := s.saveHistoryLocked(id); err != nil {
			return err
		}
	}
	return s.saveLocked()
}

// readHistory loads one task's history file; a missing file is no history.
func readHistory(path string) ([]runRecord, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var runs []runRecord
	if err := json.Unmarshal(data, &runs); err != nil {
		return nil, err
	}
	return runs, nil
}

// saveLocked writes the tasks file. Callers hold s.mu.
func (s *store) saveLocked() error {
	data, err := json.MarshalIndent(storeFile{Version: storeVersion, Tasks: s.sortedLocked()}, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(s.path, ".automation-tasks-*.json", data)
}

// saveHistoryLocked writes one task's history file. Callers hold s.mu.
func (s *store) saveHistoryLocked(id string) error {
	data, err := json.MarshalIndent(s.history[id], "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(s.historyPath(id), ".history-*.json", data)
}

// writeAtomic replaces path with data: a temp file (named by pattern) in the
// same directory, fsynced and renamed over the old one, so a crash leaves
// either the old file or the new one. The directory is created private.
func writeAtomic(path, pattern string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

func (s *store) sortedLocked() []*task {
	out := make([]*task, 0, len(s.tasks))
	for _, t := range s.tasks {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// copyTask returns a copy that shares nothing mutable with the stored task.
func copyTask(t *task) task {
	out := *t
	if t.EnvExtra != nil {
		out.EnvExtra = make(map[string]string, len(t.EnvExtra))
		for k, v := range t.EnvExtra {
			out.EnvExtra[k] = v
		}
	}
	return out
}

// add stores t, refusing duplicates and more than maxTasks tasks.
func (s *store) add(t task) error {
	if !taskIDRe.MatchString(t.ID) {
		return fmt.Errorf("task id %q is not a valid id", t.ID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.tasks) >= maxTasks {
		return fmt.Errorf("task limit reached (%d); delete a task first", maxTasks)
	}
	if _, dup := s.tasks[t.ID]; dup {
		return fmt.Errorf("task id %s already exists", t.ID)
	}
	s.tasks[t.ID] = &t
	if err := s.saveLocked(); err != nil {
		delete(s.tasks, t.ID)
		return fmt.Errorf("save task store: %w", err)
	}
	return nil
}

// remove deletes a task and its history.
func (s *store) remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return errTaskNotFound
	}
	runs, hadRuns := s.history[id]
	delete(s.tasks, id)
	delete(s.history, id)
	if err := s.saveLocked(); err != nil {
		s.tasks[id] = t
		if hadRuns {
			s.history[id] = runs
		}
		return fmt.Errorf("save task store: %w", err)
	}
	// The task is gone either way; a history file left behind is only
	// unused disk.
	if err := os.Remove(s.historyPath(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		logger.Warn("could not delete task history", "task", id, "error", err.Error())
	}
	return nil
}

func (s *store) get(id string) (task, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[id]
	if !ok {
		return task{}, false
	}
	return copyTask(t), true
}

func (s *store) list() []task {
	s.mu.Lock()
	defer s.mu.Unlock()
	sorted := s.sortedLocked()
	out := make([]task, len(sorted))
	for i, t := range sorted {
		out[i] = copyTask(t)
	}
	return out
}

func (s *store) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.tasks)
}

// takeDue returns the tasks due at now and moves each one's NextRun to its
// following fire time, so a slow run cannot make the scheduler fire it twice.
// The new NextRun is not written to disk: after a restart openStore derives
// the same fire time from the saved one, so saving here would only rewrite
// the tasks file on every tick.
func (s *store) takeDue(now time.Time) []task {
	s.mu.Lock()
	defer s.mu.Unlock()
	var due []task
	for _, t := range s.sortedLocked() {
		if t.NextRun.IsZero() || t.NextRun.After(now) {
			continue
		}
		due = append(due, copyTask(t))
		t.NextRun = t.sched.next(now, t.NextRun)
	}
	return due
}

// earliestNext returns the soonest NextRun among all tasks.
func (s *store) earliestNext() (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var next time.Time
	for _, t := range s.tasks {
		if !t.NextRun.IsZero() && (next.IsZero() || t.NextRun.Before(next)) {
			next = t.NextRun
		}
	}
	return next, !next.IsZero()
}

// appendRun records a finished run. Output is trimmed to its last
// storedOutputBytes per stream (errors tend to be at the end) and only the
// newest historyPerTask runs are kept. A run of a task deleted meanwhile is
// dropped.
func (s *store) appendRun(id string, rec runRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.tasks[id]; !ok {
		return nil
	}
	var cut bool
	rec.Stdout, cut = tail(rec.Stdout, storedOutputBytes)
	rec.Truncated = rec.Truncated || cut
	rec.Stderr, cut = tail(rec.Stderr, storedOutputBytes)
	rec.Truncated = rec.Truncated || cut
	runs := append(s.history[id], rec)
	if len(runs) > historyPerTask {
		runs = append([]runRecord(nil), runs[len(runs)-historyPerTask:]...)
	}
	s.history[id] = runs
	return s.saveHistoryLocked(id)
}

// runs returns up to limit runs of a task, newest first.
func (s *store) runs(id string, limit int) ([]runRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.tasks[id]; !ok {
		return nil, errTaskNotFound
	}
	stored := s.history[id]
	out := make([]runRecord, 0, min(limit, len(stored)))
	for i := len(stored) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, stored[i])
	}
	return out, nil
}

// tail returns the last n bytes of s, starting at a rune boundary, and whether
// anything was cut.
func tail(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}
	i := len(s) - n
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return s[i:], true
}
