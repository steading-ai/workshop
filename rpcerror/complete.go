package rpcerror

import (
	"errors"
	"fmt"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"

	surfacev1 "github.com/steading-ai/workshop/gen/steading/surface/v1"
)

// RequireComplete reports every value of a reason enum, other than its zero
// *_UNSPECIFIED value, that lacks a next_step or a default_code. A
// service's specs call it on each reason enum it declares.
func RequireComplete(e protoreflect.EnumDescriptor) error {
	var errs []error
	values := e.Values()
	for i := range values.Len() {
		v := values.Get(i)
		if v.Number() == 0 && strings.HasSuffix(string(v.Name()), "_UNSPECIFIED") {
			continue
		}
		s := valueSurface(v)
		if s.GetNextStep() == "" {
			errs = append(errs, fmt.Errorf("%s.%s has no next_step", e.FullName(), v.Name()))
		}
		if s.GetDefaultCode() == surfacev1.Code_CODE_UNSPECIFIED {
			errs = append(errs, fmt.Errorf("%s.%s has no default_code", e.FullName(), v.Name()))
		}
	}
	return errors.Join(errs...)
}
