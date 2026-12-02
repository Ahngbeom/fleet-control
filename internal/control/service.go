// Package control is the mission workflow: it decides when a mission is sent
// to a robot and how the robot's replies move it along.
package control

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"

	fleetv1 "github.com/Ahngbeom/fleet-control/gen/fleet/v1"
	"github.com/Ahngbeom/fleet-control/internal/domain"
	"github.com/Ahngbeom/fleet-control/internal/mission"
	"github.com/Ahngbeom/fleet-control/internal/state"
)

var ErrNotLinked = errors.New("robot has no command stream")

// Dispatcher delivers a command to a robot's command stream.
type Dispatcher interface {
	Send(robotID string, cmd *fleetv1.Command) error
}

type Service struct {
	missions mission.Store
	robots   state.Store
	dispatch Dispatcher
	log      *slog.Logger
	now      func() time.Time
	onStatus func(domain.MissionStatus)
}

func NewService(missions mission.Store, robots state.Store, log *slog.Logger) *Service {
	return &Service{missions: missions, robots: robots, log: log, now: time.Now, onStatus: func(domain.MissionStatus) {}}
}

// SetDispatcher is separate from the constructor because the gRPC link needs
// the service as its handler and the service needs the link as its dispatcher.
func (s *Service) SetDispatcher(d Dispatcher) { s.dispatch = d }

// OnStatus registers a hook called after every status change, for metrics.
func (s *Service) OnStatus(fn func(domain.MissionStatus)) { s.onStatus = fn }

func (s *Service) Create(ctx context.Context, robotID string, x, y float64, by string) (domain.Mission, error) {
	if _, err := s.robots.Get(ctx, robotID); err != nil {
		return domain.Mission{}, err
	}
	now := s.now().UTC()
	m := domain.Mission{
		ID: uuid.NewString(), RobotID: robotID, TargetX: x, TargetY: y,
		Status: domain.MissionPending, CreatedBy: by, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.missions.Create(ctx, m); err != nil {
		return domain.Mission{}, err
	}
	s.onStatus(m.Status)
	// A robot without a command stream is not an error: the mission waits
	// and goes out when the robot links.
	return s.tryDispatch(ctx, m), nil
}

func (s *Service) Cancel(ctx context.Context, id string) (domain.Mission, error) {
	m, err := s.transition(ctx, id, domain.MissionCanceled, "canceled by operator")
	if err != nil {
		return domain.Mission{}, err
	}
	cmd := &fleetv1.Command{CommandId: uuid.NewString(), MissionId: id, Action: &fleetv1.Command_Cancel{Cancel: &fleetv1.Cancel{}}}
	if err := s.dispatch.Send(m.RobotID, cmd); err != nil && !errors.Is(err, ErrNotLinked) {
		s.log.Warn("cancel not delivered", "mission_id", id, "robot_id", m.RobotID, "err", err)
	}
	return m, nil
}

func (s *Service) Get(ctx context.Context, id string) (domain.Mission, error) {
	return s.missions.Get(ctx, id)
}

func (s *Service) History(ctx context.Context, id string) ([]domain.MissionEvent, error) {
	return s.missions.History(ctx, id)
}

func (s *Service) ListByRobot(ctx context.Context, robotID string, limit int) ([]domain.Mission, error) {
	return s.missions.ListByRobot(ctx, robotID, limit)
}

// RobotLinked sends the robot the mission that was waiting for it.
func (s *Service) RobotLinked(ctx context.Context, robotID string) {
	m, err := s.missions.ActiveForRobot(ctx, robotID)
	if err != nil {
		if !errors.Is(err, domain.ErrNotFound) {
			s.log.Error("load active mission", "robot_id", robotID, "err", err)
		}
		return
	}
	if m.Status == domain.MissionPending {
		s.tryDispatch(ctx, m)
	}
}

// RobotUnlinked puts an unacknowledged mission back in the queue. A mission
// the robot already accepted stays as it is: the robot keeps executing
// without the stream and reports when it links again.
func (s *Service) RobotUnlinked(ctx context.Context, robotID string) {
	m, err := s.missions.ActiveForRobot(ctx, robotID)
	if err != nil || m.Status != domain.MissionDispatched {
		return
	}
	if _, err := s.transition(ctx, m.ID, domain.MissionPending, "command stream lost before ack"); err != nil {
		s.log.Warn("requeue mission", "mission_id", m.ID, "err", err)
	}
}

func (s *Service) HandleAck(ctx context.Context, robotID string, ack *fleetv1.CommandAck) {
	if !s.owns(ctx, robotID, ack.GetMissionId()) {
		return
	}
	to, detail := domain.MissionAccepted, ""
	if !ack.GetAccepted() {
		to, detail = domain.MissionRejected, ack.GetReason()
	}
	s.apply(ctx, robotID, ack.GetMissionId(), to, detail)
}

func (s *Service) HandleEvent(ctx context.Context, robotID string, ev *fleetv1.MissionEvent) {
	if !s.owns(ctx, robotID, ev.GetMissionId()) {
		return
	}
	to, ok := map[fleetv1.MissionEvent_Kind]domain.MissionStatus{
		fleetv1.MissionEvent_KIND_STARTED:   domain.MissionInProgress,
		fleetv1.MissionEvent_KIND_COMPLETED: domain.MissionCompleted,
		fleetv1.MissionEvent_KIND_FAILED:    domain.MissionFailed,
		fleetv1.MissionEvent_KIND_CANCELED:  domain.MissionCanceled,
	}[ev.GetKind()]
	if !ok {
		s.log.Warn("unknown mission event", "robot_id", robotID, "kind", ev.GetKind())
		return
	}
	s.apply(ctx, robotID, ev.GetMissionId(), to, ev.GetDetail())
}

// owns stops one robot from reporting on another robot's mission.
func (s *Service) owns(ctx context.Context, robotID, missionID string) bool {
	m, err := s.missions.Get(ctx, missionID)
	if err != nil || m.RobotID != robotID {
		s.log.Warn("report for a mission the robot does not own", "robot_id", robotID, "mission_id", missionID)
		return false
	}
	return true
}

func (s *Service) apply(ctx context.Context, robotID, missionID string, to domain.MissionStatus, detail string) {
	if _, err := s.transition(ctx, missionID, to, detail); err != nil {
		// Expected when a robot confirms a cancel the operator already
		// recorded, or reports late on a finished mission.
		s.log.Info("robot report ignored", "robot_id", robotID, "mission_id", missionID, "to", to, "err", err)
	}
}

func (s *Service) tryDispatch(ctx context.Context, m domain.Mission) domain.Mission {
	// DISPATCHED is recorded before the send so the robot's ack, which can
	// arrive immediately, always finds the mission in a state it may leave.
	sent, err := s.transition(ctx, m.ID, domain.MissionDispatched, "")
	if err != nil {
		return m
	}
	cmd := &fleetv1.Command{
		CommandId: uuid.NewString(), MissionId: m.ID,
		Action: &fleetv1.Command_MoveTo{MoveTo: &fleetv1.MoveTo{X: m.TargetX, Y: m.TargetY}},
	}
	if err := s.dispatch.Send(m.RobotID, cmd); err != nil {
		back, backErr := s.transition(ctx, m.ID, domain.MissionPending, "robot not linked")
		if backErr != nil {
			return sent
		}
		return back
	}
	return sent
}

func (s *Service) transition(ctx context.Context, id string, to domain.MissionStatus, detail string) (domain.Mission, error) {
	m, err := s.missions.Transition(ctx, id, to, detail, s.now().UTC())
	if err == nil {
		s.onStatus(to)
	}
	return m, err
}
