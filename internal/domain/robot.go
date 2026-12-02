// Package domain holds the vendor-neutral model. Nothing here imports MQTT,
// gRPC, Redis or SQL: adapters translate into these types at the edge.
package domain

import "time"

type RobotStatus string

const (
	RobotIdle     RobotStatus = "IDLE"
	RobotMoving   RobotStatus = "MOVING"
	RobotCharging RobotStatus = "CHARGING"
	RobotError    RobotStatus = "ERROR"
)

// Pose is in metres and radians, whatever unit the vendor reports in.
type Pose struct {
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	Theta float64 `json:"theta"`
}

// Telemetry is one decoded report from a robot.
type Telemetry struct {
	RobotID string
	Vendor  string
	Pose    Pose
	// Battery is a percentage, 0 to 100.
	Battery float64
	Status  RobotStatus
	At      time.Time
}

// Robot is the latest known state of one robot.
type Robot struct {
	ID       string      `json:"id"`
	Vendor   string      `json:"vendor"`
	Pose     Pose        `json:"pose"`
	Battery  float64     `json:"battery"`
	Status   RobotStatus `json:"status"`
	LastSeen time.Time   `json:"last_seen"`
	// Present is what the broker last told us: false once the robot's
	// last-will message fires.
	Present bool `json:"-"`
	Online  bool `json:"online"`
}

// ResolveOnline decides whether a robot counts as online. The broker's
// last-will covers a dropped connection; staleness covers a robot that is
// still connected but has stopped reporting.
func (r *Robot) ResolveOnline(now time.Time, staleAfter time.Duration) {
	r.Online = r.Present && now.Sub(r.LastSeen) <= staleAfter
}
