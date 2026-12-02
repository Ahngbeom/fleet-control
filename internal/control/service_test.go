package control

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	fleetv1 "github.com/Ahngbeom/fleet-control/gen/fleet/v1"
	"github.com/Ahngbeom/fleet-control/internal/domain"
	"github.com/Ahngbeom/fleet-control/internal/mission"
	"github.com/Ahngbeom/fleet-control/internal/state"
)

type fakeDispatcher struct {
	linked map[string]bool
	sent   []*fleetv1.Command
}

func (d *fakeDispatcher) Send(robotID string, cmd *fleetv1.Command) error {
	if !d.linked[robotID] {
		return ErrNotLinked
	}
	d.sent = append(d.sent, cmd)
	return nil
}

func newService(t *testing.T, robots ...string) (*Service, *fakeDispatcher) {
	t.Helper()
	store := state.NewMemory()
	for _, id := range robots {
		store.ApplyTelemetry(context.Background(), domain.Telemetry{RobotID: id, Vendor: "alpha", At: time.Now()})
	}
	d := &fakeDispatcher{linked: map[string]bool{}}
	s := NewService(mission.NewMemory(), store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.SetDispatcher(d)
	return s, d
}

func status(t *testing.T, s *Service, id string) domain.MissionStatus {
	t.Helper()
	m, err := s.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return m.Status
}

func TestMissionIsRequeuedWhenTheStreamDropsBeforeTheAck(t *testing.T) {
	ctx := context.Background()
	s, d := newService(t, "r1")
	d.linked["r1"] = true

	m, err := s.Create(ctx, "r1", 1, 2, "ops")
	if err != nil || m.Status != domain.MissionDispatched || len(d.sent) != 1 {
		t.Fatalf("create: %+v, %v, sent %d", m, err, len(d.sent))
	}

	d.linked["r1"] = false
	s.RobotUnlinked(ctx, "r1")
	if got := status(t, s, m.ID); got != domain.MissionPending {
		t.Fatalf("after losing the stream: %s, want PENDING", got)
	}

	d.linked["r1"] = true
	s.RobotLinked(ctx, "r1")
	if got := status(t, s, m.ID); got != domain.MissionDispatched || len(d.sent) != 2 {
		t.Fatalf("after relinking: %s with %d sends, want DISPATCHED with 2", got, len(d.sent))
	}
	if d.sent[1].GetMissionId() != m.ID || d.sent[1].GetMoveTo().GetX() != 1 {
		t.Errorf("resent command: %+v", d.sent[1])
	}
}

func TestAnAcceptedMissionSurvivesAStreamDrop(t *testing.T) {
	ctx := context.Background()
	s, d := newService(t, "r1")
	d.linked["r1"] = true
	m, _ := s.Create(ctx, "r1", 1, 2, "ops")
	s.HandleAck(ctx, "r1", &fleetv1.CommandAck{MissionId: m.ID, Accepted: true})

	s.RobotUnlinked(ctx, "r1")
	s.RobotLinked(ctx, "r1")

	if got := status(t, s, m.ID); got != domain.MissionAccepted || len(d.sent) != 1 {
		t.Fatalf("got %s with %d sends; an accepted mission must not be sent again", got, len(d.sent))
	}
	s.HandleEvent(ctx, "r1", &fleetv1.MissionEvent{MissionId: m.ID, Kind: fleetv1.MissionEvent_KIND_COMPLETED})
	if got := status(t, s, m.ID); got != domain.MissionCompleted {
		t.Fatalf("late completion: %s", got)
	}
}

func TestRejectedAckEndsTheMissionWithTheRobotsReason(t *testing.T) {
	ctx := context.Background()
	s, d := newService(t, "r1")
	d.linked["r1"] = true
	m, _ := s.Create(ctx, "r1", 1, 2, "ops")

	s.HandleAck(ctx, "r1", &fleetv1.CommandAck{MissionId: m.ID, Accepted: false, Reason: "battery too low"})

	got, _ := s.Get(ctx, m.ID)
	if got.Status != domain.MissionRejected || got.Detail != "battery too low" {
		t.Fatalf("got %+v", got)
	}
}

func TestARobotCannotReportOnAnotherRobotsMission(t *testing.T) {
	ctx := context.Background()
	s, d := newService(t, "r1", "r2")
	d.linked["r1"] = true
	m, _ := s.Create(ctx, "r1", 1, 2, "ops")

	s.HandleAck(ctx, "r2", &fleetv1.CommandAck{MissionId: m.ID, Accepted: false, Reason: "sabotage"})
	s.HandleEvent(ctx, "r2", &fleetv1.MissionEvent{MissionId: m.ID, Kind: fleetv1.MissionEvent_KIND_FAILED})

	if got := status(t, s, m.ID); got != domain.MissionDispatched {
		t.Fatalf("another robot changed the mission to %s", got)
	}
}

func TestCancelAfterCompletionIsRefused(t *testing.T) {
	ctx := context.Background()
	s, d := newService(t, "r1")
	d.linked["r1"] = true
	m, _ := s.Create(ctx, "r1", 1, 2, "ops")
	s.HandleAck(ctx, "r1", &fleetv1.CommandAck{MissionId: m.ID, Accepted: true})
	s.HandleEvent(ctx, "r1", &fleetv1.MissionEvent{MissionId: m.ID, Kind: fleetv1.MissionEvent_KIND_COMPLETED})

	if _, err := s.Cancel(ctx, m.ID); err == nil {
		t.Fatal("cancel of a completed mission succeeded")
	}
	if len(d.sent) != 1 {
		t.Errorf("a refused cancel still sent a command to the robot")
	}
}
