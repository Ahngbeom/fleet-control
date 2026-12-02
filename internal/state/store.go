// Package state keeps the latest known state of each robot.
package state

import (
	"context"
	"sort"
	"sync"

	"github.com/Ahngbeom/fleet-control/internal/domain"
)

type Store interface {
	ApplyTelemetry(ctx context.Context, t domain.Telemetry) error
	// SetPresence records the broker's view of the connection. It creates the
	// robot if the presence message arrives before any telemetry.
	SetPresence(ctx context.Context, vendor, robotID string, present bool) error
	Get(ctx context.Context, robotID string) (domain.Robot, error)
	List(ctx context.Context) ([]domain.Robot, error)
}

type Memory struct {
	mu     sync.RWMutex
	robots map[string]domain.Robot
}

func NewMemory() *Memory {
	return &Memory{robots: make(map[string]domain.Robot)}
}

func (m *Memory) ApplyTelemetry(_ context.Context, t domain.Telemetry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, known := m.robots[t.RobotID]
	if !known {
		// Telemetry can only arrive from a connected robot.
		r.Present = true
	}
	r.ID, r.Vendor = t.RobotID, t.Vendor
	r.Pose, r.Battery, r.Status, r.LastSeen = t.Pose, t.Battery, t.Status, t.At
	m.robots[t.RobotID] = r
	return nil
}

func (m *Memory) SetPresence(_ context.Context, vendor, robotID string, present bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.robots[robotID]
	r.ID, r.Vendor, r.Present = robotID, vendor, present
	m.robots[robotID] = r
	return nil
}

func (m *Memory) Get(_ context.Context, robotID string) (domain.Robot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, ok := m.robots[robotID]
	if !ok {
		return domain.Robot{}, domain.ErrNotFound
	}
	return r, nil
}

func (m *Memory) List(_ context.Context) ([]domain.Robot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]domain.Robot, 0, len(m.robots))
	for _, r := range m.robots {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
