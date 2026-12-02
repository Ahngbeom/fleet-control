// Package broker runs an in-process MQTT broker. It exists for tests and for
// trying the server without installing anything; it accepts every client, so
// it is not for production.
package broker

import (
	"io"
	"log/slog"
	"net"

	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"
)

type Broker struct {
	server *mqtt.Server
	// URL is what clients connect to, e.g. tcp://127.0.0.1:51234.
	URL string
}

// Start listens on addr. Use "127.0.0.1:0" to let the OS pick a free port.
func Start(addr string) (*Broker, error) {
	server := mqtt.New(&mqtt.Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err := server.AddHook(new(auth.AllowHook), nil); err != nil {
		return nil, err
	}
	tcp := listeners.NewTCP(listeners.Config{ID: "tcp", Address: addr})
	if err := server.AddListener(tcp); err != nil {
		return nil, err
	}
	if err := server.Serve(); err != nil {
		return nil, err
	}
	_, port, err := net.SplitHostPort(tcp.Address())
	if err != nil {
		return nil, err
	}
	return &Broker{server: server, URL: "tcp://127.0.0.1:" + port}, nil
}

func (b *Broker) Close() { b.server.Close() }
