package adapter

import (
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/Ahngbeom/fleet-control/internal/domain"
)

// Bravo reports millimetres, degrees, a 0-1 state of charge and a numeric
// mode code.
//
//	{"x_mm":1500,"y_mm":2000,"heading_deg":17.2,"soc":0.875,"mode":2}
type Bravo struct{}

func (Bravo) Vendor() string { return "bravo" }

type BravoPayload struct {
	XMM        float64 `json:"x_mm"`
	YMM        float64 `json:"y_mm"`
	HeadingDeg float64 `json:"heading_deg"`
	SOC        float64 `json:"soc"`
	Mode       int     `json:"mode"`
}

const (
	BravoModeIdle = iota + 1
	BravoModeMoving
	BravoModeCharging
	BravoModeFault
)

func (Bravo) Decode(robotID string, payload []byte, receivedAt time.Time) (domain.Telemetry, error) {
	var p BravoPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return domain.Telemetry{}, err
	}
	status, ok := map[int]domain.RobotStatus{
		BravoModeIdle:     domain.RobotIdle,
		BravoModeMoving:   domain.RobotMoving,
		BravoModeCharging: domain.RobotCharging,
		BravoModeFault:    domain.RobotError,
	}[p.Mode]
	if !ok {
		return domain.Telemetry{}, fmt.Errorf("unknown mode %d", p.Mode)
	}
	return domain.Telemetry{
		RobotID: robotID,
		Vendor:  "bravo",
		Pose: domain.Pose{
			X:     p.XMM / 1000,
			Y:     p.YMM / 1000,
			Theta: p.HeadingDeg * math.Pi / 180,
		},
		Battery: p.SOC * 100,
		Status:  status,
		At:      receivedAt,
	}, nil
}
