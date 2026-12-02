// Package api is the operator-facing REST API.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Ahngbeom/fleet-control/internal/auth"
	"github.com/Ahngbeom/fleet-control/internal/control"
	"github.com/Ahngbeom/fleet-control/internal/domain"
	"github.com/Ahngbeom/fleet-control/internal/obs"
	"github.com/Ahngbeom/fleet-control/internal/state"
)

type LinkStatus interface {
	Linked(robotID string) bool
}

type API struct {
	auth       *auth.Authenticator
	robots     state.Store
	missions   *control.Service
	links      LinkStatus
	metrics    *obs.Metrics
	log        *slog.Logger
	staleAfter time.Duration
	now        func() time.Time
}

func New(a *auth.Authenticator, robots state.Store, missions *control.Service, links LinkStatus,
	metrics *obs.Metrics, log *slog.Logger, staleAfter time.Duration) *API {
	return &API{auth: a, robots: robots, missions: missions, links: links, metrics: metrics, log: log, staleAfter: staleAfter, now: time.Now}
}

func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.Handle("GET /metrics", a.metrics.Handler())
	mux.HandleFunc("POST /v1/auth/token", a.login)

	mux.Handle("GET /v1/robots", a.require(auth.RoleViewer, a.listRobots))
	mux.Handle("GET /v1/robots/{id}", a.require(auth.RoleViewer, a.getRobot))
	mux.Handle("GET /v1/robots/{id}/missions", a.require(auth.RoleViewer, a.listRobotMissions))
	mux.Handle("GET /v1/missions/{id}", a.require(auth.RoleViewer, a.getMission))
	mux.Handle("POST /v1/missions", a.require(auth.RoleOperator, a.createMission))
	mux.Handle("POST /v1/missions/{id}/cancel", a.require(auth.RoleOperator, a.cancelMission))
	return a.observe(mux)
}

type statusRecorder struct {
	http.ResponseWriter
	code int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.code = code
	r.ResponseWriter.WriteHeader(code)
}

func (a *API) observe(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := a.now()
		rec := &statusRecorder{ResponseWriter: w, code: http.StatusOK}
		next.ServeHTTP(rec, r)
		// The mux pattern, not the path: a path label would create one time
		// series per robot and mission id.
		route := r.Pattern
		if route == "" {
			route = "unmatched"
		}
		elapsed := a.now().Sub(start)
		a.metrics.HTTPDuration.WithLabelValues(route, strconv.Itoa(rec.code)).Observe(elapsed.Seconds())
		if route != "GET /healthz" && route != "GET /metrics" {
			a.log.Info("http request", "route", route, "code", rec.code, "duration_ms", elapsed.Milliseconds())
		}
	})
}

type ctxKey struct{}

func (a *API) require(role auth.Role, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			writeError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "missing bearer token")
			return
		}
		claims, err := a.auth.Verify(token)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "invalid or expired token")
			return
		}
		if !claims.Role.Allows(role) {
			writeError(w, http.StatusForbidden, "FORBIDDEN", "this action needs the "+string(role)+" role")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, claims)))
	})
}

func (a *API) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	token, expires, err := a.auth.Login(req.Username, req.Password)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "wrong username or password")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": token, "expires_at": expires.UTC()})
}

type robotView struct {
	domain.Robot
	// Linked is the command stream; Online is telemetry. They fail
	// independently, so the operator sees both.
	Linked bool `json:"linked"`
}

func (a *API) view(r domain.Robot) robotView {
	r.ResolveOnline(a.now(), a.staleAfter)
	return robotView{Robot: r, Linked: a.links.Linked(r.ID)}
}

func (a *API) listRobots(w http.ResponseWriter, r *http.Request) {
	robots, err := a.robots.List(r.Context())
	if err != nil {
		a.fail(w, err)
		return
	}
	out := make([]robotView, len(robots))
	for i, robot := range robots {
		out[i] = a.view(robot)
	}
	writeJSON(w, http.StatusOK, map[string]any{"robots": out})
}

func (a *API) getRobot(w http.ResponseWriter, r *http.Request) {
	robot, err := a.robots.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, a.view(robot))
}

func (a *API) listRobotMissions(w http.ResponseWriter, r *http.Request) {
	missions, err := a.missions.ListByRobot(r.Context(), r.PathValue("id"), 50)
	if err != nil {
		a.fail(w, err)
		return
	}
	if missions == nil {
		missions = []domain.Mission{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"missions": missions})
}

func (a *API) createMission(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RobotID string `json:"robot_id"`
		Target  *struct {
			X float64 `json:"x"`
			Y float64 `json:"y"`
		} `json:"target"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.RobotID == "" || req.Target == nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "robot_id and target are required")
		return
	}
	if math.IsNaN(req.Target.X) || math.IsInf(req.Target.X, 0) || math.IsNaN(req.Target.Y) || math.IsInf(req.Target.Y, 0) {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "target must be finite")
		return
	}
	claims := r.Context().Value(ctxKey{}).(auth.Claims)
	m, err := a.missions.Create(r.Context(), req.RobotID, req.Target.X, req.Target.Y, claims.Subject)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, m)
}

func (a *API) getMission(w http.ResponseWriter, r *http.Request) {
	m, err := a.missions.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		a.fail(w, err)
		return
	}
	history, err := a.missions.History(r.Context(), m.ID)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"mission": m, "history": history})
}

func (a *API) cancelMission(w http.ResponseWriter, r *http.Request) {
	m, err := a.missions.Cancel(r.Context(), r.PathValue("id"))
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (a *API) fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "no such robot or mission")
	case errors.Is(err, domain.ErrRobotBusy):
		writeError(w, http.StatusConflict, "ROBOT_BUSY", "the robot already has an active mission")
	case errors.Is(err, domain.ErrInvalidTransition):
		writeError(w, http.StatusConflict, "INVALID_STATE", "the mission is already finished")
	default:
		// The cause goes to the log, not to the caller.
		a.log.Error("request failed", "err", err)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "internal error")
	}
}

func readJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "request body is not valid JSON for this endpoint")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, errCode, message string) {
	writeJSON(w, code, map[string]any{"error": map[string]string{"code": errCode, "message": message}})
}
