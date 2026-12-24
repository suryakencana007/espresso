package openapi

import (
	"reflect"
	"testing"
	"time"
)

type UUID [16]byte

func (UUID) MarshalText() ([]byte, error) { return nil, nil }

type code int

func (code) MarshalText() ([]byte, error) { return nil, nil }

type both struct{}

func (both) MarshalText() ([]byte, error) { return nil, nil }
func (both) MarshalJSON() ([]byte, error) { return nil, nil }

type pointerText struct{}

func (*pointerText) MarshalText() ([]byte, error) { return nil, nil }

func TestTextAndTimeSchemas(t *testing.T) {
	for typ, want := range map[reflect.Type][2]string{
		reflect.TypeFor[*pointerText](): {"string", ""},
		reflect.TypeFor[pointerText]():  {"object", ""},
		reflect.TypeFor[UUID]():         {"string", "uuid"},
		reflect.TypeFor[*UUID]():        {"string", "uuid"},
		reflect.TypeFor[time.Time]():    {"string", "date-time"},
		reflect.TypeFor[*time.Time]():   {"string", "date-time"},
		reflect.TypeFor[code]():         {"string", ""},
		reflect.TypeFor[both]():         {"object", ""},
		reflect.TypeFor[[16]byte]():     {"array", ""},
	} {
		if got := GenerateSchemaFromType(typ); got.Type != want[0] || got.Format != want[1] {
			t.Errorf("%v: %s %s, want %v", typ, got.Type, got.Format, want)
		}
	}
}
