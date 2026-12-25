package vault

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/R-zin/Loom/internal/domain"
)

func ring(t *testing.T, spec string) *Vault {
	t.Helper()
	kr, err := ParseKeyring(spec)
	if err != nil {
		t.Fatal(err)
	}
	return New(kr)
}

func TestSealOpen(t *testing.T) {
	v := ring(t, "a:"+GenerateKey())
	ctx, plain := []byte("row-1"), []byte("sk-very-secret-value")
	s, err := v.Seal(plain, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(s.Ciphertext, plain) || bytes.Contains(s.WrappedDEK, plain) {
		t.Fatal("plaintext leaked into the envelope")
	}
	got, err := v.Open(s, ctx)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("Open = %q, %v", got, err)
	}
	again, err := v.Seal(plain, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(again.Ciphertext, s.Ciphertext) || bytes.Equal(again.WrappedDEK, s.WrappedDEK) {
		t.Fatal("sealing the same secret twice must not be recognisable")
	}
}

func TestOpenRejectsTampering(t *testing.T) {
	v := ring(t, "a:"+GenerateKey())
	ctx := []byte("row-1")
	seal := func() domain.SealedSecret {
		s, err := v.Seal([]byte("secret"), ctx)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	other := seal()
	for name, tc := range map[string]struct {
		mutate func(*domain.SealedSecret)
		ctx    string
	}{
		"other context":    {func(*domain.SealedSecret) {}, "row-2"},
		"flipped body":     {func(s *domain.SealedSecret) { s.Ciphertext[len(s.Ciphertext)-1] ^= 1 }, "row-1"},
		"flipped key":      {func(s *domain.SealedSecret) { s.WrappedDEK[0] ^= 1 }, "row-1"},
		"swapped data key": {func(s *domain.SealedSecret) { s.WrappedDEK = other.WrappedDEK }, "row-1"},
		"truncated":        {func(s *domain.SealedSecret) { s.Ciphertext = s.Ciphertext[:4] }, "row-1"},
		"unknown KEK":      {func(s *domain.SealedSecret) { s.KEKID = "zz" }, "row-1"},
	} {
		t.Run(name, func(t *testing.T) {
			s := seal()
			tc.mutate(&s)
			if _, err := v.Open(s, []byte(tc.ctx)); !errors.Is(err, ErrDecrypt) {
				t.Fatalf("err = %v, want ErrDecrypt", err)
			}
		})
	}
}

func TestRewrap(t *testing.T) {
	oldKey, newKey := "old:"+GenerateKey(), "new:"+GenerateKey()
	ctx := []byte("row")
	s, err := ring(t, oldKey).Seal([]byte("secret"), ctx)
	if err != nil {
		t.Fatal(err)
	}
	both := ring(t, newKey+","+oldKey)
	moved, changed, err := both.Rewrap(s, ctx)
	if err != nil || !changed || moved.KEKID != "new" {
		t.Fatalf("Rewrap = %q, %v, %v", moved.KEKID, changed, err)
	}
	if !bytes.Equal(moved.Ciphertext, s.Ciphertext) {
		t.Error("rewrapping must not touch the ciphertext")
	}
	if got, err := ring(t, newKey).Open(moved, ctx); err != nil || string(got) != "secret" {
		t.Fatalf("old KEK is still needed: %q, %v", got, err)
	}
	if _, changed, _ := both.Rewrap(moved, ctx); changed {
		t.Error("second rewrap should be a no-op")
	}
}

func TestParseKeyringErrors(t *testing.T) {
	k := GenerateKey()
	for _, spec := range []string{"", "nokey", "a:short", "a:" + k + ",a:" + k, "bad id:" + k, "a:" + k + ","} {
		if _, err := ParseKeyring(spec); err == nil {
			t.Errorf("ParseKeyring accepted a bad spec of length %d", len(spec))
		} else if strings.Contains(err.Error(), k) {
			t.Error("error message leaks key material")
		}
	}
}
