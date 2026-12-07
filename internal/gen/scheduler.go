package gen

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/model"
)

// ProviderSource lists the configured channels.
type ProviderSource func() ([]model.Provider, error)

// Scheduler drives the polling of unfinished asynchronous tasks.
//
// A single scheduler owns every poll so the number of upstream calls stays
// bounded regardless of how many tasks are in flight.
type Scheduler struct {
	executor  *Executor
	providers ProviderSource

	mu    sync.Mutex
	busy  map[string]bool
	stop  context.CancelFunc
	done  chan struct{}
	clock func() time.Time
}

// NewScheduler creates a scheduler.
func NewScheduler(executor *Executor, providers ProviderSource) *Scheduler {
	return &Scheduler{
		executor:  executor,
		providers: providers,
		busy:      map[string]bool{},
		clock:     time.Now,
	}
}

// Start begins the polling loop.
func (s *Scheduler) Start(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	s.stop = cancel
	s.done = make(chan struct{})
	go s.loop(ctx)
}

// Stop ends the polling loop.
func (s *Scheduler) Stop() {
	if s.stop != nil {
		s.stop()
	}
	if s.done != nil {
		<-s.done
	}
}

// loop polls due tasks on a short cadence.
func (s *Scheduler) loop(ctx context.Context) {
	defer close(s.done)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.tick(ctx)
		}
	}
}

// tick polls every task whose poll time has come.
func (s *Scheduler) tick(ctx context.Context) {
	if s.providers == nil {
		return
	}
	providers, err := s.providers()
	if err != nil {
		log.Printf("[gen] 读取渠道失败: %v", err)
		return
	}
	byID := make(map[string]model.Provider, len(providers))
	for i := range providers {
		byID[providers[i].ID] = providers[i]
	}
	tasks, _, err := s.executor.opts.Store.ListGenerationTasks(TaskFilter{
		State: string(TaskRunning),
		Limit: 100,
	})
	if err != nil {
		log.Printf("[gen] 读取任务失败: %v", err)
		return
	}
	now := s.clock()
	for i := range tasks {
		task := tasks[i]
		// A task that outlived its tracking window stops being polled. Without
		// this the poller would keep asking an upstream that will never answer.
		if s.executor.expired(&task, now) {
			if err := s.executor.Expire(&task); err != nil {
				log.Printf("[gen] 标记任务 %s 超时失败: %v", task.ID, err)
			}
			continue
		}
		if task.NextPollAt == nil || task.NextPollAt.After(now) {
			continue
		}
		if !s.claim(task.ID) {
			continue
		}
		provider, ok := byID[task.ProviderID]
		if !ok {
			s.release(task.ID)
			continue
		}
		spec, ok := driver.SpecFor(provider.Driver)
		if !ok {
			s.release(task.ID)
			continue
		}
		if err := s.executor.Poll(ctx, &task, provider, spec.Media); err != nil {
			log.Printf("[gen] 轮询任务 %s 失败: %v", task.ID, err)
		}
		s.release(task.ID)
	}
}

// claim marks a task as being polled so it is not polled twice concurrently.
func (s *Scheduler) claim(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy[id] {
		return false
	}
	s.busy[id] = true
	return true
}

// release clears the polling mark.
func (s *Scheduler) release(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.busy, id)
}
