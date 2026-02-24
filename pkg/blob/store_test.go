package blob

import (
	"os"
	"testing"
)

func TestPutAndGet(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	data := []byte("hello world")
	hash, err := s.Put(data)
	if err != nil {
		t.Fatal(err)
	}
	if hash == "" {
		t.Fatal("expected non-empty hash")
	}

	got, err := s.Get(hash)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hello world" {
		t.Fatalf("got %q, want %q", got, "hello world")
	}
}

func TestPutIdempotent(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	data := []byte("same content")
	h1, _ := s.Put(data)
	h2, _ := s.Put(data)
	if h1 != h2 {
		t.Fatalf("expected same hash, got %s and %s", h1, h2)
	}
}

func TestHas(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	if s.Has("nonexistent") {
		t.Fatal("expected Has to return false for nonexistent blob")
	}

	hash, _ := s.Put([]byte("test"))
	if !s.Has(hash) {
		t.Fatal("expected Has to return true for existing blob")
	}
}

func TestDelete(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	hash, _ := s.Put([]byte("delete me"))
	if !s.Has(hash) {
		t.Fatal("expected blob to exist")
	}

	if err := s.Delete(hash); err != nil {
		t.Fatal(err)
	}
	if s.Has(hash) {
		t.Fatal("expected blob to be deleted")
	}
}

func TestGetNotFound(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	_, err = s.Get("deadbeefcafebabe")
	if err == nil {
		t.Fatal("expected error for missing blob")
	}
}

func TestPutStream(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	f, err := os.CreateTemp("", "blob-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(f.Name())

	f.Write([]byte("stream content"))
	f.Seek(0, 0)

	hash, err := s.PutStream(f)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()

	got, err := s.Get(hash)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "stream content" {
		t.Fatalf("got %q, want %q", got, "stream content")
	}
}

func TestHashDeterministic(t *testing.T) {
	h1 := Hash([]byte("test"))
	h2 := Hash([]byte("test"))
	if h1 != h2 {
		t.Fatalf("hash not deterministic: %s vs %s", h1, h2)
	}

	h3 := Hash([]byte("different"))
	if h1 == h3 {
		t.Fatal("different content produced same hash")
	}
}
