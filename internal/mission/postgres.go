package mission

import (
	"context"
	_ "embed"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Ahngbeom/fleet-control/internal/domain"
)

//go:embed schema.sql
var schema string

type Postgres struct {
	pool *pgxpool.Pool
}

func NewPostgres(ctx context.Context, pool *pgxpool.Pool) (*Postgres, error) {
	if _, err := pool.Exec(ctx, schema); err != nil {
		return nil, err
	}
	return &Postgres{pool: pool}, nil
}

const missionColumns = `id::text, robot_id, target_x, target_y, status, detail, created_by, created_at, updated_at`

func scanMission(row pgx.Row) (domain.Mission, error) {
	var m domain.Mission
	err := row.Scan(&m.ID, &m.RobotID, &m.TargetX, &m.TargetY, &m.Status, &m.Detail, &m.CreatedBy, &m.CreatedAt, &m.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Mission{}, domain.ErrNotFound
	}
	return m, err
}

func (s *Postgres) Create(ctx context.Context, m domain.Mission) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	_, err = tx.Exec(ctx,
		`INSERT INTO missions (id, robot_id, target_x, target_y, status, detail, created_by, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8)`,
		m.ID, m.RobotID, m.TargetX, m.TargetY, m.Status, m.Detail, m.CreatedBy, m.CreatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "missions_one_active_per_robot" {
		return domain.ErrRobotBusy
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO mission_events (mission_id, to_status, at) VALUES ($1, $2, $3)`,
		m.ID, m.Status, m.CreatedAt); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Postgres) Get(ctx context.Context, id string) (domain.Mission, error) {
	return scanMission(s.pool.QueryRow(ctx, `SELECT `+missionColumns+` FROM missions WHERE id = $1`, id))
}

func (s *Postgres) ActiveForRobot(ctx context.Context, robotID string) (domain.Mission, error) {
	return scanMission(s.pool.QueryRow(ctx,
		`SELECT `+missionColumns+` FROM missions WHERE robot_id = $1 AND status = ANY($2)`,
		robotID, domain.ActiveStatuses()))
}

func (s *Postgres) ListByRobot(ctx context.Context, robotID string, limit int) ([]domain.Mission, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+missionColumns+` FROM missions WHERE robot_id = $1 ORDER BY created_at DESC LIMIT $2`,
		robotID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Mission
	for rows.Next() {
		m, err := scanMission(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Postgres) Transition(ctx context.Context, id string, to domain.MissionStatus, detail string, at time.Time) (domain.Mission, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Mission{}, err
	}
	defer tx.Rollback(ctx)

	// The old status is read by the same statement that changes it, so the
	// history row cannot record a status another transaction already replaced.
	var from domain.MissionStatus
	m, err := func() (domain.Mission, error) {
		var m domain.Mission
		err := tx.QueryRow(ctx,
			`UPDATE missions AS m SET status = $2, detail = $3, updated_at = $4
			   FROM (SELECT id, status FROM missions WHERE id = $1 FOR UPDATE) AS old
			  WHERE m.id = old.id AND old.status = ANY($5)
			  RETURNING old.status, m.id::text, m.robot_id, m.target_x, m.target_y, m.status, m.detail, m.created_by, m.created_at, m.updated_at`,
			id, to, detail, at, domain.SourcesOf(to)).
			Scan(&from, &m.ID, &m.RobotID, &m.TargetX, &m.TargetY, &m.Status, &m.Detail, &m.CreatedBy, &m.CreatedAt, &m.UpdatedAt)
		return m, err
	}()
	if errors.Is(err, pgx.ErrNoRows) {
		current, getErr := scanMission(tx.QueryRow(ctx, `SELECT `+missionColumns+` FROM missions WHERE id = $1`, id))
		if getErr != nil {
			return domain.Mission{}, getErr
		}
		return domain.Mission{}, domain.TransitionError(current.Status, to)
	}
	if err != nil {
		return domain.Mission{}, err
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO mission_events (mission_id, from_status, to_status, detail, at) VALUES ($1, $2, $3, $4, $5)`,
		id, from, to, detail, at); err != nil {
		return domain.Mission{}, err
	}
	return m, tx.Commit(ctx)
}

func (s *Postgres) History(ctx context.Context, id string) ([]domain.MissionEvent, error) {
	if _, err := s.Get(ctx, id); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT mission_id::text, coalesce(from_status, ''), to_status, detail, at
		   FROM mission_events WHERE mission_id = $1 ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.MissionEvent
	for rows.Next() {
		var e domain.MissionEvent
		if err := rows.Scan(&e.MissionID, &e.From, &e.To, &e.Detail, &e.At); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
