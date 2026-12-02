package domain

import (
	"testing"
	"time"
)

func TestMissionTransitions(t *testing.T) {
	cases := []struct {
		from, to MissionStatus
		want     bool
	}{
		{MissionPending, MissionDispatched, true},
		{MissionDispatched, MissionPending, true},
		{MissionDispatched, MissionAccepted, true},
		{MissionAccepted, MissionCompleted, true},
		{MissionInProgress, MissionCanceled, true},
		{MissionPending, MissionCompleted, false},
		{MissionCompleted, MissionCanceled, false},
		{MissionCanceled, MissionPending, false},
		{MissionRejected, MissionDispatched, false},
	}
	for _, c := range cases {
		if got := c.from.CanMoveTo(c.to); got != c.want {
			t.Errorf("%s -> %s: got %v, want %v", c.from, c.to, got, c.want)
		}
	}
}

func TestTerminalStatusesAreExactlyTheOnesWithoutTransitions(t *testing.T) {
	active := map[MissionStatus]bool{}
	for _, s := range ActiveStatuses() {
		active[s] = true
		if s.Terminal() {
			t.Errorf("%s is listed active but is terminal", s)
		}
	}
	for _, s := range []MissionStatus{MissionCompleted, MissionFailed, MissionRejected, MissionCanceled} {
		if !s.Terminal() || active[s] {
			t.Errorf("%s should be terminal", s)
		}
	}
}

func TestResolveOnline(t *testing.T) {
	now := time.Unix(1000, 0)
	cases := []struct {
		name    string
		present bool
		age     time.Duration
		want    bool
	}{
		{"fresh and present", true, time.Second, true},
		{"present but silent", true, time.Minute, false},
		{"last-will fired", false, time.Second, false},
	}
	for _, c := range cases {
		r := Robot{Present: c.present, LastSeen: now.Add(-c.age)}
		r.ResolveOnline(now, 10*time.Second)
		if r.Online != c.want {
			t.Errorf("%s: got %v, want %v", c.name, r.Online, c.want)
		}
	}
}
