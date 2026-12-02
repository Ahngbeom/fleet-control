// Package topic defines the MQTT topic layout shared by the server and robots.
//
//	fleet/v1/{vendor}/{robot_id}/telemetry   QoS 0, not retained
//	fleet/v1/{vendor}/{robot_id}/presence    QoS 1, retained, also the last-will
package topic

import (
	"fmt"
	"strings"
)

const (
	KindTelemetry = "telemetry"
	KindPresence  = "presence"

	PresenceOnline  = "online"
	PresenceOffline = "offline"

	SubscribeTelemetry = "fleet/v1/+/+/telemetry"
	SubscribePresence  = "fleet/v1/+/+/presence"
)

func Telemetry(vendor, robotID string) string {
	return fmt.Sprintf("fleet/v1/%s/%s/%s", vendor, robotID, KindTelemetry)
}

func Presence(vendor, robotID string) string {
	return fmt.Sprintf("fleet/v1/%s/%s/%s", vendor, robotID, KindPresence)
}

// Parse splits a topic into its parts and rejects anything outside the layout.
func Parse(t string) (vendor, robotID, kind string, ok bool) {
	parts := strings.Split(t, "/")
	if len(parts) != 5 || parts[0] != "fleet" || parts[1] != "v1" || parts[2] == "" || parts[3] == "" {
		return "", "", "", false
	}
	if parts[4] != KindTelemetry && parts[4] != KindPresence {
		return "", "", "", false
	}
	return parts[2], parts[3], parts[4], true
}
