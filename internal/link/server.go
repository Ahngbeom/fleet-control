// Package link is the gRPC command channel between the server and robots.
package link

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	fleetv1 "github.com/Ahngbeom/fleet-control/gen/fleet/v1"
	"github.com/Ahngbeom/fleet-control/internal/control"
)

// Handler receives what robots say on the stream.
type Handler interface {
	RobotLinked(ctx context.Context, robotID string)
	RobotUnlinked(ctx context.Context, robotID string)
	HandleAck(ctx context.Context, robotID string, ack *fleetv1.CommandAck)
	HandleEvent(ctx context.Context, robotID string, ev *fleetv1.MissionEvent)
}

type RobotVerifier interface {
	VerifyRobot(robotID, token string) bool
}

// outboxSize bounds what may queue for one robot. A robot that stops reading
// loses its stream instead of growing server memory.
const outboxSize = 16

type session struct {
	outbox chan *fleetv1.Command
	done   chan struct{}
}

type Server struct {
	fleetv1.UnimplementedRobotLinkServer

	handler  Handler
	verifier RobotVerifier
	log      *slog.Logger
	onCount  func(int)

	mu       sync.Mutex
	sessions map[string]*session
}

func NewServer(handler Handler, verifier RobotVerifier, log *slog.Logger) *Server {
	return &Server{handler: handler, verifier: verifier, log: log, onCount: func(int) {}, sessions: map[string]*session{}}
}

// OnCount registers a hook called with the number of linked robots whenever
// it changes.
func (s *Server) OnCount(fn func(int)) { s.onCount = fn }

func (s *Server) Linked(robotID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.sessions[robotID]
	return ok
}

func (s *Server) Send(robotID string, cmd *fleetv1.Command) error {
	s.mu.Lock()
	sess, ok := s.sessions[robotID]
	s.mu.Unlock()
	if !ok {
		return control.ErrNotLinked
	}
	select {
	case sess.outbox <- cmd:
		return nil
	case <-sess.done:
		return control.ErrNotLinked
	default:
		return status.Error(codes.ResourceExhausted, "robot outbox full")
	}
}

func (s *Server) Connect(stream fleetv1.RobotLink_ConnectServer) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	hello := first.GetHello()
	if hello == nil || hello.GetRobotId() == "" {
		return status.Error(codes.InvalidArgument, "first message must be Hello with a robot_id")
	}
	robotID := hello.GetRobotId()
	if !s.verifier.VerifyRobot(robotID, bearer(stream.Context())) {
		return status.Error(codes.Unauthenticated, "invalid robot token")
	}

	sess := &session{outbox: make(chan *fleetv1.Command, outboxSize), done: make(chan struct{})}
	s.register(robotID, sess)
	defer s.unregister(robotID, sess)
	s.log.Info("robot linked", "robot_id", robotID, "vendor", hello.GetVendor())

	// One goroutine owns Send: a gRPC stream allows one concurrent sender.
	sendErr := make(chan error, 1)
	go func() {
		for {
			select {
			case cmd := <-sess.outbox:
				if err := stream.Send(&fleetv1.ServerMessage{Body: &fleetv1.ServerMessage_Command{Command: cmd}}); err != nil {
					sendErr <- err
					return
				}
			case <-sess.done:
				return
			}
		}
	}()

	ctx := stream.Context()
	s.handler.RobotLinked(ctx, robotID)

	for {
		msg, err := stream.Recv()
		if err != nil {
			select {
			case <-sess.done:
				return status.Error(codes.Aborted, "replaced by a newer connection")
			default:
			}
			if err == io.EOF {
				return nil
			}
			return err
		}
		switch body := msg.GetBody().(type) {
		case *fleetv1.RobotMessage_Ack:
			s.handler.HandleAck(ctx, robotID, body.Ack)
		case *fleetv1.RobotMessage_Event:
			s.handler.HandleEvent(ctx, robotID, body.Event)
		}
		select {
		case err := <-sendErr:
			return err
		default:
		}
	}
}

func (s *Server) register(robotID string, sess *session) {
	s.mu.Lock()
	// A robot that reconnects before the server noticed the old stream die
	// must win, or it would be locked out until the old one times out.
	if old, ok := s.sessions[robotID]; ok {
		close(old.done)
	}
	s.sessions[robotID] = sess
	n := len(s.sessions)
	s.mu.Unlock()
	s.onCount(n)
}

func (s *Server) unregister(robotID string, sess *session) {
	s.mu.Lock()
	current := s.sessions[robotID] == sess
	if current {
		delete(s.sessions, robotID)
		close(sess.done)
	}
	n := len(s.sessions)
	s.mu.Unlock()
	if !current {
		return
	}
	s.onCount(n)
	s.log.Info("robot unlinked", "robot_id", robotID)
	// The stream's context is already canceled here.
	s.handler.RobotUnlinked(context.WithoutCancel(context.Background()), robotID)
}

func bearer(ctx context.Context) string {
	md, _ := metadata.FromIncomingContext(ctx)
	for _, v := range md.Get("authorization") {
		if token, ok := strings.CutPrefix(v, "Bearer "); ok {
			return token
		}
	}
	return ""
}

func Register(gs *grpc.Server, s *Server) {
	fleetv1.RegisterRobotLinkServer(gs, s)
}
