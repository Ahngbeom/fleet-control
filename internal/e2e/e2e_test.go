// Package e2e runs the real server wiring against simulated robots, over a
// real MQTT broker and real gRPC and HTTP listeners on loopback.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/Ahngbeom/fleet-control/internal/app"
	"github.com/Ahngbeom/fleet-control/internal/broker"
	"github.com/Ahngbeom/fleet-control/internal/sim"
	"github.com/Ahngbeom/fleet-control/internal/topic"
)

type fleet struct {
	t        *testing.T
	app      *app.App
	broker   *broker.Broker
	operator string
	viewer   string
}

func startFleet(t *testing.T) *fleet {
	t.Helper()
	b, err := broker.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)

	a, err := app.Start(context.Background(), app.Config{
		HTTPAddr: "127.0.0.1:0", GRPCAddr: "127.0.0.1:0", BrokerURL: b.URL,
		JWTSecret: "0123456789abcdef0123456789abcdef",
		Users:     "ops:ops-pw:operator,guest:guest-pw:viewer",
		TokenTTL:  time.Hour, StaleAfter: time.Second,
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Stop)

	f := &fleet{t: t, app: a, broker: b}
	f.operator = f.login("ops", "ops-pw")
	f.viewer = f.login("guest", "guest-pw")
	return f
}

// startRobot runs a simulated robot until the returned function is called.
func (f *fleet) startRobot(id, vendor string, token string) (stop func()) {
	f.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	r := sim.New(sim.Config{
		ID: id, Vendor: vendor, Token: token,
		BrokerURL: f.broker.URL, GRPCAddr: f.app.GRPCAddr,
		Speed: 20, Interval: 20 * time.Millisecond,
	})
	go func() {
		defer close(done)
		if err := r.Run(ctx); err != nil {
			f.t.Error(err)
		}
	}()
	stop = func() { cancel(); <-done }
	f.t.Cleanup(stop)
	return stop
}

func (f *fleet) call(method, path, token string, body any) (int, map[string]any) {
	f.t.Helper()
	var reader io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		reader = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, "http://"+f.app.HTTPAddr+path, reader)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (f *fleet) login(user, password string) string {
	f.t.Helper()
	code, out := f.call("POST", "/v1/auth/token", "", map[string]string{"username": user, "password": password})
	if code != http.StatusOK {
		f.t.Fatalf("login %s: %d %v", user, code, out)
	}
	return out["token"].(string)
}

func (f *fleet) robot(id string) map[string]any {
	_, out := f.call("GET", "/v1/robots/"+id, f.viewer, nil)
	return out
}

func (f *fleet) createMission(robotID string, x, y float64) (int, map[string]any) {
	return f.call("POST", "/v1/missions", f.operator, map[string]any{"robot_id": robotID, "target": map[string]float64{"x": x, "y": y}})
}

func (f *fleet) missionStatus(id string) string {
	_, out := f.call("GET", "/v1/missions/"+id, f.viewer, nil)
	m, _ := out["mission"].(map[string]any)
	s, _ := m["status"].(string)
	return s
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", what)
}

func (f *fleet) waitReady(id string) {
	f.t.Helper()
	eventually(f.t, id+" online and linked", func() bool {
		r := f.robot(id)
		return r["online"] == true && r["linked"] == true
	})
}

func TestMissionRunsToCompletionOnBothVendors(t *testing.T) {
	f := startFleet(t)
	for _, r := range [][2]string{{"a1", "alpha"}, {"b1", "bravo"}} {
		f.startRobot(r[0], r[1], f.app.Auth.RobotToken(r[0]))
	}
	for _, id := range []string{"a1", "b1"} {
		f.waitReady(id)
		code, m := f.createMission(id, 3, 4)
		if code != http.StatusCreated {
			t.Fatalf("%s: create mission: %d %v", id, code, m)
		}
		missionID := m["id"].(string)
		eventually(t, id+" mission completed", func() bool { return f.missionStatus(missionID) == "COMPLETED" })

		// The position is checked through the API, so it has made the whole
		// trip: vendor payload, MQTT, adapter, store.
		eventually(t, id+" reported at target", func() bool {
			pose := f.robot(id)["pose"].(map[string]any)
			return math.Hypot(pose["x"].(float64)-3, pose["y"].(float64)-4) < 0.01
		})

		_, detail := f.call("GET", "/v1/missions/"+missionID, f.viewer, nil)
		var steps []string
		for _, e := range detail["history"].([]any) {
			steps = append(steps, e.(map[string]any)["to"].(string))
		}
		want := "[PENDING DISPATCHED ACCEPTED IN_PROGRESS COMPLETED]"
		if got := fmt.Sprint(steps); got != want {
			t.Errorf("%s history: got %s, want %s", id, got, want)
		}
	}
}

