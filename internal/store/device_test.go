package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ostendorf-cloud/argus/internal/core"
)

func TestRemoveDevice(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	_, mac, w := fixture(t, s)
	run, err := s.CreateRun(ctx, w.ID, core.StepImplement, mac, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	// An active device is not removed.
	if err := s.RemoveDevice(ctx, mac); !errors.Is(err, ErrDeviceActive) {
		t.Fatalf("active device: want ErrDeviceActive, got %v", err)
	}
	if err := s.RemoveDevice(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown device: want ErrNotFound, got %v", err)
	}

	if err := s.RevokeDevice(ctx, mac); err != nil {
		t.Fatal(err)
	}
	d, _ := s.GetDeviceInfo(ctx, mac)
	if d.RevokedAt == nil {
		t.Fatal("revoking must store the date")
	}
	first := *d.RevokedAt
	if err := s.RevokeDevice(ctx, mac); err != nil {
		t.Fatal(err)
	}
	if d, _ = s.GetDeviceInfo(ctx, mac); !d.RevokedAt.Equal(first) {
		t.Fatalf("a second revoke moved the date from %v to %v", first, d.RevokedAt)
	}

	if err := s.RemoveDevice(ctx, mac); err != nil {
		t.Fatal(err)
	}
	// Removed twice is gone.
	if err := s.RemoveDevice(ctx, mac); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second removal: want ErrNotFound, got %v", err)
	}
	if list, err := s.ListDeviceInfos(ctx); err != nil || len(list) != 0 {
		t.Fatalf("devices after the removal = %+v, err = %v", list, err)
	}
	if list, err := s.ListDevices(ctx); err != nil || len(list) != 0 {
		t.Fatalf("scheduler devices after the removal = %+v, err = %v", list, err)
	}
	// The run history keeps the name, and the runner route still finds the revoked device.
	if info, err := s.GetRunInfo(ctx, run.ID); err != nil || info.DeviceName != "mac" {
		t.Fatalf("run info = %+v, err = %v", info, err)
	}
	if d, err := s.GetDeviceInfo(ctx, mac); err != nil || !d.Revoked {
		t.Fatalf("removed device = %+v, err = %v", d, err)
	}
}

func TestRevokedDeviceFreesItsName(t *testing.T) {
	d := newTestDB(t)
	s := d.Workspace(DefaultWorkspaceID)
	ctx := context.Background()
	old, err := s.CreateDevice(ctx, NewDevice{Name: "mac", PublicKey: []byte("key-1")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateDevice(ctx, NewDevice{Name: "mac", PublicKey: []byte("key-2")}); err == nil {
		t.Fatal("an active device holds its name")
	}
	if err := s.RevokeDevice(ctx, old); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateDevice(ctx, NewDevice{Name: "mac", PublicKey: []byte("key-3")}); err != nil {
		t.Fatalf("the name of a revoked device must be free: %v", err)
	}
}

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
