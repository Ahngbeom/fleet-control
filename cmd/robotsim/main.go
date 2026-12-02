// robotsim runs a fleet of simulated robots against a fleetd server.
package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/Ahngbeom/fleet-control/internal/sim"
)

// robotToken mirrors auth.Authenticator.RobotToken. A real robot would be
// handed its token at provisioning; the simulator derives it from the secret.
func robotToken(secret, robotID string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("robot:" + robotID))
	return hex.EncodeToString(mac.Sum(nil))
}

func main() {
	n := flag.Int("n", 10, "number of robots")
	brokerURL := flag.String("broker", "tcp://localhost:1883", "MQTT broker URL")
	grpcAddr := flag.String("grpc", "localhost:9090", "fleetd gRPC address")
	interval := flag.Duration("interval", time.Second, "telemetry interval")
	speed := flag.Float64("speed", 1.0, "speed in m/s")
	prefix := flag.String("prefix", "sim", "robot id prefix")
	flag.Parse()

	secret := os.Getenv("FLEET_JWT_SECRET")
	if secret == "" {
		log.Fatal("FLEET_JWT_SECRET is required to derive robot tokens")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var wg sync.WaitGroup
	for i := range *n {
		vendor := "alpha"
		if i%2 == 1 {
			vendor = "bravo"
		}
		id := fmt.Sprintf("%s-%s-%03d", *prefix, vendor, i)
		r := sim.New(sim.Config{
			ID: id, Vendor: vendor, Token: robotToken(secret, id),
			BrokerURL: *brokerURL, GRPCAddr: *grpcAddr,
			Speed: *speed, Interval: *interval,
			StartX: rand.Float64() * 50, StartY: rand.Float64() * 50,
		})
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := r.Run(ctx); err != nil {
				log.Print(err)
			}
		}()
	}
	log.Printf("%d robots running against %s and %s", *n, *brokerURL, *grpcAddr)
	wg.Wait()
}
