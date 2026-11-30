package store

import "testing"

// The Clash secret survives a reopen of the database: the same database
// compiles to identical config bytes on every start (adoption on restart).
func TestClashSecretPersists(t *testing.T) {
	s, path := newStore(t)
	a, err := s.ClashSecret(ctx)
	if err != nil || len(a) != 48 {
		t.Fatalf("secret %q, %v", a, err)
	}
	if b, _ := s.ClashSecret(ctx); b != a {
		t.Fatalf("secret changed in one process: %q != %q", b, a)
	}
	if id, _ := s.InstanceID(ctx); id == a {
		t.Fatal("secret equals instance id")
	}
	s.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if c, _ := s2.ClashSecret(ctx); c != a {
		t.Fatalf("secret not persisted: %q != %q", c, a)
	}
}
