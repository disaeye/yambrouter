package mgmt

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/yambrouter/yambrouter/internal/driver"
	"github.com/yambrouter/yambrouter/internal/model"
)

// DefaultInterval 是资源默认刷新间隔。
const DefaultInterval = 60 * time.Second

// ProviderSource 提供渠道列表，管理面据此决定刷新哪些资源。
type ProviderSource func() ([]model.Provider, error)

// Manager 维护所有渠道的资源快照，并按声明的间隔周期刷新。
type Manager struct {
	fetcher   *Fetcher
	providers ProviderSource

	mu        sync.RWMutex
	snapshots map[string]ResourceSnapshot
	// dueAt records when each resource may be refreshed next. The interval
	// comes from the resource's own declaration, so a channel that wants its
	// account pool checked every 30 seconds is not forced onto the slowest
	// resource's cadence.
	dueAt map[string]time.Time

	cancel context.CancelFunc
	done   chan struct{}
}

// NewManager 创建管理器。
func NewManager(fetcher *Fetcher, providers ProviderSource) *Manager {
	if fetcher == nil {
		fetcher = NewFetcher()
	}
	return &Manager{
		fetcher:   fetcher,
		providers: providers,
		snapshots: map[string]ResourceSnapshot{},
		dueAt:     map[string]time.Time{},
	}
}

// key 生成快照键。
func key(providerID, resourceID string) string { return providerID + "/" + resourceID }

// Snapshot 返回某个资源集合的最新快照。
func (m *Manager) Snapshot(providerID, resourceID string) (ResourceSnapshot, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	snapshot, ok := m.snapshots[key(providerID, resourceID)]
	return snapshot, ok
}

// SnapshotsForProvider 返回某渠道的全部快照。
func (m *Manager) SnapshotsForProvider(providerID string) []ResourceSnapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []ResourceSnapshot
	for _, snapshot := range m.snapshots {
		if snapshot.ProviderID == providerID {
			out = append(out, snapshot)
		}
	}
	return out
}

// All 返回全部快照。
func (m *Manager) All() []ResourceSnapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ResourceSnapshot, 0, len(m.snapshots))
	for _, snapshot := range m.snapshots {
		out = append(out, snapshot)
	}
	return out
}

// Store 写入快照。
func (m *Manager) Store(snapshot ResourceSnapshot) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.snapshots[key(snapshot.ProviderID, snapshot.ResourceID)] = snapshot
}

// Refresh 拉取一个资源集合并更新快照。
func (m *Manager) Refresh(ctx context.Context, spec driver.ResourceSpec, p *model.Provider) ResourceSnapshot {
	fetchedAt := time.Now()
	m.markDue(spec, p, fetchedAt)
	snapshot, err := m.fetcher.Fetch(ctx, spec, p)
	if err != nil {
		// 拉取失败保留上一次的数据，只更新错误与时间，
		// 否则一次网络抖动就会让工作台上的账号池整片消失。
		m.mu.RLock()
		previous, ok := m.snapshots[key(p.ID, spec.ID)]
		m.mu.RUnlock()
		if ok {
			previous.Error = err.Error()
			previous.FetchedAt = fetchedAt
			m.Store(previous)
			return previous
		}
		snapshot = ResourceSnapshot{ProviderID: p.ID, ResourceID: spec.ID, Title: spec.Title, Type: spec.Type, Error: err.Error(), FetchedAt: fetchedAt}
		m.Store(snapshot)
		return snapshot
	}
	m.Store(snapshot)
	return snapshot
}

// Start 启动后台刷新循环。
func (m *Manager) Start(ctx context.Context) {
	if m.providers == nil {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	m.cancel = cancel
	m.done = make(chan struct{})
	go m.loop(ctx)
}

// Stop 停止后台刷新。
func (m *Manager) Stop() {
	if m.cancel != nil {
		m.cancel()
	}
	if m.done != nil {
		<-m.done
	}
}

// markDue records when a resource may be refreshed next.
func (m *Manager) markDue(spec driver.ResourceSpec, p *model.Provider, now time.Time) {
	interval := DefaultInterval
	if spec.Interval > 0 {
		interval = time.Duration(spec.Interval) * time.Second
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dueAt[key(p.ID, spec.ID)] = now.Add(interval)
}

// due reports whether a resource may be refreshed now.
func (m *Manager) due(spec driver.ResourceSpec, p *model.Provider, now time.Time) bool {
	m.mu.RLock()
	at, ok := m.dueAt[key(p.ID, spec.ID)]
	m.mu.RUnlock()
	if !ok {
		return true
	}
	return !now.Before(at)
}

// loop 周期刷新所有已声明的资源。
//
// The tick is deliberately short; whether a resource is actually fetched is
// decided by its own declared interval.
func (m *Manager) loop(ctx context.Context) {
	defer close(m.done)
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	m.refreshAll(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.refreshAll(ctx)
		}
	}
}

// refreshAll 刷新一轮到期资源。
func (m *Manager) refreshAll(ctx context.Context) {
	providers, err := m.providers()
	if err != nil {
		log.Printf("[mgmt] 读取渠道失败: %v", err)
		return
	}
	now := time.Now()
	for i := range providers {
		p := providers[i]
		spec, ok := driver.SpecFor(p.Driver)
		if !ok || len(spec.Resources) == 0 {
			continue
		}
		for _, resource := range spec.Resources {
			if !m.due(resource, &p, now) {
				continue
			}
			m.Refresh(ctx, resource, &p)
		}
	}
}

// Execute runs a management action against the upstream and records it.
func (m *Manager) Execute(ctx context.Context, spec driver.ResourceSpec, action driver.ResourceAction, p *model.Provider, entity map[string]any) (int, string, error) {
	return m.fetcher.ExecuteAction(ctx, spec, action, p, entity)
}

// ResourceSpecFor 返回渠道声明的资源定义。
func ResourceSpecFor(driverID, resourceID string) (driver.ResourceSpec, bool) {
	spec, ok := driver.SpecFor(driverID)
	if !ok {
		return driver.ResourceSpec{}, false
	}
	for _, resource := range spec.Resources {
		if resource.ID == resourceID {
			return resource, true
		}
	}
	return driver.ResourceSpec{}, false
}

// ActionSpecFor 返回资源声明的动作定义。
func ActionSpecFor(driverID, resourceID, actionID string) (driver.ResourceSpec, driver.ResourceAction, bool) {
	spec, ok := ResourceSpecFor(driverID, resourceID)
	if !ok {
		return driver.ResourceSpec{}, driver.ResourceAction{}, false
	}
	for _, action := range spec.Actions {
		if action.ID == actionID {
			return spec, action, true
		}
	}
	return driver.ResourceSpec{}, driver.ResourceAction{}, false
}
