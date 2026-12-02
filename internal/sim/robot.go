// Package sim is a simulated robot. It speaks the same MQTT and gRPC
// protocols a real one would, in one of the two vendor payload formats.
package sim

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	fleetv1 "github.com/Ahngbeom/fleet-control/gen/fleet/v1"
	"github.com/Ahngbeom/fleet-control/internal/adapter"
	"github.com/Ahngbeom/fleet-control/internal/topic"
)

type Config struct {
	ID        string
	Vendor    string // "alpha" or "bravo"
	Token     string
	BrokerURL string
	GRPCAddr  string
	// Speed is in metres per second.
	Speed    float64
	Interval time.Duration
	StartX   float64
	StartY   float64
}

type Robot struct {
	cfg Config

	mu        sync.Mutex
	x, y      float64
	theta     float64
	battery   float64
	missionID string
	targetX   float64
	targetY   float64

	events chan *fleetv1.RobotMessage
}

func New(cfg Config) *Robot {
	return &Robot{cfg: cfg, x: cfg.StartX, y: cfg.StartY, battery: 100, events: make(chan *fleetv1.RobotMessage, 16)}
}

// Run blocks until ctx is canceled. It returns an error only if the robot
// could not connect to the broker at all.
func (r *Robot) Run(ctx context.Context) error {
	presence := topic.Presence(r.cfg.Vendor, r.cfg.ID)
	opts := mqtt.NewClientOptions().
		AddBroker(r.cfg.BrokerURL).
		SetClientID("robot-"+r.cfg.ID).
		SetAutoReconnect(true).
		SetWill(presence, topic.PresenceOffline, 1, true).
		SetOnConnectHandler(func(c mqtt.Client) {
			c.Publish(presence, 1, true, topic.PresenceOnline)
		})
	client := mqtt.NewClient(opts)
	if token := client.Connect(); !token.WaitTimeout(10*time.Second) || token.Error() != nil {
		return fmt.Errorf("robot %s: mqtt connect: %v", r.cfg.ID, token.Error())
	}
	defer func() {
		// A clean shutdown does not trigger the last-will, so say it.
		client.Publish(presence, 1, true, topic.PresenceOffline).WaitTimeout(time.Second)
		client.Disconnect(100)
	}()

	go r.linkLoop(ctx)

	ticker := time.NewTicker(r.cfg.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			r.step(r.cfg.Interval)
			client.Publish(topic.Telemetry(r.cfg.Vendor, r.cfg.ID), 0, false, r.payload())
		}
	}
}

// step advances the simulation by dt and queues a COMPLETED event on arrival.
func (r *Robot) step(dt time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.missionID == "" {
		return
	}
	dx, dy := r.targetX-r.x, r.targetY-r.y
	dist := math.Hypot(dx, dy)
	travel := r.cfg.Speed * dt.Seconds()
	r.battery = math.Max(0, r.battery-0.01)
	if dist <= travel {
		r.x, r.y = r.targetX, r.targetY
		r.emit(r.missionID, fleetv1.MissionEvent_KIND_COMPLETED, "")
		r.missionID = ""
		return
	}
	r.theta = math.Atan2(dy, dx)
	r.x += dx / dist * travel
	r.y += dy / dist * travel
}

func (r *Robot) payload() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	moving := r.missionID != ""
	var v any
	if r.cfg.Vendor == "bravo" {
		p := adapter.BravoPayload{XMM: r.x * 1000, YMM: r.y * 1000, HeadingDeg: r.theta * 180 / math.Pi, SOC: r.battery / 100, Mode: adapter.BravoModeIdle}
		if moving {
			p.Mode = adapter.BravoModeMoving
		}
		v = p
	} else {
		p := adapter.AlphaPayload{Battery: r.battery, State: "idle", TS: time.Now().UnixMilli()}
		p.Pos.X, p.Pos.Y, p.Pos.Yaw = r.x, r.y, r.theta
		if moving {
			p.State = "moving"
		}
		v = p
	}
	b, _ := json.Marshal(v)
	return b
}

// emit must be called with r.mu held. Events queue here so they survive a
// dropped stream and go out after the robot links again.
func (r *Robot) emit(missionID string, kind fleetv1.MissionEvent_Kind, detail string) {
	r.queue(&fleetv1.RobotMessage{Body: &fleetv1.RobotMessage_Event{Event: &fleetv1.MissionEvent{MissionId: missionID, Kind: kind, Detail: detail}}})
}

func (r *Robot) queue(msg *fleetv1.RobotMessage) {
	select {
	case r.events <- msg:
	default:
	}
}

func (r *Robot) linkLoop(ctx context.Context) {
	for ctx.Err() == nil {
		r.linkOnce(ctx)
		select {
		case <-ctx.Done():
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (r *Robot) linkOnce(ctx context.Context) {
	conn, err := grpc.NewClient(r.cfg.GRPCAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return
	}
	defer conn.Close()

	ctx, cancel := context.WithCancel(metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+r.cfg.Token))
	defer cancel()
	stream, err := fleetv1.NewRobotLinkClient(conn).Connect(ctx)
	if err != nil {
		return
	}
	hello := &fleetv1.RobotMessage{Body: &fleetv1.RobotMessage_Hello{Hello: &fleetv1.Hello{RobotId: r.cfg.ID, Vendor: r.cfg.Vendor}}}
	if err := stream.Send(hello); err != nil {
		return
	}

	// Acks come from the receive loop and events from the simulation loop.
	// They share one queue and one sending goroutine: a stream allows a
	// single concurrent sender, and an ack must reach the server before the
	// STARTED event that follows it.
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case msg := <-r.events:
				if err := stream.Send(msg); err != nil {
					cancel()
					return
				}
			}
		}
	}()

	for {
		in, err := stream.Recv()
		if err != nil {
			return
		}
		cmd := in.GetCommand()
		if cmd == nil {
			continue
		}
		r.handle(cmd)
	}
}

func (r *Robot) handle(cmd *fleetv1.Command) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch action := cmd.GetAction().(type) {
	case *fleetv1.Command_MoveTo:
		ack := &fleetv1.CommandAck{CommandId: cmd.GetCommandId(), MissionId: cmd.GetMissionId()}
		switch {
		case r.missionID != "" && r.missionID != cmd.GetMissionId():
			ack.Reason = "busy with another mission"
		case r.battery < 5:
			ack.Reason = "battery too low"
		default:
			ack.Accepted = true
			r.missionID, r.targetX, r.targetY = cmd.GetMissionId(), action.MoveTo.GetX(), action.MoveTo.GetY()
		}
		r.queue(&fleetv1.RobotMessage{Body: &fleetv1.RobotMessage_Ack{Ack: ack}})
		if ack.Accepted {
			r.emit(r.missionID, fleetv1.MissionEvent_KIND_STARTED, "")
		}
	case *fleetv1.Command_Cancel:
		if r.missionID == cmd.GetMissionId() {
			r.emit(r.missionID, fleetv1.MissionEvent_KIND_CANCELED, "stopped on operator cancel")
			r.missionID = ""
		}
	}
}
