package cache

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestCacheRoundTripAndPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sub")
	key := Hash([]byte("hello"))

	if _, ok := Read(dir, key); ok {
		t.Fatal("expected cache miss before Write")
	}

	want := []byte(`{"ok":true}`)
	if err := Write(dir, key, want); err != nil {
		t.Fatalf("Write: %v", err)
	}

	got, ok := Read(dir, key)
	if !ok {
		t.Fatal("expected cache hit after Write")
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}

	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat dir: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Errorf("dir perm = %o, want 700", perm)
	}

	fileInfo, err := os.Stat(filepath.Join(dir, key+".json"))
	if err != nil {
		t.Fatalf("stat file: %v", err)
	}
	if perm := fileInfo.Mode().Perm(); perm != 0o600 {
		t.Errorf("file perm = %o, want 600", perm)
	}
}