func TestMissionWaitsForARobotThatIsNotLinkedYet(t *testing.T) {
	f := startFleet(t)

	// The robot is known from telemetry but has no command stream.
	opts := mqtt.NewClientOptions().AddBroker(f.broker.URL).SetClientID("bare-publisher")
	pub := mqtt.NewClient(opts)
	if token := pub.Connect(); token.Wait() && token.Error() != nil {
		t.Fatal(token.Error())
	}
	defer pub.Disconnect(100)
	pub.Publish(topic.Telemetry("alpha", "late"), 0, false, `{"pos":{"x":0,"y":0,"yaw":0},"battery":80,"state":"idle"}`).Wait()
	eventually(t, "robot known", func() bool { return f.robot("late")["id"] == "late" })

	code, m := f.createMission("late", 1, 1)
	if code != http.StatusCreated || m["status"] != "PENDING" {
		t.Fatalf("mission for an unlinked robot: %d %v, want 201 PENDING", code, m)
	}
	missionID := m["id"].(string)

	f.startRobot("late", "alpha", f.app.Auth.RobotToken("late"))
	eventually(t, "queued mission completed after link", func() bool { return f.missionStatus(missionID) == "COMPLETED" })
}

func TestCancelStopsTheRobotAndFreesItForTheNextMission(t *testing.T) {
	f := startFleet(t)
	f.startRobot("a1", "alpha", f.app.Auth.RobotToken("a1"))
	f.waitReady("a1")

	_, m := f.createMission("a1", 10000, 0)
	missionID := m["id"].(string)
	eventually(t, "mission in progress", func() bool { return f.missionStatus(missionID) == "IN_PROGRESS" })

	if code, busy := f.createMission("a1", 1, 1); code != http.StatusConflict {
		t.Fatalf("second mission while active: %d %v, want 409", code, busy)
	}

	if code, out := f.call("POST", "/v1/missions/"+missionID+"/cancel", f.operator, nil); code != http.StatusOK || out["status"] != "CANCELED" {
		t.Fatalf("cancel: %d %v", code, out)
	}
	eventually(t, "robot idle after cancel", func() bool { return f.robot("a1")["status"] == "IDLE" })
	if code, _ := f.call("POST", "/v1/missions/"+missionID+"/cancel", f.operator, nil); code != http.StatusConflict {
		t.Errorf("cancel twice: %d, want 409", code)
	}

	code, next := f.createMission("a1", f.robot("a1")["pose"].(map[string]any)["x"].(float64)+1, 0)
	if code != http.StatusCreated {
		t.Fatalf("mission after cancel: %d %v", code, next)
	}
	eventually(t, "next mission completed", func() bool { return f.missionStatus(next["id"].(string)) == "COMPLETED" })
}

func TestAccessControl(t *testing.T) {
	f := startFleet(t)
	f.startRobot("a1", "alpha", f.app.Auth.RobotToken("a1"))
	f.waitReady("a1")

	if code, _ := f.call("GET", "/v1/robots", "", nil); code != http.StatusUnauthorized {
		t.Errorf("no token: %d, want 401", code)
	}
	if code, _ := f.call("POST", "/v1/missions", f.viewer, map[string]any{"robot_id": "a1", "target": map[string]float64{"x": 1, "y": 1}}); code != http.StatusForbidden {
		t.Errorf("viewer creating a mission: %d, want 403", code)
	}
	if code, _ := f.call("POST", "/v1/auth/token", "", map[string]string{"username": "ops", "password": "nope"}); code != http.StatusUnauthorized {
		t.Errorf("wrong password: %d, want 401", code)
	}
	if code, _ := f.createMission("ghost", 1, 1); code != http.StatusNotFound {
		t.Errorf("mission for an unknown robot: %d, want 404", code)
	}

	// A robot presenting another robot's token reports telemetry but never
	// gets a command stream.
	f.startRobot("intruder", "bravo", f.app.Auth.RobotToken("a1"))
	eventually(t, "intruder telemetry seen", func() bool { return f.robot("intruder")["online"] == true })
	time.Sleep(300 * time.Millisecond)
	if f.robot("intruder")["linked"] != false {
		t.Error("a robot with a wrong token was linked")
	}
}

func TestRobotGoesOfflineWhenItStops(t *testing.T) {
	f := startFleet(t)
	stop := f.startRobot("b1", "bravo", f.app.Auth.RobotToken("b1"))
	f.waitReady("b1")
	stop()
	eventually(t, "robot offline and unlinked", func() bool {
		r := f.robot("b1")
		return r["online"] == false && r["linked"] == false
	})
}
