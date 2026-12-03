// Package request holds what the CLI and MCP runtimes do alike to a
// request before sending it: minting its idempotency key and deriving its
// update_mask (docs/adr/0002-api-conventions.md).
package request

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"slices"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	surfacev1 "github.com/steading-ai/workshop/gen/steading/surface/v1"
	"github.com/steading-ai/workshop/rpcerror"
	"github.com/steading-ai/workshop/surface"
)

// Mint returns a random UUIDv4, the key docs/adr/0002-api-conventions.md
// decision 4 has the runtimes mint.
func Mint() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// SetKey sets r's field to mint() when the field is empty, and returns the
// key it set, or "".
func SetKey(r protoreflect.Message, field string, mint func() string) string {
	fd := r.Descriptor().Fields().ByName(protoreflect.Name(field))
	if fd == nil || r.Get(fd).String() != "" {
		return ""
	}
	key := mint()
	r.Set(fd, protoreflect.ValueOfString(key))
	return key
}

// DeriveMask sets an omitted update_mask to the top-level fields the
// caller gave in the resource, by their proto names, so the update changes
// only those. args is the request as the caller gave it, a JSON object. A
// field given as null is in the mask, so the update clears it. A resource
// with no fields, or a mask given with no paths, is refused rather than
// sent as an empty mask, which an AIP-134 server reads as every field.
func DeriveMask(r protoreflect.Message, args []byte, um *surface.UpdateMask) error {
	fd := r.Descriptor().Fields().ByName(protoreflect.Name(um.Field))
	if r.Has(fd) {
		if len(r.Get(fd).Message().Interface().(*fieldmaskpb.FieldMask).GetPaths()) == 0 {
			return rpcerror.New(surfacev1.CommonReason_COMMON_REASON_INVALID_ARGUMENT,
				um.Field+" names no field; give the fields to change, or leave it out",
				rpcerror.WithMetadata("field", um.Field))
		}
		return nil
	}
	var top map[string]json.RawMessage
	var resource map[string]json.RawMessage
	if err := json.Unmarshal(args, &top); err != nil {
		return rpcerror.New(surfacev1.CommonReason_COMMON_REASON_INVALID_ARGUMENT, "arguments aren't a JSON object")
	}
	if raw, ok := top[um.Resource]; ok {
		if err := json.Unmarshal(raw, &resource); err != nil {
			return rpcerror.New(surfacev1.CommonReason_COMMON_REASON_INVALID_ARGUMENT, um.Resource+" isn't a JSON object", rpcerror.WithMetadata("field", um.Resource))
		}
	}
	if len(resource) == 0 {
		return rpcerror.New(surfacev1.CommonReason_COMMON_REASON_INVALID_ARGUMENT,
			um.Resource+" names no field to change; give the fields to change, or "+um.Field,
			rpcerror.WithMetadata("field", um.Resource))
	}
	paths := make([]string, 0, len(resource))
	for k := range resource {
		paths = append(paths, k)
	}
	slices.Sort(paths)
	mask := &fieldmaskpb.FieldMask{Paths: paths}
	r.Set(fd, protoreflect.ValueOfMessage(mask.ProtoReflect()))
	return nil
}

// Spec returns the Connect spec a runtime calls m with.
func Spec(m surface.Method) connect.Spec {
	s := connect.Spec{Procedure: m.Procedure, StreamType: connect.StreamTypeUnary}
	if m.Stream == surface.ServerStream {
		s.StreamType = connect.StreamTypeServer
	}
	switch {
	case m.ReadOnly:
		s.IdempotencyLevel = connect.IdempotencyNoSideEffects
	case m.Idempotent:
		s.IdempotencyLevel = connect.IdempotencyIdempotent
	}
	return s
}
