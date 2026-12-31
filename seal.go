package php

import (
	"context"
	"crypto/aes"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
)

// All sealing APIs take a 32-byte random key, not a passphrase. Rotate keys
// before 2^32 seals in aggregate across all processes and package types.
// Additional authenticated data (AAD) is supplied by the host on both sides
// and is not stored in the envelope. Include tenant, purpose and release ID.
const (
	KeySize           = 32
	MaxAssociatedData = 64 << 10
	sealMagic         = "GPHS"
	sealVersion       = 1
	sealAESGCM        = 1
	sealHeader        = 12
	sealOverhead      = 12 + 16 // 96-bit random nonce followed by ciphertext and 128-bit tag
	MaxSealedSize     = MaxOpcodeSize + sealHeader + sealOverhead
)

var (
	ErrKeySize        = errors.New("expected a 32-byte AES-256 key")
	ErrAuthentication = errors.New("PHP package authentication failed")
)

// GenerateKey returns a new random key. The caller is responsible for secure
// storage and rotation. No keys are retained in a Program, Modules or VM.
func GenerateKey() ([]byte, error) {
	key := make([]byte, KeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	return key, nil
}

// Seal authenticates and encrypts the compiled program, without retaining
// source text, the key or AAD in the package.
func (p *Program) Seal(key, aad []byte) ([]byte, error) {
	if err := checkSealInputs(key, aad); err != nil {
		return nil, err
	}
	data, err := p.MarshalBinary()
	if err != nil {
		return nil, err
	}
	defer clear(data)
	return sealData(kindProgram, key, data, aad)
}

// Seal creates one authenticated envelope containing all compiled files.
func (m *Modules) Seal(key, aad []byte) ([]byte, error) {
	if err := checkSealInputs(key, aad); err != nil {
		return nil, err
	}
	data, err := m.MarshalBinary()
	if err != nil {
		return nil, err
	}
	defer clear(data)
	return sealData(kindModules, key, data, aad)
}

// SealSource encrypts the exact source bytes. It does not compile or execute
// the script. Prefer Program.Seal when the source will not be needed.
func SealSource(key []byte, src string, aad []byte) ([]byte, error) {
	if err := checkSealInputs(key, aad); err != nil {
		return nil, err
	}
	if len(src) > maxSource {
		return nil, fmt.Errorf("%w: source exceeds 1 MiB", ErrLimit)
	}
	data := []byte(src)
	defer clear(data)
	return sealData(kindSource, key, data, aad)
}

// OpenSource authenticates the envelope before returning the plaintext.
func OpenSource(key, box, aad []byte) (string, error) {
	b, e := openData(kindSource, key, box, aad)
	if e != nil {
		return "", e
	}
	defer clear(b)
	return string(b), nil
}

// OpenProgram authenticates, decrypts and verifies compiled bytecode.
func OpenProgram(key, box, aad []byte) (*Program, error) {
	return OpenProgramContext(nil, key, box, aad)
}

// OpenProgramContext checks cancellation before decryption and during load.
func OpenProgramContext(ctx context.Context, key, box, aad []byte) (*Program, error) {
	if err := contextStatus(ctx); err != nil {
		return nil, err
	}
	data, e := openData(kindProgram, key, box, aad)
	if e != nil {
		return nil, e
	}
	defer clear(data)
	return LoadProgramContext(ctx, data)
}

// OpenModules authenticates and loads an encrypted virtual filesystem.
func OpenModules(key, box, aad []byte) (*Modules, error) {
	return OpenModulesContext(nil, key, box, aad)
}

// OpenModulesContext checks cancellation before decryption and during load.
func OpenModulesContext(ctx context.Context, key, box, aad []byte) (*Modules, error) {
	if err := contextStatus(ctx); err != nil {
		return nil, err
	}
	data, e := openData(kindModules, key, box, aad)
	if e != nil {
		return nil, e
	}
	defer clear(data)
	return LoadModulesContext(ctx, data)
}

// EvalSealed authenticates a source envelope, compiles it and executes it
// under the VM's per-call deadline. No plaintext fallback is attempted.
func (vm *VM) EvalSealed(ctx context.Context, key, box, aad []byte) (Value, error) {
	return vm.execute(ctx, func(r *run) Value {
		src, e := OpenSource(key, box, aad)
		if e != nil {
			panic(&Error{Kind: "PackageError", Message: e.Error(), Cause: e})
		}
		return r.eval(src)
	})
}

func checkSealInputs(key, aad []byte) error {
	if len(key) != KeySize {
		return ErrKeySize
	}
	if len(aad) > MaxAssociatedData {
		return fmt.Errorf("%w: associated data exceeds 64 KiB", ErrLimit)
	}
	return nil
}
func sealData(kind byte, key, data, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	box := make([]byte, sealHeader, sealHeader+len(data)+sealOverhead)
	copy(box, sealMagic)
	binary.BigEndian.PutUint16(box[4:], sealVersion)
	box[6], box[7] = kind, sealAESGCM
	binary.BigEndian.PutUint32(box[8:], uint32(len(data)))
	ad := append(box[:sealHeader:sealHeader], aad...)
	return sealGCM(block, box, data, ad)
}
func openData(kind byte, key, box, aad []byte) ([]byte, error) {
	if err := checkSealInputs(key, aad); err != nil {
		return nil, err
	}
	size := len(box) - sealHeader - sealOverhead
	if size < 0 || size > MaxOpcodeSize || kind == kindSource && size > maxSource ||
		string(box[:4]) != sealMagic || binary.BigEndian.Uint16(box[4:]) != sealVersion ||
		box[6] != kind || box[7] != sealAESGCM || binary.BigEndian.Uint32(box[8:]) != uint32(size) {
		return nil, ErrAuthentication
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	ad := append(box[:sealHeader:sealHeader], aad...)
	plain, err := openGCM(block, box[sealHeader:], ad)
	if err != nil {
		return nil, ErrAuthentication
	}
	return plain, nil
}
