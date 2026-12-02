CREATE TABLE IF NOT EXISTS missions (
    id          uuid PRIMARY KEY,
    robot_id    text             NOT NULL,
    target_x    double precision NOT NULL,
    target_y    double precision NOT NULL,
    status      text             NOT NULL,
    detail      text             NOT NULL DEFAULT '',
    created_by  text             NOT NULL,
    created_at  timestamptz      NOT NULL,
    updated_at  timestamptz      NOT NULL,
    CONSTRAINT missions_status_known CHECK (status IN (
        'PENDING', 'DISPATCHED', 'ACCEPTED', 'IN_PROGRESS',
        'COMPLETED', 'FAILED', 'REJECTED', 'CANCELED'))
);

-- One active mission per robot, enforced by the database rather than by a
-- read-then-insert in the application.
CREATE UNIQUE INDEX IF NOT EXISTS missions_one_active_per_robot
    ON missions (robot_id)
    WHERE status IN ('PENDING', 'DISPATCHED', 'ACCEPTED', 'IN_PROGRESS');

CREATE INDEX IF NOT EXISTS missions_robot_created
    ON missions (robot_id, created_at DESC);

CREATE TABLE IF NOT EXISTS mission_events (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    mission_id  uuid        NOT NULL REFERENCES missions (id),
    from_status text,
    to_status   text        NOT NULL,
    detail      text        NOT NULL DEFAULT '',
    at          timestamptz NOT NULL
);

CREATE INDEX IF NOT EXISTS mission_events_mission
    ON mission_events (mission_id, id);
