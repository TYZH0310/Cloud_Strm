package syncer

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cloudstrm/internal/quark"
	"cloudstrm/internal/store"
)

func managerFixture(t *testing.T) (*store.Store, *fakeRemote, *Manager, store.Task) {
	t.Helper()
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	task := testTask("unused", filepath.Join(t.TempDir(), "out"))
	created, err := st.CreateTask(task)
	if err != nil {
		t.Fatal(err)
	}
	f := newFakeRemote()
	f.SetTree(map[string][]quark.File{"0": {vid("v1", "episode.mp4", 10, 1)}})
	m := NewManager(st, f, st.Dir(), nil)
	t.Cleanup(m.Stop)
	return st, f, m, created
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestManagerTriggerBusyCompletionAndHistory(t *testing.T) {
	_, f, m, task := managerFixture(t)
	block := make(chan struct{})
	f.SetBlock(block)
	run, err := m.Trigger(task.ID, "manual")
	if err != nil || run.Status != "running" || run.TaskName != task.Name {
		t.Fatalf("trigger: %+v err=%v", run, err)
	}
	if _, err := m.Trigger(task.ID, "manual"); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second trigger err=%v", err)
	}
	if err := m.WithIdle(task.ID, func() error { t.Fatal("callback must not run while busy"); return nil }); !errors.Is(err, ErrTaskBusy) {
		t.Fatalf("WithIdle busy err=%v", err)
	}
	if err := m.ForgetTask(task.ID); !errors.Is(err, ErrTaskBusy) {
		t.Fatalf("ForgetTask busy err=%v", err)
	}
	close(block)
	waitFor(t, "run completion", func() bool { running, _ := m.Runtime(task.ID); return !running })
	runs := m.TaskRuns(task.ID, true)
	if len(runs) != 1 || runs[0].Status != "success" || runs[0].Counts.StrmWritten != 1 || runs[0].Trigger != "manual" || runs[0].FinishedAt == nil {
		t.Fatalf("completed run: %+v", runs)
	}
	if len(runs[0].Logs) == 0 || !strings.Contains(runs[0].Logs[len(runs[0].Logs)-1].Message, "运行统计") {
		t.Fatalf("logs missing: %+v", runs[0].Logs)
	}
	if _, err := os.Stat(filepath.Join(task.OutputDir, "episode.strm")); err != nil {
		t.Fatal("manager run did not generate strm")
	}
	summary := m.TaskRuns(task.ID, false)
	if len(summary) != 1 || summary[0].Logs != nil {
		t.Fatal("summary list must omit logs")
	}
	full, ok := m.GetRun(task.ID, run.ID)
	if !ok || len(full.Logs) == 0 || full.Status != "success" {
		t.Fatalf("GetRun = %+v, %v", full, ok)
	}
	recent := m.RecentRuns(10)
	if len(recent) != 1 || recent[0].ID != run.ID || recent[0].Logs != nil {
		t.Fatalf("recent = %+v", recent)
	}
	if err := m.Cancel(task.ID); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("cancel idle err=%v", err)
	}
	if err := m.ForgetTask(task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(task.OutputDir, "episode.strm")); err != nil {
		t.Fatal("ForgetTask must never delete generated output files")
	}
	if _, err := os.Stat(filepath.Join(storedTaskDir(m, task.ID), "manifest.json")); !os.IsNotExist(err) {
		t.Fatal("task bookkeeping was not removed")
	}
}

func storedTaskDir(m *Manager, taskID string) string {
	return filepath.Join(m.dataDir, "tasks", taskID)
}

func TestManagerCancel(t *testing.T) {
	_, f, m, task := managerFixture(t)
	block := make(chan struct{})
	f.SetBlock(block)
	run, err := m.Trigger(task.ID, "manual")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Cancel(task.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "canceled run", func() bool { running, _ := m.Runtime(task.ID); return !running })
	got, ok := m.GetRun(task.ID, run.ID)
	if !ok || got.Status != "canceled" || got.Error != "运行已取消" {
		t.Fatalf("canceled run = %+v", got)
	}
	if _, err := os.Stat(filepath.Join(task.OutputDir, "episode.strm")); !os.IsNotExist(err) {
		t.Fatal("canceled run should not have produced output")
	}
	close(block)
	// A new run can start after cancellation.
	if _, err := m.Trigger(task.ID, "manual"); err != nil {
		t.Fatalf("trigger after cancel: %v", err)
	}
	waitFor(t, "post-cancel completion", func() bool { running, _ := m.Runtime(task.ID); return !running })
	if got := m.TaskRuns(task.ID, false); len(got) != 2 || got[0].Status != "success" || got[1].Status != "canceled" {
		t.Fatalf("history after cancel: %+v", got)
	}
}

