package surfacemcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/proto"

	"github.com/steading-ai/workshop/codec"
)

type received struct {
	msg proto.Message
	err error
}

// stream collects up to the method's stream_bound messages and returns
// them with the last one's cursor, {"messages":[...],"cursor":"..."}. It
// stops early when the stream ends or no message arrives within the idle
// limit. When a message past the bound arrives within the idle limit, the
// result ends with "truncated":true; one arriving later goes unreported, but
// the cursor resumes before it either way. An error after some messages
// fails the call; a caller resumes from its last cursor.
func (c *call) stream(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	msg, minted, err := c.request(req)
	if err != nil {
		return c.failed(err, minted), nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := c.client.CallServerStream(ctx, c.spec, msg)
	if err != nil {
		return c.failed(err, minted), nil
	}
	defer func() { _ = stream.Close() }()

	ch := make(chan received)
	go func() {
		for {
			res := c.method.NewResponse()
			err := stream.Receive(res)
			select {
			case ch <- received{res, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	bound := int(c.method.StreamBound)
	var messages [][]byte
	cursor, truncated := "", false
	idle := time.NewTimer(c.streamIdle)
	defer idle.Stop()
collect:
	for {
		select {
		case r := <-ch:
			if errors.Is(r.err, io.EOF) {
				break collect
			}
			if r.err != nil {
				return c.failed(r.err, minted), nil
			}
			if len(messages) == bound {
				truncated = true
				break collect
			}
			out, err := codec.Marshal(r.msg)
			if err != nil {
				return c.failed(err, minted), nil
			}
			messages = append(messages, out)
			cursor = cursorOf(r.msg)
			idle.Reset(c.streamIdle)
		case <-idle.C:
			break collect
		case <-ctx.Done():
			return c.failed(ctx.Err(), minted), nil
		}
	}
	return succeeded(streamResult(messages, cursor, truncated)), nil
}

// cursorOf returns a response's string field cursor, which the generator
// requires of a streaming tool's response.
func cursorOf(m proto.Message) string {
	r := m.ProtoReflect()
	return r.Get(r.Descriptor().Fields().ByName("cursor")).String()
}

func streamResult(messages [][]byte, cursor string, truncated bool) []byte {
	var b bytes.Buffer
	b.WriteString(`{"messages":[`)
	b.Write(bytes.Join(messages, []byte(",")))
	b.WriteString(`],"cursor":`)
	c, _ := json.Marshal(cursor)
	b.Write(c)
	if truncated {
		b.WriteString(`,"truncated":true`)
	}
	b.WriteByte('}')
	return b.Bytes()
}
