package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRemoteDevicesRevoke(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now().Truncate(time.Second)
	for _, id := range []string{"a", "b", "c"} {
		if err := s.AddRemoteDevice(ctx, RemoteDevice{ID: id, Name: "Phone " + id, SecretHash: []byte{1}, PairedAt: now, LastSeen: now}); err != nil {
			t.Fatal(err)
		}
	}
	revoked, err := s.RevokeRemoteDevices(ctx, now, "b")
	if err != nil || len(revoked) != 1 || revoked[0].ID != "b" {
		t.Fatalf("revoke b = %v, %v", revoked, err)
	}
	if again, err := s.RevokeRemoteDevices(ctx, now, "b"); err != nil || len(again) != 0 {
		t.Fatalf("revoking b again = %v, %v; want nothing", again, err)
	}
	list, err := s.RemoteDevices(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("devices after revoking b = %v, %v", list, err)
	}
	if err := s.RenameRemoteDevice(ctx, "b", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("renaming a revoked device: err = %v, want ErrNotFound", err)
	}
	all, err := s.RevokeRemoteDevices(ctx, now)
	if err != nil || len(all) != 2 {
		t.Fatalf("revoke all = %v, %v", all, err)
	}
	if list, _ := s.RemoteDevices(ctx); len(list) != 0 {
		t.Fatalf("devices after revoke all = %v", list)
	}
}

func TestRemoteLogGroupsByBucket(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	at := time.Now()
	for range 3 {
		if err := s.AddRemoteLog(ctx, RemoteLogEntry{At: at, Kind: "failed", IP: "10.0.0.9", Bucket: "failed/10.0.0.9/h"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddRemoteLog(ctx, RemoteLogEntry{At: at.Add(time.Second), Kind: "paired", Device: "iPhone"}); err != nil {
		t.Fatal(err)
	}
	list, err := s.RemoteLog(ctx, 10)
	if err != nil || len(list) != 2 {
		t.Fatalf("log = %v, %v; want 2 entries", list, err)
	}
	if list[0].Kind != "paired" || list[1].Kind != "failed" || list[1].Count != 3 {
		t.Fatalf("log = %+v; want the pairing first, then 3 grouped failures", list)
	}
}

func TestRemoteCA(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.RemoteCA(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no CA yet: err = %v, want ErrNotFound", err)
	}
	for _, suffix := range []string{"fritz.box", "lan"} {
		if err := s.SetRemoteCA(ctx, RemoteCA{Cert: []byte("c"), SealedKey: []byte("k"), Suffix: suffix, CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	ca, err := s.RemoteCA(ctx)
	if err != nil || ca.Suffix != "lan" {
		t.Fatalf("CA = %+v, %v; want the second one", ca, err)
	}
}