func TestInterruptedRunMarkedFailedOnLoad(t *testing.T) {
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(testTask("unused", filepath.Join(t.TempDir(), "out")))
	if err != nil {
		t.Fatal(err)
	}
	path := runsPath(st.Dir(), task.ID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal([]Run{{ID: "r1", TaskID: task.ID, TaskName: task.Name, Trigger: "schedule", Status: "running", StartedAt: time.Now().UTC(), Logs: []LogLine{}}})
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewManager(st, newFakeRemote(), st.Dir(), nil)
	t.Cleanup(m.Stop)
	got := m.TaskRuns(task.ID, true)
	if len(got) != 1 || got[0].Status != "failed" || got[0].FinishedAt == nil || !strings.Contains(got[0].Error, "重启") {
		t.Fatalf("interrupted run = %+v", got)
	}
	// The normalized history is persisted back.
	raw, _ = os.ReadFile(path)
	var persisted []Run
	if err := json.Unmarshal(raw, &persisted); err != nil || persisted[0].Status != "failed" {
		t.Fatalf("normalized history not persisted: %s err=%v", raw, err)
	}
}

func TestManagerRecordedFailureIsFriendly(t *testing.T) {
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	task, _ := st.CreateTask(testTask("unused", filepath.Join(t.TempDir(), "out")))
	f := newFakeRemote()
	f.SetListErr("0", errors.New("quark unavailable"))
	m := NewManager(st, f, st.Dir(), nil)
	t.Cleanup(m.Stop)
	run, err := m.Trigger(task.ID, "manual")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "failed run", func() bool { running, _ := m.Runtime(task.ID); return !running })
	got, _ := m.GetRun(task.ID, run.ID)
	if got.Status != "failed" || !strings.Contains(got.Error, "列出根目录失败") || !strings.Contains(got.Error, "quark unavailable") || got.Counts.Errors == 0 {
		t.Fatalf("failed run = %+v", got)
	}
}

func TestSchedulerDueSkipBusyAndReload(t *testing.T) {
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	task := testTask("unused", filepath.Join(t.TempDir(), "out"))
	task.Schedule = "@every 1m"
	created, err := st.CreateTask(task)
	if err != nil {
		t.Fatal(err)
	}
	disabled := testTask("unused2", filepath.Join(t.TempDir(), "out2"))
	disabled.Schedule = "@every 1m"
	disabled.Enabled = false
	disabledCreated, err := st.CreateTask(disabled)
	if err != nil {
		t.Fatal(err)
	}
	f := newFakeRemote()
	f.SetTree(map[string][]quark.File{"0": {vid("v1", "episode.mp4", 10, 1)}})
	m := NewManager(st, f, st.Dir(), nil)
	t.Cleanup(m.Stop)
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	clock := func() time.Time { return base }
	sched := NewScheduler(m, st, clock)
	sched.Reload()
	if got := sched.NextRun(created.ID); !got.Equal(base.Add(time.Minute)) {
		t.Fatalf("next run = %v", got)
	}
	if got := sched.NextRun(disabledCreated.ID); !got.IsZero() {
		t.Fatalf("disabled task got a schedule: %v", got)
	}
	if ids := sched.TickAt(base); len(ids) != 0 {
		t.Fatalf("triggered too early: %v", ids)
	}
	block := make(chan struct{})
	f.SetBlock(block)
	if ids := sched.TickAt(base.Add(time.Minute)); len(ids) != 1 || ids[0] != created.ID {
		t.Fatalf("due tick ids = %v", ids)
	}
	if got := sched.NextRun(created.ID); !got.Equal(base.Add(2 * time.Minute)) {
		t.Fatalf("next advanced = %v", got)
	}
	// The run is blocked; the next due tick must not create a second run.
	if ids := sched.TickAt(base.Add(2 * time.Minute)); len(ids) != 0 {
		t.Fatalf("busy tick should be skipped, got %v", ids)
	}
	if got := sched.NextRun(created.ID); !got.Equal(base.Add(3 * time.Minute)) {
		t.Fatalf("busy tick should still advance: %v", got)
	}
	close(block)
	waitFor(t, "scheduled run finish", func() bool { running, _ := m.Runtime(created.ID); return !running })
	runs := m.TaskRuns(created.ID, true)
	if len(runs) != 1 || runs[0].Trigger != "schedule" || runs[0].Status != "success" {
		t.Fatalf("scheduled history: %+v", runs)
	}
	if ids := sched.TickAt(base.Add(3 * time.Minute)); len(ids) != 1 {
		t.Fatalf("next due tick should start: %v", ids)
	}
	waitFor(t, "second scheduled run finish", func() bool { running, _ := m.Runtime(created.ID); return !running })
	if len(m.TaskRuns(created.ID, false)) != 2 {
		t.Fatal("second scheduled run missing")
	}
	// Disabling a task and reloading removes its next run.
	edited := created
	edited.Enabled = false
	if _, err := st.UpdateTask(created.ID, edited); err != nil {
		t.Fatal(err)
	}
	sched.Reload()
	if got := sched.NextRun(created.ID); !got.IsZero() {
		t.Fatalf("disabled task still scheduled: %v", got)
	}
}

func TestManagerStopCancelsAndRejectsNewWork(t *testing.T) {
	_, f, m, task := managerFixture(t)
	block := make(chan struct{})
	f.SetBlock(block)
	run, err := m.Trigger(task.ID, "manual")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { m.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Stop did not cancel blocked run")
	}
	got, _ := m.GetRun(task.ID, run.ID)
	if got.Status != "canceled" {
		t.Fatalf("run during stop = %+v", got)
	}
	if _, err := m.Trigger(task.ID, "manual"); !errors.Is(err, ErrShuttingDown) {
		t.Fatalf("trigger after stop err=%v", err)
	}
	close(block)
}
