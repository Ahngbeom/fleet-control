// Package ingest receives robot telemetry and presence over MQTT.
package ingest

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/Ahngbeom/fleet-control/internal/adapter"
	"github.com/Ahngbeom/fleet-control/internal/obs"
	"github.com/Ahngbeom/fleet-control/internal/state"
	"github.com/Ahngbeom/fleet-control/internal/topic"
)

type Ingester struct {
	decoders *adapter.Registry
	robots   state.Store
	metrics  *obs.Metrics
	log      *slog.Logger
	now      func() time.Time
}

func New(decoders *adapter.Registry, robots state.Store, metrics *obs.Metrics, log *slog.Logger) *Ingester {
	return &Ingester{decoders: decoders, robots: robots, metrics: metrics, log: log, now: time.Now}
}

// Handle processes one MQTT message. A bad message is counted and dropped:
// one misbehaving robot must not stop the others from being ingested.
func (i *Ingester) Handle(ctx context.Context, topicName string, payload []byte) {
	vendor, robotID, kind, ok := topic.Parse(topicName)
	if !ok {
		i.reject("bad_topic", "topic", topicName)
		return
	}
	switch kind {
	case topic.KindPresence:
		present := string(payload) == topic.PresenceOnline
		if !present && string(payload) != topic.PresenceOffline {
			i.reject("bad_presence", "robot_id", robotID)
			return
		}
		if err := i.robots.SetPresence(ctx, vendor, robotID, present); err != nil {
			i.reject("store_error", "robot_id", robotID, "err", err)
		}
	case topic.KindTelemetry:
		t, err := i.decoders.Decode(vendor, robotID, payload, i.now())
		if err != nil {
			i.reject("decode_error", "robot_id", robotID, "err", err)
			return
		}
		if err := i.robots.ApplyTelemetry(ctx, t); err != nil {
			i.reject("store_error", "robot_id", robotID, "err", err)
			return
		}
		i.metrics.TelemetryReceived.WithLabelValues(vendor).Inc()
	}
}

func (i *Ingester) reject(reason string, attrs ...any) {
	i.metrics.TelemetryRejected.WithLabelValues(reason).Inc()
	i.log.Warn("mqtt message dropped", append([]any{"reason", reason}, attrs...)...)
}

// Connect subscribes to the fleet topics and keeps the subscription across
// broker reconnects. The returned client must be disconnected by the caller.
func (i *Ingester) Connect(ctx context.Context, brokerURL, clientID string) (mqtt.Client, error) {
	handler := func(_ mqtt.Client, msg mqtt.Message) {
		i.Handle(ctx, msg.Topic(), msg.Payload())
	}
	opts := mqtt.NewClientOptions().
		AddBroker(brokerURL).
		SetClientID(clientID).
		SetAutoReconnect(true).
		SetConnectRetry(true).
		SetConnectRetryInterval(2 * time.Second).
		// Messages are handled in arrival order. Handling them concurrently
		// would let an older report overwrite a newer one for the same robot.
		SetOrderMatters(true).
		SetConnectionLostHandler(func(_ mqtt.Client, err error) {
			i.log.Warn("mqtt connection lost", "err", err)
		}).
		// Subscribing here, not after Connect returns, is what restores the
		// subscription after a reconnect. The retained presence messages are
		// redelivered on subscribe, so a restarted server relearns who is online.
		SetOnConnectHandler(func(c mqtt.Client) {
			filters := map[string]byte{topic.SubscribeTelemetry: 0, topic.SubscribePresence: 1}
			if token := c.SubscribeMultiple(filters, handler); token.Wait() && token.Error() != nil {
				i.log.Error("mqtt subscribe", "err", token.Error())
				return
			}
			i.log.Info("mqtt subscribed", "broker", brokerURL)
		})
	client := mqtt.NewClient(opts)
	token := client.Connect()
	if !token.WaitTimeout(10 * time.Second) {
		return nil, fmt.Errorf("mqtt connect to %s: timed out", brokerURL)
	}
	if err := token.Error(); err != nil {
		return nil, fmt.Errorf("mqtt connect to %s: %w", brokerURL, err)
	}
	return client, nil
}
