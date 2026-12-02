// Package adapter turns each vendor's telemetry payload into domain.Telemetry.
// Adding a vendor means adding one Decoder here; ingest, storage and the API
// do not change.
package adapter

import (
	"fmt"
	"time"

	"github.com/Ahngbeom/fleet-control/internal/domain"
)

type Decoder interface {
	Vendor() string
	// Decode never trusts the payload for identity: robotID comes from the
	// topic, which the broker's ACL can restrict per client.
	Decode(robotID string, payload []byte, receivedAt time.Time) (domain.Telemetry, error)
}

type Registry struct {
	byVendor map[string]Decoder
}

func NewRegistry(decoders ...Decoder) *Registry {
	r := &Registry{byVendor: make(map[string]Decoder, len(decoders))}
	for _, d := range decoders {
		r.byVendor[d.Vendor()] = d
	}
	return r
}

func DefaultRegistry() *Registry {
	return NewRegistry(Alpha{}, Bravo{})
}

func (r *Registry) Decode(vendor, robotID string, payload []byte, receivedAt time.Time) (domain.Telemetry, error) {
	d, ok := r.byVendor[vendor]
	if !ok {
		return domain.Telemetry{}, fmt.Errorf("unknown vendor %q", vendor)
	}
	t, err := d.Decode(robotID, payload, receivedAt)
	if err != nil {
		return domain.Telemetry{}, fmt.Errorf("decode %s payload: %w", vendor, err)
	}
	if t.Battery < 0 || t.Battery > 100 {
		return domain.Telemetry{}, fmt.Errorf("decode %s payload: battery %.1f out of range", vendor, t.Battery)
	}
	return t, nil
}
