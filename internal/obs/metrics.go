// Package obs holds the Prometheus metrics.
package obs

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type Metrics struct {
	registry *prometheus.Registry

	TelemetryReceived *prometheus.CounterVec
	TelemetryRejected *prometheus.CounterVec
	LinkedRobots      prometheus.Gauge
	MissionStatus     *prometheus.CounterVec
	HTTPDuration      *prometheus.HistogramVec
}

func New() *Metrics {
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		TelemetryReceived: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "fleet_telemetry_received_total", Help: "Telemetry messages decoded and stored.",
		}, []string{"vendor"}),
		TelemetryRejected: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "fleet_telemetry_rejected_total", Help: "MQTT messages dropped, by reason.",
		}, []string{"reason"}),
		LinkedRobots: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "fleet_linked_robots", Help: "Robots with an open command stream.",
		}),
		MissionStatus: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "fleet_mission_transitions_total", Help: "Mission status changes, by the status entered.",
		}, []string{"status"}),
		HTTPDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "fleet_http_request_duration_seconds", Help: "REST request duration.",
			Buckets: prometheus.DefBuckets,
		}, []string{"route", "code"}),
	}
	m.registry.MustRegister(
		m.TelemetryReceived, m.TelemetryRejected, m.LinkedRobots, m.MissionStatus, m.HTTPDuration,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	return m
}

func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}
