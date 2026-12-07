package store

import (
	"context"
	"errors"
	"testing"
)

func TestUpdateDevice(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, mac, _ := fixture(t, s)
	if _, err := s.CreateDevice(ctx, NewDevice{Name: "linux", PublicKey: []byte("key-2")}); err != nil {
		t.Fatal(err)
	}
	name, slots := "studio", 5

	if err := s.UpdateDevice(ctx, mac, &name, nil); err != nil {
		t.Fatal(err)
	}
	if d, _ := s.GetDeviceInfo(ctx, mac); d.Name != "studio" || d.Slots != 2 {
		t.Fatalf("after the rename: %+v", d)
	}
	if err := s.UpdateDevice(ctx, mac, nil, &slots); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateDevice(ctx, mac, nil, nil); err != nil {
		t.Fatal(err)
	}
	if d, _ := s.GetDeviceInfo(ctx, mac); d.Name != "studio" || d.Slots != 5 {
		t.Fatalf("after the slots: %+v", d)
	}

	// A taken name changes nothing, also not the slots of the same call.
	taken, more := "linux", 9
	if err := s.UpdateDevice(ctx, mac, &taken, &more); !errors.Is(err, ErrExists) {
		t.Fatalf("taken name: want ErrExists, got %v", err)
	}
	if d, _ := s.GetDeviceInfo(ctx, mac); d.Name != "studio" || d.Slots != 5 {
		t.Fatalf("after the refused rename: %+v", d)
	}
	zero := 0
	if err := s.UpdateDevice(ctx, mac, nil, &zero); err == nil {
		t.Fatal("zero slots must be refused")
	}
	if err := s.UpdateDevice(ctx, "missing", &name, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown device: want ErrNotFound, got %v", err)
	}
}
