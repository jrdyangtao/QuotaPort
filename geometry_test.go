package main

import (
	"reflect"
	"structs"
	"testing"
)

// Size alone cannot catch the ARM64 issue. The original mixed layout was
// also 32 bytes. The four doubles must all be direct fields for purego.
func TestWindowArgumentLayout(t *testing.T) {
	typ := reflect.TypeOf(initialFrame())
	n := 0
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if f.Type == reflect.TypeFor[structs.HostLayout]() {
			continue
		}
		if f.Type.Kind() != reflect.Float64 || f.Offset != uintptr(n*8) {
			t.Fatalf("%s cannot be passed as a four-double ARM64 CGRect", f.Name)
		}
		n++
	}
	if n != 4 || typ.Size() != 32 {
		t.Fatal("expected four doubles")
	}
}

func TestPanelHeight(t *testing.T) {
	for _, test := range []struct {
		measured  int
		available float64
		want      int
	}{
		{912, 900, 864}, {0, 900, 600}, {519, 900, 519},
		{757, 920, 757}, {1560, 768, 732}, {700, 0, 600},
		{755, 540, 504}, {-73, 920, 600}, {400, 468.7, 400},
	} {
		if h := panelHeight(test.measured, test.available); h != test.want {
			t.Errorf("panelHeight(%d, %.1f) = %d, want %d", test.measured, test.available, h, test.want)
		}
	}
}
