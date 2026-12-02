package adapter

import (
	"math"
	"testing"
	"time"

	"github.com/Ahngbeom/fleet-control/internal/domain"
)

func TestVendorsDecodeToTheSameDomainValue(t *testing.T) {
	at := time.Unix(1700000000, 0)
	reg := DefaultRegistry()

	alpha, err := reg.Decode("alpha", "r1", []byte(`{"pos":{"x":1.5,"y":2.0,"yaw":0.3},"battery":87.5,"state":"moving"}`), at)
	if err != nil {
		t.Fatal(err)
	}
	bravo, err := reg.Decode("bravo", "r1", []byte(`{"x_mm":1500,"y_mm":2000,"heading_deg":17.188733853924695,"soc":0.875,"mode":2}`), at)
	if err != nil {
		t.Fatal(err)
	}

	if alpha.Pose.X != bravo.Pose.X || alpha.Pose.Y != bravo.Pose.Y {
		t.Errorf("position differs: alpha %+v, bravo %+v", alpha.Pose, bravo.Pose)
	}
	if math.Abs(alpha.Pose.Theta-bravo.Pose.Theta) > 1e-9 {
		t.Errorf("heading differs: alpha %v, bravo %v", alpha.Pose.Theta, bravo.Pose.Theta)
	}
	if alpha.Battery != 87.5 || bravo.Battery != 87.5 {
		t.Errorf("battery: alpha %v, bravo %v, want 87.5", alpha.Battery, bravo.Battery)
	}
	if alpha.Status != domain.RobotMoving || bravo.Status != domain.RobotMoving {
		t.Errorf("status: alpha %v, bravo %v", alpha.Status, bravo.Status)
	}
}

func TestDecodeRejectsBadInput(t *testing.T) {
	at := time.Unix(1700000000, 0)
	reg := DefaultRegistry()
	cases := []struct {
		name, vendor, payload string
	}{
		{"unknown vendor", "gamma", `{}`},
		{"malformed json", "alpha", `{"pos":`},
		{"unknown alpha state", "alpha", `{"battery":50,"state":"dancing"}`},
		{"unknown bravo mode", "bravo", `{"soc":0.5,"mode":9}`},
		{"battery out of range", "bravo", `{"soc":87.5,"mode":1}`},
	}
	for _, c := range cases {
		if _, err := reg.Decode(c.vendor, "r1", []byte(c.payload), at); err == nil {
			t.Errorf("%s: expected an error", c.name)
		}
	}
}
