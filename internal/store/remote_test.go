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

// TestRemotePasskeys: a device's passkeys are kept, used and removed; revoking the device
// deletes them, and signing in again renews it with a new secret.
func TestRemotePasskeys(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now().Truncate(time.Second)
	for _, id := range []string{"a", "b"} {
		if err := s.AddRemoteDevice(ctx, RemoteDevice{ID: id, Name: "Phone " + id, SecretHash: []byte{1}, PairedAt: now, LastSeen: now}); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []RemotePasskey{
		{ID: []byte("key-a1"), DeviceID: "a", RPID: "studio.fritz.box", PublicKey: []byte{9}, Transports: []string{"internal", "hybrid"}, BackupEligible: true, CreatedAt: now},
		{ID: []byte("key-a2"), DeviceID: "a", RPID: "studio.fritz.box", PublicKey: []byte{9}, CreatedAt: now.Add(time.Second)},
		{ID: []byte("key-b1"), DeviceID: "b", RPID: "studio.fritz.box", PublicKey: []byte{9}, CreatedAt: now},
	} {
		if err := s.AddRemotePasskey(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	list, err := s.RemotePasskeys(ctx)
	if err != nil || len(list) != 3 {
		t.Fatalf("passkeys = %v, %v", list, err)
	}
	if p := list[0]; string(p.ID) != "key-a1" || len(p.Transports) != 2 || !p.BackupEligible || !p.LastUsed.IsZero() {
		t.Fatalf("first passkey = %+v", p)
	}
	if err := s.UseRemotePasskey(ctx, []byte("key-a1"), 7, true, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteRemotePasskey(ctx, "b", []byte("key-a2")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleting a's passkey as b's: err = %v, want ErrNotFound", err)
	}
	if err := s.DeleteRemotePasskey(ctx, "a", []byte("key-a2")); err != nil {
		t.Fatal(err)
	}
	if err := s.SignInRemoteDevice(ctx, "a", []byte{2}, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	devices, _ := s.RemoteDevices(ctx)
	if d := devices[0]; d.ID != "a" || d.SecretHash[0] != 2 || !d.SignedInAt.Equal(now.Add(time.Hour)) || !d.PairedAt.Equal(now) {
		t.Fatalf("after signing in: %+v", d)
	}
	if d := devices[1]; !d.SignedInAt.Equal(now) {
		t.Fatalf("b signed in at %v, want its pairing %v", d.SignedInAt, now)
	}
	if err := s.SetRemoteDeviceSecret(ctx, "b", []byte{3}); err != nil {
		t.Fatal(err)
	}
	devices, _ = s.RemoteDevices(ctx)
	if d := devices[1]; d.SecretHash[0] != 3 || !d.SignedInAt.Equal(now) {
		t.Fatalf("b after a new secret: %+v", d)
	}
	if _, err := s.RevokeRemoteDevices(ctx, now, "a"); err != nil {
		t.Fatal(err)
	}
	list, _ = s.RemotePasskeys(ctx)
	if len(list) != 1 || string(list[0].ID) != "key-b1" {
		t.Fatalf("passkeys after revoking a = %v", list)
	}
	var left int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM remote_passkeys WHERE device_id = 'a'").Scan(&left); err != nil || left != 0 {
		t.Fatalf("a's passkeys in the table after its revoke: %d, %v", left, err)
	}
	if err := s.SignInRemoteDevice(ctx, "a", nil, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("signing in a revoked device: err = %v, want ErrNotFound", err)
	}
	if err := s.SetRemoteDeviceSecret(ctx, "a", []byte{4}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a new secret for a revoked device: err = %v, want ErrNotFound", err)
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
