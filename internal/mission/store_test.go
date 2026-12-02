package mission

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Ahngbeom/fleet-control/internal/domain"
)

func TestStoreContract(t *testing.T) {
	t.Run("memory", func(t *testing.T) { contract(t, NewMemory()) })
	t.Run("postgres", func(t *testing.T) {
		if testing.Short() {
			t.Skip("starts a real PostgreSQL; skipped with -short")
		}
		contract(t, newPostgresForTest(t))
	})
}

func newPostgresForTest(t *testing.T) *Postgres {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := uint32(l.Addr().(*net.TCPAddr).Port)
	l.Close()

	db := embeddedpostgres.NewDatabase(embeddedpostgres.DefaultConfig().
		Port(port).
		RuntimePath(t.TempDir()).
		Logger(nil))
	if err := db.Start(); err != nil {
		t.Fatalf("start embedded postgres: %v", err)
	}
	t.Cleanup(func() { db.Stop() })

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, fmt.Sprintf("postgres://postgres:postgres@127.0.0.1:%d/postgres", port))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s, err := NewPostgres(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	// The schema must be safe to apply on every start.
	if _, err := NewPostgres(ctx, pool); err != nil {
		t.Fatalf("second schema apply: %v", err)
	}
	return s
}

func newMission(robotID string, at time.Time) domain.Mission {
	return domain.Mission{
		ID: uuid.NewString(), RobotID: robotID, TargetX: 3, TargetY: 4,
		Status: domain.MissionPending, CreatedBy: "tester", CreatedAt: at, UpdatedAt: at,
	}
}

func contract(t *testing.T, s Store) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)

	if _, err := s.Get(ctx, uuid.NewString()); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown mission: got %v, want ErrNotFound", err)
	}

	first := newMission("r1", t0)
	if err := s.Create(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(ctx, newMission("r1", t0.Add(time.Second))); !errors.Is(err, domain.ErrRobotBusy) {
		t.Fatalf("second active mission for one robot: got %v, want ErrRobotBusy", err)
	}
	if err := s.Create(ctx, newMission("r2", t0)); err != nil {
		t.Fatalf("another robot must not be blocked: %v", err)
	}

	active, err := s.ActiveForRobot(ctx, "r1")
	if err != nil || active.ID != first.ID {
		t.Fatalf("active mission: got %+v, %v", active, err)
	}

	if _, err := s.Transition(ctx, first.ID, domain.MissionCompleted, "", t0); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("PENDING -> COMPLETED: got %v, want ErrInvalidTransition", err)
	}
	steps := []domain.MissionStatus{domain.MissionDispatched, domain.MissionAccepted, domain.MissionInProgress, domain.MissionCompleted}
	for i, to := range steps {
		m, err := s.Transition(ctx, first.ID, to, "step", t0.Add(time.Duration(i+1)*time.Second))
		if err != nil {
			t.Fatalf("-> %s: %v", to, err)
		}
		if m.Status != to || m.Detail != "step" {
			t.Fatalf("-> %s: got %+v", to, m)
		}
	}
	if _, err := s.Transition(ctx, first.ID, domain.MissionCanceled, "", t0); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("COMPLETED -> CANCELED: got %v, want ErrInvalidTransition", err)
	}

	history, err := s.History(ctx, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 5 || history[0].To != domain.MissionPending || history[4].From != domain.MissionInProgress || history[4].To != domain.MissionCompleted {
		t.Fatalf("history: %+v", history)
	}

	if _, err := s.ActiveForRobot(ctx, "r1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("after completion: got %v, want ErrNotFound", err)
	}
	second := newMission("r1", t0.Add(time.Minute))
	if err := s.Create(ctx, second); err != nil {
		t.Fatalf("a finished robot must accept a new mission: %v", err)
	}
	list, err := s.ListByRobot(ctx, "r1", 10)
	if err != nil || len(list) != 2 || list[0].ID != second.ID {
		t.Fatalf("list newest first: got %+v, %v", list, err)
	}

	racing := newMission("r3", t0)
	if err := s.Create(ctx, racing); err != nil {
		t.Fatal(err)
	}
	// From DISPATCHED both ACCEPTED and REJECTED are legal and neither can
	// follow the other, so exactly one of two racing callers may win.
	if _, err := s.Transition(ctx, racing.ID, domain.MissionDispatched, "", t0); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make([]error, 2)
	for i, to := range []domain.MissionStatus{domain.MissionAccepted, domain.MissionRejected} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, results[i] = s.Transition(ctx, racing.ID, to, "", t0)
		}()
	}
	wg.Wait()
	wins := 0
	for _, err := range results {
		if err == nil {
			wins++
		} else if !errors.Is(err, domain.ErrInvalidTransition) {
			t.Fatalf("racing transition: unexpected error %v", err)
		}
	}
	if wins != 1 {
		t.Fatalf("racing transitions: %d succeeded, want exactly 1", wins)
	}
}
