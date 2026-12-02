package ingest

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/Ahngbeom/fleet-control/internal/adapter"
	"github.com/Ahngbeom/fleet-control/internal/domain"
	"github.com/Ahngbeom/fleet-control/internal/obs"
	"github.com/Ahngbeom/fleet-control/internal/state"
)

func newIngester() (*Ingester, *state.Memory, *obs.Metrics) {
	store, metrics := state.NewMemory(), obs.New()
	i := New(adapter.DefaultRegistry(), store, metrics, slog.New(slog.NewTextHandler(io.Discard, nil)))
	i.now = func() time.Time { return time.Unix(1700000000, 0) }
	return i, store, metrics
}

func TestHandleStoresTelemetryFromBothVendors(t *testing.T) {
	i, store, metrics := newIngester()
	ctx := context.Background()

	i.Handle(ctx, "fleet/v1/alpha/a1/telemetry", []byte(`{"pos":{"x":1,"y":2,"yaw":0},"battery":90,"state":"idle"}`))
	i.Handle(ctx, "fleet/v1/bravo/b1/telemetry", []byte(`{"x_mm":1000,"y_mm":2000,"heading_deg":0,"soc":0.9,"mode":1}`))

	a, _ := store.Get(ctx, "a1")
	b, _ := store.Get(ctx, "b1")
	if a.Pose != b.Pose || a.Battery != b.Battery || a.Status != domain.RobotIdle || b.Status != domain.RobotIdle {
		t.Errorf("vendors should normalise to the same state: %+v vs %+v", a, b)
	}
	if got := testutil.ToFloat64(metrics.TelemetryReceived.WithLabelValues("bravo")); got != 1 {
		t.Errorf("bravo received counter: %v", got)
	}
}

func TestHandleDropsBadMessagesWithoutStoringThem(t *testing.T) {
	i, store, metrics := newIngester()
	ctx := context.Background()

	i.Handle(ctx, "fleet/v1/alpha/a1/telemetry", []byte(`not json`))
	i.Handle(ctx, "fleet/v1/gamma/g1/telemetry", []byte(`{}`))
	i.Handle(ctx, "somewhere/else", []byte(`{}`))
	i.Handle(ctx, "fleet/v1/alpha/a1/presence", []byte(`maybe`))

	if list, _ := store.List(ctx); len(list) != 0 {
		t.Errorf("bad messages created robots: %+v", list)
	}
	for reason, want := range map[string]float64{"decode_error": 2, "bad_topic": 1, "bad_presence": 1} {
		if got := testutil.ToFloat64(metrics.TelemetryRejected.WithLabelValues(reason)); got != want {
			t.Errorf("rejected{%s}: got %v, want %v", reason, got, want)
		}
	}
}

func TestPresenceFollowsTheLastWill(t *testing.T) {
	i, store, _ := newIngester()
	ctx := context.Background()

	i.Handle(ctx, "fleet/v1/alpha/a1/presence", []byte("online"))
	if r, _ := store.Get(ctx, "a1"); !r.Present {
		t.Fatal("online presence not recorded")
	}
	i.Handle(ctx, "fleet/v1/alpha/a1/presence", []byte("offline"))
	if r, _ := store.Get(ctx, "a1"); r.Present {
		t.Fatal("offline presence not recorded")
	}
}
