package state

import (
	"context"
	"sort"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Ahngbeom/fleet-control/internal/domain"
)

const (
	robotSetKey    = "fleet:robots"
	robotKeyPrefix = "fleet:robot:"
)

// Redis stores one hash per robot plus a set of known ids, so listing the
// fleet never needs KEYS or SCAN.
type Redis struct {
	rdb *redis.Client
}

func NewRedis(rdb *redis.Client) *Redis {
	return &Redis{rdb: rdb}
}

func (s *Redis) ApplyTelemetry(ctx context.Context, t domain.Telemetry) error {
	key := robotKeyPrefix + t.RobotID
	pipe := s.rdb.TxPipeline()
	pipe.HSet(ctx, key,
		"vendor", t.Vendor,
		"x", t.Pose.X,
		"y", t.Pose.Y,
		"theta", t.Pose.Theta,
		"battery", t.Battery,
		"status", string(t.Status),
		"last_seen", t.At.UnixMilli(),
	)
	pipe.HSetNX(ctx, key, "present", "1")
	pipe.SAdd(ctx, robotSetKey, t.RobotID)
	_, err := pipe.Exec(ctx)
	return err
}

func (s *Redis) SetPresence(ctx context.Context, vendor, robotID string, present bool) error {
	v := "0"
	if present {
		v = "1"
	}
	pipe := s.rdb.TxPipeline()
	pipe.HSet(ctx, robotKeyPrefix+robotID, "vendor", vendor, "present", v)
	pipe.SAdd(ctx, robotSetKey, robotID)
	_, err := pipe.Exec(ctx)
	return err
}

func (s *Redis) Get(ctx context.Context, robotID string) (domain.Robot, error) {
	fields, err := s.rdb.HGetAll(ctx, robotKeyPrefix+robotID).Result()
	if err != nil {
		return domain.Robot{}, err
	}
	if len(fields) == 0 {
		return domain.Robot{}, domain.ErrNotFound
	}
	return robotFromHash(robotID, fields), nil
}

func (s *Redis) List(ctx context.Context) ([]domain.Robot, error) {
	ids, err := s.rdb.SMembers(ctx, robotSetKey).Result()
	if err != nil {
		return nil, err
	}
	sort.Strings(ids)
	pipe := s.rdb.Pipeline()
	cmds := make([]*redis.MapStringStringCmd, len(ids))
	for i, id := range ids {
		cmds[i] = pipe.HGetAll(ctx, robotKeyPrefix+id)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, err
	}
	out := make([]domain.Robot, 0, len(ids))
	for i, id := range ids {
		if fields := cmds[i].Val(); len(fields) > 0 {
			out = append(out, robotFromHash(id, fields))
		}
	}
	return out, nil
}

func robotFromHash(id string, f map[string]string) domain.Robot {
	num := func(k string) float64 {
		v, _ := strconv.ParseFloat(f[k], 64)
		return v
	}
	r := domain.Robot{
		ID:      id,
		Vendor:  f["vendor"],
		Pose:    domain.Pose{X: num("x"), Y: num("y"), Theta: num("theta")},
		Battery: num("battery"),
		Status:  domain.RobotStatus(f["status"]),
		Present: f["present"] == "1",
	}
	if ms, err := strconv.ParseInt(f["last_seen"], 10, 64); err == nil {
		r.LastSeen = time.UnixMilli(ms)
	}
	return r
}
