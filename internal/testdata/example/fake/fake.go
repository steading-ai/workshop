// Package fake serves example.v1's ThingService and AdminService in
// process, for the specs of the MCP and CLI runtimes. It records the last
// request each method received.
package fake

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectinprocess"
	"google.golang.org/protobuf/proto"

	surfacev1 "github.com/steading-ai/workshop/gen/steading/surface/v1"
	examplev1 "github.com/steading-ai/workshop/internal/testdata/example/v1"
	"github.com/steading-ai/workshop/rpcerror"
)

// Service is the fake. Set its fields before calling.
type Service struct {
	// Watch is how many changes WatchThing sends, with cursors c1 to cN.
	Watch int
	// WatchHold keeps WatchThing open after its changes until the call ends.
	WatchHold bool
	// WatchErr, when set, is WatchThing's error after its changes.
	WatchErr error
	// DeleteErr, when set, is DeleteThing's error.
	DeleteErr error
	// CreateErr and UpdateErr, when set, are CreateThing's and
	// UpdateThing's errors; the request is still recorded.
	CreateErr, UpdateErr error

	mu   sync.Mutex
	last map[string]proto.Message
}

// Last returns the last request the method named received, or nil.
func (s *Service) Last(method string) proto.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last[method]
}

func (s *Service) record(method string, m proto.Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last == nil {
		s.last = map[string]proto.Message{}
	}
	s.last[method] = proto.Clone(m)
}

// Client returns a Connect client whose calls the fake serves in process.
func (s *Service) Client() *connect.Client {
	srv := connect.NewServer()
	unary := func(service, method string, req func() proto.Message, serve func(proto.Message) (proto.Message, error)) connect.Method {
		return connect.Method{
			Spec: connect.Spec{Procedure: fmt.Sprintf("/example.v1.%s/%s", service, method), StreamType: connect.StreamTypeUnary},
			Handler: func(_ context.Context, _ connect.Spec, stream connect.ServerStream) error {
				in := req()
				if err := stream.Receive(in); err != nil {
					return err
				}
				s.record(method, in)
				out, err := serve(in)
				if err != nil {
					return err
				}
				return stream.Send(out)
			},
		}
	}
	srv.Register(
		unary("ThingService", "GetThing", func() proto.Message { return new(examplev1.GetThingRequest) }, func(in proto.Message) (proto.Message, error) {
			id := in.(*examplev1.GetThingRequest).GetThingId()
			if id == "secret" {
				return nil, errors.New("dial tcp 10.0.0.1: secret")
			}
			return &examplev1.GetThingResponse{Thing: &examplev1.Thing{ThingId: id, Title: "First", Priority: examplev1.Priority_PRIORITY_P2, Size: 42, Labels: []string{"a", "b"}}}, nil
		}),
		unary("ThingService", "ListThings", func() proto.Message { return new(examplev1.ListThingsRequest) }, func(proto.Message) (proto.Message, error) {
			return &examplev1.ListThingsResponse{}, nil
		}),
		unary("ThingService", "CreateThing", func() proto.Message { return new(examplev1.CreateThingRequest) }, func(in proto.Message) (proto.Message, error) {
			if s.CreateErr != nil {
				return nil, s.CreateErr
			}
			t := proto.Clone(in.(*examplev1.CreateThingRequest).GetThing()).(*examplev1.Thing)
			t.ThingId = "t9"
			return &examplev1.CreateThingResponse{Thing: t}, nil
		}),
		unary("ThingService", "UpdateThing", func() proto.Message { return new(examplev1.UpdateThingRequest) }, func(in proto.Message) (proto.Message, error) {
			if s.UpdateErr != nil {
				return nil, s.UpdateErr
			}
			return &examplev1.UpdateThingResponse{Thing: in.(*examplev1.UpdateThingRequest).GetThing()}, nil
		}),
		unary("ThingService", "DeleteThing", func() proto.Message { return new(examplev1.DeleteThingRequest) }, func(proto.Message) (proto.Message, error) {
			if s.DeleteErr != nil {
				return nil, s.DeleteErr
			}
			return &examplev1.DeleteThingResponse{}, nil
		}),
		unary("ThingService", "TagThing", func() proto.Message { return new(examplev1.TagThingRequest) }, func(in proto.Message) (proto.Message, error) {
			return &examplev1.TagThingResponse{Tag: in.(*examplev1.TagThingRequest).GetTag()}, nil
		}),
		unary("ThingService", "CreateThingTag", func() proto.Message { return new(examplev1.CreateThingTagRequest) }, func(in proto.Message) (proto.Message, error) {
			return &examplev1.CreateThingTagResponse{Tag: in.(*examplev1.CreateThingTagRequest).GetTag()}, nil
		}),
		unary("ThingService", "UpdateThingTag", func() proto.Message { return new(examplev1.UpdateThingTagRequest) }, func(in proto.Message) (proto.Message, error) {
			return &examplev1.UpdateThingTagResponse{Tag: in.(*examplev1.UpdateThingTagRequest).GetTag()}, nil
		}),
		connect.Method{
			Spec: connect.Spec{Procedure: "/example.v1.ThingService/WatchThing", StreamType: connect.StreamTypeServer},
			Handler: func(ctx context.Context, _ connect.Spec, stream connect.ServerStream) error {
				in := new(examplev1.WatchThingRequest)
				if err := stream.Receive(in); err != nil {
					return err
				}
				s.record("WatchThing", in)
				for i := 1; i <= s.Watch; i++ {
					if err := stream.Send(&examplev1.WatchThingResponse{Cursor: fmt.Sprintf("c%d", i), Thing: &examplev1.Thing{ThingId: in.GetThingId()}}); err != nil {
						return err
					}
				}
				if s.WatchErr != nil {
					return s.WatchErr
				}
				if s.WatchHold {
					<-ctx.Done()
					return ctx.Err()
				}
				return nil
			},
		},
		unary("AdminService", "GetStoreStats", func() proto.Message { return new(examplev1.GetStoreStatsRequest) }, func(proto.Message) (proto.Message, error) {
			return &examplev1.GetStoreStatsResponse{}, nil
		}),
	)
	return connect.NewClient(connectinprocess.New(srv))
}

// NotFound is the error a handler returns for a missing thing.
func NotFound() error {
	return rpcerror.New(surfacev1.CommonReason_COMMON_REASON_NOT_FOUND, "no such thing", rpcerror.WithMetadata("thing_id", "t1"))
}
