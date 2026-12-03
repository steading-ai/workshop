package rpcerror

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

// RenderCLI returns err as the one JSON object a CLI prints on stderr
// before exiting 1: code, message, reason, details and next_step, plus
// request_id when the runtime minted mintedRequestID for the call.
func RenderCLI(err error, mintedRequestID string) []byte {
	var o ordered
	o.add("next_step", fields(&o, err))
	if mintedRequestID != "" {
		o.add("request_id", mintedRequestID)
	}
	return append(o.bytes(), '\n')
}

// RenderMCP returns err as a failed MCP tool call's content: tool, code,
// message, reason, details and next_step. When the runtime minted the
// call's idempotency key, mintedKey, it adds it under mintedKeyField and
// tells the caller to reuse it on retry; with no field name, it adds
// neither.
func RenderMCP(tool string, err error, mintedKeyField, mintedKey string) []byte {
	var o ordered
	o.add("tool", tool)
	next := fields(&o, err)
	if mintedKey == "" || mintedKeyField == "" {
		o.add("next_step", next)
		return o.bytes()
	}
	retry := "Retry with " + mintedKeyField + " " + mintedKey + ", so the call takes effect at most once."
	if next != "" {
		retry = strings.TrimRight(next, ".") + ". " + retry
	}
	o.add("next_step", retry)
	o.add(mintedKeyField, mintedKey)
	return o.bytes()
}

// fields adds the members both renderings share before next_step, and
// returns the next step.
func fields(o *ordered, err error) string {
	if err == nil {
		err = errors.New("rpcerror: rendered a nil error")
	}
	ce := From(err)
	reason, ok := Reason(ce)
	if !ok {
		reason = Unknown
	}
	d := Detail(ce)
	details := map[string]string{}
	if m := d.GetMetadata(); m != nil {
		details = m
	}
	o.add("code", ce.Code().String())
	o.add("message", ce.Message())
	o.add("reason", reason)
	o.add("details", details)
	return d.GetNextStep()
}

// ordered is a JSON object that keeps its members in insertion order.
type ordered struct {
	keys []string
	vals []any
}

func (o *ordered) add(k string, v any) {
	o.keys = append(o.keys, k)
	o.vals = append(o.vals, v)
}

func (o *ordered) bytes() []byte {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range o.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(marshal(k))
		b.WriteByte(':')
		b.Write(marshal(o.vals[i]))
	}
	b.WriteByte('}')
	return b.Bytes()
}

// marshal encodes a string or a string map, which can't fail;
// encoding/json writes a map's keys sorted.
func marshal(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}
