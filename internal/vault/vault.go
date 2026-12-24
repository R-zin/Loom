// Package vault implements envelope encryption for credentials.
//
// Every secret is encrypted with its own random 256-bit data key (DEK) under
// AES-256-GCM. The DEK is in turn encrypted with a key-encryption key (KEK).
// Rotating the KEK therefore only rewraps DEKs. Both layers authenticate a
// caller-supplied context, so a ciphertext copied to another row won't open.
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/R-zin/Loom/internal/domain"
)

const keySize = 32

// ErrDecrypt is returned for any failure to open a sealed secret. It is
// deliberately vague about the cause.
var ErrDecrypt = errors.New("vault: cannot decrypt secret")

// KeyWrapper encrypts data keys. Keyring is the local implementation; an
// external KMS can be supported by implementing this interface.
type KeyWrapper interface {
	// ActiveID names the KEK used for new secrets.
	ActiveID() string
	Wrap(dek, context []byte) (wrapped []byte, err error)
	Unwrap(kekID string, wrapped, context []byte) (dek []byte, err error)
}

// Keyring holds KEKs in memory. The first key is active, the others only
// decrypt, which is what makes KEK rotation possible without downtime.
type Keyring struct {
	active string
	keys   map[string]cipher.AEAD
}

var kekIDRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// ParseKeyring parses "id:base64key[,id:base64key…]", active key first.
func ParseKeyring(spec string) (*Keyring, error) {
	kr := &Keyring{keys: map[string]cipher.AEAD{}}
	for i, entry := range strings.Split(strings.TrimSpace(spec), ",") {
		id, enc, ok := strings.Cut(strings.TrimSpace(entry), ":")
		if !ok || !kekIDRE.MatchString(id) {
			return nil, fmt.Errorf("vault: master key #%d must look like id:base64", i+1)
		}
		raw, err := base64.StdEncoding.DecodeString(enc)
		if err != nil || len(raw) != keySize {
			return nil, fmt.Errorf("vault: master key %q must be %d base64-encoded bytes", id, keySize)
		}
		if _, dup := kr.keys[id]; dup {
			return nil, fmt.Errorf("vault: duplicate master key %q", id)
		}
		aead, err := newGCM(raw)
		if err != nil {
			return nil, err
		}
		kr.keys[id] = aead
		if i == 0 {
			kr.active = id
		}
	}
	return kr, nil
}

// GenerateKey returns a random KEK in the encoding ParseKeyring expects.
func GenerateKey() string {
	k := make([]byte, keySize)
	_, _ = rand.Read(k) // never fails; crypto/rand aborts the program instead
	return base64.StdEncoding.EncodeToString(k)
}

// ActiveID implements KeyWrapper.
func (k *Keyring) ActiveID() string { return k.active }

// Wrap implements KeyWrapper.
func (k *Keyring) Wrap(dek, context []byte) ([]byte, error) {
	return seal(k.keys[k.active], dek, wrapContext(k.active, context)), nil
}

// Unwrap implements KeyWrapper.
func (k *Keyring) Unwrap(id string, wrapped, context []byte) ([]byte, error) {
	aead, ok := k.keys[id]
	if !ok {
		return nil, fmt.Errorf("%w: master key %q is not loaded", ErrDecrypt, id)
	}
	return open(aead, wrapped, wrapContext(id, context))
}

func wrapContext(id string, context []byte) []byte {
	return append([]byte("loom/kek/"+id+"\x00"), context...)
}

// Vault seals and opens secrets.
type Vault struct{ kek KeyWrapper }

// New returns a Vault whose data keys are protected by kek.
func New(kek KeyWrapper) *Vault { return &Vault{kek: kek} }

// Seal encrypts plaintext, binding it to context.
func (v *Vault) Seal(plaintext, context []byte) (domain.SealedSecret, error) {
	dek := make([]byte, keySize)
	_, _ = rand.Read(dek)
	defer clear(dek)
	aead, err := newGCM(dek)
	if err != nil {
		return domain.SealedSecret{}, err
	}
	wrapped, err := v.kek.Wrap(dek, context)
	if err != nil {
		return domain.SealedSecret{}, fmt.Errorf("vault: wrap data key: %w", err)
	}
	return domain.SealedSecret{
		KEKID:      v.kek.ActiveID(),
		WrappedDEK: wrapped,
		Ciphertext: seal(aead, plaintext, context),
	}, nil
}

// Open decrypts s. context must match the one given to Seal.
func (v *Vault) Open(s domain.SealedSecret, context []byte) ([]byte, error) {
	dek, err := v.kek.Unwrap(s.KEKID, s.WrappedDEK, context)
	if err != nil {
		return nil, err
	}
	defer clear(dek)
	aead, err := newGCM(dek)
	if err != nil {
		return nil, ErrDecrypt
	}
	return open(aead, s.Ciphertext, context)
}

// Rewrap re-encrypts the data key under the active KEK. It reports false, and
// returns s unchanged, if that KEK already protects it.
func (v *Vault) Rewrap(s domain.SealedSecret, context []byte) (domain.SealedSecret, bool, error) {
	if s.KEKID == v.kek.ActiveID() {
		return s, false, nil
	}
	dek, err := v.kek.Unwrap(s.KEKID, s.WrappedDEK, context)
	if err != nil {
		return s, false, err
	}
	defer clear(dek)
	wrapped, err := v.kek.Wrap(dek, context)
	if err != nil {
		return s, false, fmt.Errorf("vault: wrap data key: %w", err)
	}
	s.KEKID, s.WrappedDEK = v.kek.ActiveID(), wrapped
	return s, true, nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("vault: %w", err)
	}
	return cipher.NewGCM(block)
}

// seal returns nonce || ciphertext || tag.
func seal(aead cipher.AEAD, plaintext, context []byte) []byte {
	nonce := make([]byte, aead.NonceSize(), aead.NonceSize()+len(plaintext)+aead.Overhead())
	_, _ = rand.Read(nonce)
	return aead.Seal(nonce, nonce, plaintext, context)
}

func open(aead cipher.AEAD, sealed, context []byte) ([]byte, error) {
	n := aead.NonceSize()
	if len(sealed) < n {
		return nil, ErrDecrypt
	}
	pt, err := aead.Open(nil, sealed[:n], sealed[n:], context)
	if err != nil {
		return nil, ErrDecrypt
	}
	return pt, nil
}
