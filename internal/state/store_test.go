package state

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/Ahngbeom/fleet-control/internal/domain"
)

// Both implementations must behave the same, so one contract runs against each.
func TestStoreContract(t *testing.T) {
	t.Run("memory", func(t *testing.T) { contract(t, NewMemory()) })
	t.Run("redis", func(t *testing.T) {
		mr := miniredis.RunT(t)
		contract(t, NewRedis(redis.NewClient(&redis.Options{Addr: mr.Addr()})))
	})
}

func contract(t *testing.T, s Store) {
	ctx := context.Background()
	at := time.UnixMilli(1700000000123)

	if _, err := s.Get(ctx, "ghost"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown robot: got %v, want ErrNotFound", err)
	}

	tel := domain.Telemetry{
		RobotID: "r2", Vendor: "alpha",
		Pose:    domain.Pose{X: 1.5, Y: -2, Theta: 0.3},
		Battery: 87.5, Status: domain.RobotMoving, At: at,
	}
	if err := s.ApplyTelemetry(ctx, tel); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, "r2")
	if err != nil {
		t.Fatal(err)
	}
	want := domain.Robot{ID: "r2", Vendor: "alpha", Pose: tel.Pose, Battery: 87.5, Status: domain.RobotMoving, LastSeen: at, Present: true}
	if !got.LastSeen.Equal(want.LastSeen) {
		t.Errorf("last seen: got %v, want %v", got.LastSeen, want.LastSeen)
	}
	got.LastSeen = want.LastSeen
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}

	// The last-will marks the robot absent, and later telemetry must not
	// silently mark it present again: only a presence message does that.
	if err := s.SetPresence(ctx, "alpha", "r2", false); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyTelemetry(ctx, tel); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(ctx, "r2"); got.Present {
		t.Error("telemetry overrode an explicit offline presence")
	}

	// Presence may arrive before any telemetry.
	if err := s.SetPresence(ctx, "bravo", "r1", true); err != nil {
		t.Fatal(err)
	}
	list, err := s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != "r1" || list[1].ID != "r2" {
		t.Errorf("list should be sorted by id, got %+v", list)
	}
}
