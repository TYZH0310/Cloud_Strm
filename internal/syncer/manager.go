package syncer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"cloudstrm/internal/store"
)

const maxHistory = 100

var (
	ErrAlreadyRunning = errors.New("该任务正在运行")
	ErrTaskBusy       = errors.New("任务正在运行，暂时不能修改或删除")
	ErrNotRunning     = errors.New("该任务当前没有正在运行的任务")
	ErrShuttingDown   = errors.New("服务正在关闭")
)

type taskState struct {
	history []Run
	running bool
	runID   string
	cancel  context.CancelFunc
}

// Manager owns run history, one-at-a-time execution per task, and the
// cancellation context shared with graceful shutdown.
type Manager struct {
	store   *store.Store
	remote  Remote
	dataDir string
	now     func() time.Time

	mu      sync.Mutex
	states  map[string]*taskState
	baseCtx context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

func NewManager(st *store.Store, remote Remote, dataDir string, now func() time.Time) *Manager {
	if now == nil {
		now = time.Now
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{store: st, remote: remote, dataDir: dataDir, now: now, states: make(map[string]*taskState), baseCtx: ctx, cancel: cancel}
	return m
}

// stateLocked loads run history on first use. A corrupt history file is moved
// aside instead of blocking a generation run.
func (m *Manager) stateLocked(taskID string) *taskState {
	if st, ok := m.states[taskID]; ok {
		return st
	}
	st := &taskState{history: []Run{}}
	path := runsPath(m.dataDir, taskID)
	raw, err := os.ReadFile(path)
	if err == nil {
		var hist []Run
		if json.Unmarshal(raw, &hist) == nil {
			now := m.now().UTC()
			changed := false
			for i := range hist {
				if hist[i].Status == "running" {
					hist[i].Status = "failed"
					hist[i].Error = "服务重启，运行被中断"
					fin := now
					hist[i].FinishedAt = &fin
					hist[i].Logs = append(hist[i].Logs, LogLine{Time: now, Level: "error", Message: "服务重启导致本次运行中断；未清理任何文件"})
					changed = true
				}
			}
			st.history = hist
			if len(st.history) > maxHistory {
				st.history = append([]Run(nil), st.history[len(st.history)-maxHistory:]...)
			}
			if changed {
				_ = m.saveHistoryLocked(taskID, st.history)
			}
		} else {
			_ = os.Rename(path, fmt.Sprintf("%s.corrupt-%d", path, m.now().Unix()))
		}
	}
	m.states[taskID] = st
	return st
}

func (m *Manager) saveHistoryLocked(taskID string, history []Run) error {
	path := runsPath(m.dataDir, taskID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(history, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteFileAtomic(path, append(raw, '\n'), 0o600)
}

func trimHistory(history []Run) []Run {
	if len(history) > maxHistory {
		return append([]Run(nil), history[len(history)-maxHistory:]...)
	}
	return history
}

// Trigger starts a generation run in the background. Only one run per task can
// be active; another trigger returns ErrAlreadyRunning.
func (m *Manager) Trigger(taskID, trigger string) (Run, error) {
	if trigger != "schedule" {
		trigger = "manual"
	}
	task, ok := m.store.GetTask(taskID)
	if !ok {
		return Run{}, store.ErrNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.baseCtx.Err() != nil {
		return Run{}, ErrShuttingDown
	}
	st := m.stateLocked(taskID)
	if st.running {
		return Run{}, ErrAlreadyRunning
	}
	now := m.now().UTC()
	run := Run{
		ID:        fmt.Sprintf("r%d-%s", now.UnixMilli(), store.RandomToken(4)),
		TaskID:    taskID,
		TaskName:  task.Name,
		Trigger:   trigger,
		Status:    "running",
		StartedAt: now,
		Logs:      []LogLine{},
	}
	st.history = trimHistory(append(st.history, run))
	if err := m.saveHistoryLocked(taskID, st.history); err != nil {
		st.history = st.history[:len(st.history)-1]
		return Run{}, fmt.Errorf("保存运行记录失败: %w", err)
	}
	ctx, cancel := context.WithCancel(m.baseCtx)
	st.running, st.runID, st.cancel = true, run.ID, cancel
	m.wg.Add(1)
	go m.execute(ctx, task, run)
	return run.Summary(), nil
}

func (m *Manager) execute(ctx context.Context, task store.Task, run Run) {
	defer m.wg.Done()
	var report SyncReport
	panicked := false
	func() {
		defer func() {
			if r := recover(); r != nil {
				panicked = true
				now := m.now().UTC()
				report = SyncReport{Fatal: errors.New("同步引擎内部错误，已停止本次运行；未执行清理"), Counts: Counts{}}
				report.Logs = append(report.Logs, LogLine{Time: now, Level: "error", Message: report.Fatal.Error()})
			}
		}()
		report = RunTask(ctx, m.remote, task, m.dataDir, m.now)
	}()
	finished := m.now().UTC()
	final := run
	final.FinishedAt = &finished
	final.Counts = report.Counts
	final.Logs = report.Logs
	final.LogsTruncated = report.LogsTruncated
	if final.Logs == nil {
		final.Logs = []LogLine{}
	}
	switch {
	case ctx.Err() != nil:
		final.Status = "canceled"
		final.Error = "运行已取消"
	case report.Fatal != nil:
		final.Status = "failed"
		final.Error = report.Fatal.Error()
	case panicked:
		final.Status = "failed"
	case report.Counts.Errors > 0:
		final.Status = "partial"
		final.Error = fmt.Sprintf("运行完成，但有 %d 个错误；详情见运行日志", report.Counts.Errors)
	default:
		final.Status = "success"
	}

	m.mu.Lock()
	st := m.states[task.ID]
	if st != nil {
		if st.runID == run.ID {
			cancel := st.cancel
			st.running, st.runID, st.cancel = false, "", nil
			if cancel != nil {
				defer cancel()
			}
		}
		for i := range st.history {
			if st.history[i].ID == run.ID {
				st.history[i] = final
				break
			}
		}
		_ = m.saveHistoryLocked(task.ID, st.history)
	}
	m.mu.Unlock()
}

// Cancel asks the active run for taskID to stop. It returns ErrNotRunning when
// there is no active run.
func (m *Manager) Cancel(taskID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.states[taskID]
	if st == nil || !st.running || st.cancel == nil {
		return ErrNotRunning
	}
	st.cancel()
	return nil
}

func copyRun(r Run) Run {
	out := r
	if r.Logs != nil {
		out.Logs = append([]LogLine(nil), r.Logs...)
	}
	if r.FinishedAt != nil {
		t := *r.FinishedAt
		out.FinishedAt = &t
	}
	return out
}

// TaskRuns returns summaries newest-first. Set withLogs for one full run.
func (m *Manager) TaskRuns(taskID string, withLogs bool) []Run {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.stateLocked(taskID)
	out := make([]Run, 0, len(st.history))
	for i := len(st.history) - 1; i >= 0; i-- {
		r := copyRun(st.history[i])
		if !withLogs {
			r = r.Summary()
		}
		out = append(out, r)
	}
	return out
}

func (m *Manager) GetRun(taskID, runID string) (Run, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.stateLocked(taskID)
	for i := range st.history {
		if st.history[i].ID == runID {
			return copyRun(st.history[i]), true
		}
	}
	return Run{}, false
}

func (m *Manager) RecentRuns(limit int) []Run {
	if limit <= 0 {
		limit = 20
	}
	if limit > maxHistory {
		limit = maxHistory
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	all := make([]Run, 0)
	for _, t := range m.store.ListTasks() {
		st := m.stateLocked(t.ID)
		for i := range st.history {
			all = append(all, st.history[i].Summary())
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].StartedAt.Equal(all[j].StartedAt) {
			return all[i].ID > all[j].ID
		}
		return all[i].StartedAt.After(all[j].StartedAt)
	})
	if len(all) > limit {
		all = all[:limit]
	}
	return all
}

func (m *Manager) Runtime(taskID string) (running bool, runID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if st := m.states[taskID]; st != nil {
		return st.running, st.runID
	}
	return false, ""
}

// WithIdle runs fn while holding the manager lock only if taskID is not
// currently running. It closes the race between "is it running?" checks in the
// API and Timer.Trigger starting the next run.
func (m *Manager) WithIdle(taskID string, fn func() error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if st := m.states[taskID]; st != nil && st.running {
		return ErrTaskBusy
	}
	return fn()
}

// ForgetTask removes local bookkeeping for a deleted task (history + manifest),
// never the generated files in the user's output directory.
func (m *Manager) ForgetTask(taskID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if st := m.states[taskID]; st != nil && st.running {
		return ErrTaskBusy
	}
	delete(m.states, taskID)
	dir := filepath.Join(m.dataDir, "tasks", taskID)
	if filepath.Base(dir) != taskID || filepath.Base(filepath.Dir(dir)) != "tasks" {
		return fmt.Errorf("无效的任务目录")
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("删除任务记录失败: %w", err)
	}
	return nil
}

// Stop cancels active runs and waits for them to persist their progress.
func (m *Manager) Stop() {
	m.cancel()
	m.wg.Wait()
}
