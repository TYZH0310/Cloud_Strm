package syncer

import (
	"log"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"cloudstrm/internal/store"
)

type scheduleEntry struct {
	spec     string
	schedule cron.Schedule
	next     time.Time
}

// Scheduler is a small cron loop backed by the persisted task list. It does
// not queue missed or overlapping runs: a tick is skipped if that task is busy.
type Scheduler struct {
	manager *Manager
	store   *store.Store
	now     func() time.Time

	mu      sync.Mutex
	entries map[string]scheduleEntry
	started bool
	stopCh  chan struct{}
	doneCh  chan struct{}
}

func NewScheduler(m *Manager, st *store.Store, now func() time.Time) *Scheduler {
	if now == nil {
		now = time.Now
	}
	return &Scheduler{manager: m, store: st, now: now, entries: make(map[string]scheduleEntry)}
}

// Reload rebuilds schedules from the store. Disabled tasks are not scheduled.
func (s *Scheduler) Reload() {
	now := s.now()
	tasks := s.store.ListTasks()
	next := make(map[string]scheduleEntry)
	for _, t := range tasks {
		if !t.Enabled {
			continue
		}
		sched, err := store.ParseSchedule(t.Schedule)
		if err != nil {
			log.Printf("任务 %s 的执行计划无效，已跳过调度: %v", t.ID, err)
			continue
		}
		next[t.ID] = scheduleEntry{spec: t.Schedule, schedule: sched, next: sched.Next(now)}
	}
	s.mu.Lock()
	s.entries = next
	s.mu.Unlock()
}

// TickAt triggers every schedule due at now. It returns the task ids for which
// a trigger was attempted; Manager.Trigger remains the authority on whether a
// run actually started. Exported for deterministic scheduler tests.
func (s *Scheduler) TickAt(now time.Time) []string {
	triggered := make([]string, 0)
	s.mu.Lock()
	for id, e := range s.entries {
		if e.next.IsZero() || e.next.After(now) {
			continue
		}
		// Advance using now rather than next to avoid a burst of catch-up runs
		// after sleep/hibernation or a clock jump.
		next := e.schedule.Next(now)
		if next.IsZero() {
			delete(s.entries, id)
			continue
		}
		e.next = next
		s.entries[id] = e
		triggered = append(triggered, id)
	}
	s.mu.Unlock()
	ids := make([]string, 0, len(triggered))
	for _, id := range triggered {
		if _, err := s.manager.Trigger(id, "schedule"); err != nil {
			switch err {
			case ErrAlreadyRunning:
				log.Printf("任务 %s 到点但上一次运行尚未完成，本次跳过", id)
			case store.ErrNotFound:
				// Task was deleted between listing and trigger.
			case ErrShuttingDown:
			default:
				log.Printf("任务 %s 定时触发失败: %v", id, err)
			}
			continue
		}
		ids = append(ids, id)
	}
	return ids
}

// NextRun returns the next scheduled time for a task, or zero if disabled.
func (s *Scheduler) NextRun(taskID string) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[taskID]; ok {
		return e.next
	}
	return time.Time{}
}

func (s *Scheduler) Start() {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.stopCh = make(chan struct{})
	s.doneCh = make(chan struct{})
	stop, done := s.stopCh, s.doneCh
	s.mu.Unlock()
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				s.TickAt(s.now())
			}
		}
	}()
}

func (s *Scheduler) Stop() {
	s.mu.Lock()
	if !s.started {
		s.mu.Unlock()
		return
	}
	s.started = false
	stop, done := s.stopCh, s.doneCh
	close(stop)
	s.mu.Unlock()
	<-done
}
