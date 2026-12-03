package codec_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/protobuf/proto"

	"github.com/steading-ai/workshop/codec"
	"github.com/steading-ai/workshop/codec/internal/testpb"
)

func TestCodec(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Codec Suite")
}

// FuzzUnmarshal decodes arbitrary JSON into a Task. Whatever decodes
// strictly must decode leniently too, encode, and decode again to an equal
// message.
func FuzzUnmarshal(f *testing.F) {
	for _, seed := range []string{
		`{}`,
		`{"name":"a","priority":"p2","size":"9007199254740993","count":3}`,
		`{"update_mask":["name","child.priority"],"priorities":["p0",2,"PRIORITY_P4"]}`,
		`{"by_owner":{"ivy":"p1"},"by_id":{"-1":"x"},"flags":{"true":1}}`,
		`{"child":{"child":{"labels":["x"]}},"queue":"q","blob":"aGk=","done":true}`,
		`{"ratio":"NaN","weight":1.5,"offset":-3,"note":"","fallback":"p3"}`,
		`{"created_at":"2026-12-03T00:00:00Z","timeout":"1.5s","big":"12","meta":{"a":[1,null]},"value":null}`,
		`{"checksum":18446744073709551615,"sizes":[1,"2",3e2]}`,
		`{"priority":99,"method":"post_form","labels":[null]}`,
		`{"by_id":{"1":"a","01":"b"},"size":"+5","ratio":"inf"}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var m testpb.Task
		if codec.Unmarshal(data, &m) != nil {
			return
		}
		var lenient testpb.Task
		if err := codec.UnmarshalLenient(data, &lenient); err != nil {
			t.Fatalf("UnmarshalLenient(%q) refused what Unmarshal accepted: %v", data, err)
		}
		out, err := codec.Marshal(&m)
		if err != nil {
			t.Fatalf("Marshal after Unmarshal(%q): %v", data, err)
		}
		var again testpb.Task
		if err := codec.Unmarshal(out, &again); err != nil {
			t.Fatalf("Unmarshal(%s) of Marshal's output: %v", out, err)
		}
		if !proto.Equal(&m, &again) {
			t.Fatalf("round trip changed the message:\n%v\n%v", &m, &again)
		}
	})
}
