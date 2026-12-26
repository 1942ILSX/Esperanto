package core

import (
	"reflect"
	"testing"
)

func TestRequestTextCoverage(t *testing.T) {
	for _, bad := range []string{"x\xffy", "x\x00y"} {
		typ := reflect.TypeFor[Request]()
		for i := range typ.NumField() {
			var req Request
			field := reflect.ValueOf(&req).Elem().Field(i)
			switch field.Type() {
			case reflect.TypeFor[string]():
				field.SetString(bad)
			case reflect.TypeFor[[]string]():
				field.Set(reflect.ValueOf([]string{"first", bad}))
			default:
				continue
			}
			if req.ValidateText() == nil || validateBounds(normalizeRequest(req)) == nil {
				t.Errorf("field %s accepted %q before encoding or after normalization", typ.Field(i).Name, bad)
			}
		}
	}
}
