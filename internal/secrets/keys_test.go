package secrets

import (
	"strings"
	"testing"
	"time"
)

// A keychain that never answers a delete, as a locked Secret Service over SSH, gives up after
// keychainWait instead of holding up `studio uninstall`.
func TestDeleteKeychainItemGivesUp(t *testing.T) {
	del, wait := keyringDelete, keychainWait
	t.Cleanup(func() { keyringDelete, keychainWait = del, wait })
	block := make(chan struct{})
	defer close(block)
	keyringDelete = func(string, string) error { <-block; return nil }
	keychainWait = 50 * time.Millisecond
	start := time.Now()
	if err := DeleteKeychainItem("master-key-x"); err == nil || !strings.Contains(err.Error(), "didn't answer") {
		t.Fatalf("err %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("waited too long")
	}
	keyringDelete = func(string, string) error { return nil }
	if err := DeleteKeychainItem("master-key-x"); err != nil {
		t.Fatal(err)
	}
}
