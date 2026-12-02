package domain

import (
	"errors"
	"fmt"
	"time"
)

type MissionStatus string

const (
	MissionPending    MissionStatus = "PENDING"
	MissionDispatched MissionStatus = "DISPATCHED"
	MissionAccepted   MissionStatus = "ACCEPTED"
	MissionInProgress MissionStatus = "IN_PROGRESS"
	MissionCompleted  MissionStatus = "COMPLETED"
	MissionFailed     MissionStatus = "FAILED"
	MissionRejected   MissionStatus = "REJECTED"
	MissionCanceled   MissionStatus = "CANCELED"
)

type Mission struct {
	ID        string        `json:"id"`
	RobotID   string        `json:"robot_id"`
	TargetX   float64       `json:"target_x"`
	TargetY   float64       `json:"target_y"`
	Status    MissionStatus `json:"status"`
	Detail    string        `json:"detail,omitempty"`
	CreatedBy string        `json:"created_by"`
	CreatedAt time.Time     `json:"created_at"`
	UpdatedAt time.Time     `json:"updated_at"`
}

var (
	ErrNotFound          = errors.New("not found")
	ErrRobotBusy         = errors.New("robot already has an active mission")
	ErrInvalidTransition = errors.New("invalid mission status transition")
)

// transitions lists every allowed move. DISPATCHED may fall back to PENDING:
// that is what happens when the command stream drops before the robot acks,
// and it is what lets the mission be sent again on reconnect.
var transitions = map[MissionStatus][]MissionStatus{
	MissionPending:    {MissionDispatched, MissionCanceled},
	MissionDispatched: {MissionAccepted, MissionRejected, MissionPending, MissionCanceled},
	MissionAccepted:   {MissionInProgress, MissionCompleted, MissionFailed, MissionCanceled},
	MissionInProgress: {MissionCompleted, MissionFailed, MissionCanceled},
}

func (s MissionStatus) Terminal() bool {
	_, open := transitions[s]
	return !open
}

func (s MissionStatus) CanMoveTo(next MissionStatus) bool {
	for _, allowed := range transitions[s] {
		if allowed == next {
			return true
		}
	}
	return false
}

// ActiveStatuses are the non-terminal ones. A robot holds at most one mission
// in these states.
func ActiveStatuses() []MissionStatus {
	return []MissionStatus{MissionPending, MissionDispatched, MissionAccepted, MissionInProgress}
}

// SourcesOf returns the statuses a mission may be in just before it moves to
// next. Stores use it to make the check and the update one atomic step.
func SourcesOf(next MissionStatus) []MissionStatus {
	var out []MissionStatus
	for _, from := range ActiveStatuses() {
		if from.CanMoveTo(next) {
			out = append(out, from)
		}
	}
	return out
}

type MissionEvent struct {
	MissionID string        `json:"mission_id"`
	From      MissionStatus `json:"from,omitempty"`
	To        MissionStatus `json:"to"`
	Detail    string        `json:"detail,omitempty"`
	At        time.Time     `json:"at"`
}

func TransitionError(from, to MissionStatus) error {
	return fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, from, to)
}
