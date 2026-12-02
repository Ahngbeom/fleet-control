// Package mission persists missions and their status history.
package mission

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/Ahngbeom/fleet-control/internal/domain"
)

type Store interface {
	// Create fails with domain.ErrRobotBusy if the robot already holds a
	// non-terminal mission.
	Create(ctx context.Context, m domain.Mission) error
	Get(ctx context.Context, id string) (domain.Mission, error)
	ActiveForRobot(ctx context.Context, robotID string) (domain.Mission, error)
	ListByRobot(ctx context.Context, robotID string, limit int) ([]domain.Mission, error)
	// Transition checks the move against the current status and applies it in
	// one atomic step, so two racing callers cannot both succeed.
	Transition(ctx context.Context, id string, to domain.MissionStatus, detail string, at time.Time) (domain.Mission, error)
	History(ctx context.Context, id string) ([]domain.MissionEvent, error)
}

type Memory struct {
	mu       sync.Mutex
	missions map[string]domain.Mission
	events   map[string][]domain.MissionEvent
}

func NewMemory() *Memory {
	return &Memory{
		missions: make(map[string]domain.Mission),
		events:   make(map[string][]domain.MissionEvent),
	}
}

func (s *Memory) Create(_ context.Context, m domain.Mission) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, other := range s.missions {
		if other.RobotID == m.RobotID && !other.Status.Terminal() {
			return domain.ErrRobotBusy
		}
	}
	s.missions[m.ID] = m
	s.events[m.ID] = []domain.MissionEvent{{MissionID: m.ID, To: m.Status, At: m.CreatedAt}}
	return nil
}

func (s *Memory) Get(_ context.Context, id string) (domain.Mission, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.missions[id]
	if !ok {
		return domain.Mission{}, domain.ErrNotFound
	}
	return m, nil
}

func (s *Memory) ActiveForRobot(_ context.Context, robotID string) (domain.Mission, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.missions {
		if m.RobotID == robotID && !m.Status.Terminal() {
			return m, nil
		}
	}
	return domain.Mission{}, domain.ErrNotFound
}

func (s *Memory) ListByRobot(_ context.Context, robotID string, limit int) ([]domain.Mission, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.Mission
	for _, m := range s.missions {
		if m.RobotID == robotID {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *Memory) Transition(_ context.Context, id string, to domain.MissionStatus, detail string, at time.Time) (domain.Mission, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.missions[id]
	if !ok {
		return domain.Mission{}, domain.ErrNotFound
	}
	if !m.Status.CanMoveTo(to) {
		return domain.Mission{}, domain.TransitionError(m.Status, to)
	}
	s.events[id] = append(s.events[id], domain.MissionEvent{MissionID: id, From: m.Status, To: to, Detail: detail, At: at})
	m.Status, m.Detail, m.UpdatedAt = to, detail, at
	s.missions[id] = m
	return m, nil
}

func (s *Memory) History(_ context.Context, id string) ([]domain.MissionEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.missions[id]; !ok {
		return nil, domain.ErrNotFound
	}
	return append([]domain.MissionEvent(nil), s.events[id]...), nil
}
