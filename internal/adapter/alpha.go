package adapter

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/Ahngbeom/fleet-control/internal/domain"
)

// Alpha reports metres, radians, a 0-100 battery and a lower-case state word.
//
//	{"pos":{"x":1.5,"y":2.0,"yaw":0.3},"battery":87.5,"state":"moving","ts":1700000000123}
type Alpha struct{}

func (Alpha) Vendor() string { return "alpha" }

type AlphaPayload struct {
	Pos struct {
		X   float64 `json:"x"`
		Y   float64 `json:"y"`
		Yaw float64 `json:"yaw"`
	} `json:"pos"`
	Battery float64 `json:"battery"`
	State   string  `json:"state"`
	TS      int64   `json:"ts"`
}

func (Alpha) Decode(robotID string, payload []byte, receivedAt time.Time) (domain.Telemetry, error) {
	var p AlphaPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return domain.Telemetry{}, err
	}
	status, ok := map[string]domain.RobotStatus{
		"idle":     domain.RobotIdle,
		"moving":   domain.RobotMoving,
		"charging": domain.RobotCharging,
		"error":    domain.RobotError,
	}[p.State]
	if !ok {
		return domain.Telemetry{}, fmt.Errorf("unknown state %q", p.State)
	}
	return domain.Telemetry{
		RobotID: robotID,
		Vendor:  "alpha",
		Pose:    domain.Pose{X: p.Pos.X, Y: p.Pos.Y, Theta: p.Pos.Yaw},
		Battery: p.Battery,
		Status:  status,
		At:      receivedAt,
	}, nil
}
