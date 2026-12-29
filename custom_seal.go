package php

import (
	"context"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
)

const (
	opcodeCipherMagic   = "GPHA"
	opcodeCipherVersion = 1
	opcodeCipherHeader  = 16
	maxCipherNonce      = 32
	maxCipherOverhead   = 256

	// MaxOpcodeKeyID is the byte limit for a public key identifier.
	MaxOpcodeKeyID = 128
	// MaxOpcodeEnvelopeSize bounds an entire OpcodeCipher package.
	MaxOpcodeEnvelopeSize = opcodeCipherHeader + MaxOpcodeKeyID + maxCipherNonce + MaxOpcodeSize + maxCipherOverhead
)

// ErrOpcodeCipher indicates an invalid sealing configuration or a failed
// seal. Errors returned by a key service may contain secrets and are private.
var ErrOpcodeCipher = errors.New("PHP opcode cipher unavailable or invalid")

// OpcodeCipher protects Program and Modules images with a host-selected
// [cipher.AEAD]. Its GPHA format is independent of the built-in GPHS format.
// The host must use a trusted implementation with fixed ciphertext expansion
// of 16..256 bytes, and either a 12..32 byte uniformly random nonce or a
// zero NonceSize for a provider that generates its own secure nonces.
//
// Resolve must bind each ID to one key and algorithm and enforce the host's
// tenant and rotation policy. Use a concurrency-safe resolver returning a
// fresh or concurrency-safe AEAD. Do not mutate this config during use.
type OpcodeCipher struct {
	// KeyID is used only for sealing. It starts with an ASCII letter or
	// digit and may also contain dots, underscores and hyphens.
	KeyID string
	// Resolve receives an UNAUTHENTICATED ID when opening. Only allow
	// configured IDs. Never use this input directly as a path, resource
	// name or URL. The context is non-nil and must bound external I/O.
	Resolve func(ctx context.Context, id string) (cipher.AEAD, error)
}

// SealProgram encrypts and authenticates a compiled program. Supply the
// same external associated data on open. It is not stored in the package.
func (c OpcodeCipher) SealProgram(ctx context.Context, p *Program, aad []byte) ([]byte, error) {
	return c.seal(ctx, kindProgram, p.MarshalBinary, aad)
}

// SealModules protects all compiled files together under one key.
func (c OpcodeCipher) SealModules(ctx context.Context, m *Modules, aad []byte) ([]byte, error) {
	return c.seal(ctx, kindModules, m.MarshalBinary, aad)
}

// OpenProgram authenticates a GPHA program and verifies its bytecode.
// Neither a missing key nor an authentication failure triggers a fallback.
func (c OpcodeCipher) OpenProgram(ctx context.Context, box, aad []byte) (*Program, error) {
	data, err := c.open(ctx, kindProgram, box, aad)
	if err != nil {
		return nil, err
	}
	defer clear(data)
	return LoadProgramContext(ctx, data)
}

// OpenModules authenticates a GPHA module set and verifies its bytecode.
func (c OpcodeCipher) OpenModules(ctx context.Context, box, aad []byte) (*Modules, error) {
	data, err := c.open(ctx, kindModules, box, aad)
	if err != nil {
		return nil, err
	}
	defer clear(data)
	return LoadModulesContext(ctx, data)
}

func validOpcodeKeyID(id string) bool {
	if len(id) == 0 || len(id) > MaxOpcodeKeyID {
		return false
	}
	for i := 0; i < len(id); i++ {
		ch := id[i]
		if ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' {
			continue
		}
		if i == 0 || ch != '.' && ch != '_' && ch != '-' {
			return false
		}
	}
	return true
}

func validCipherSizes(nonce, overhead int) bool {
	return (nonce == 0 || nonce >= 12 && nonce <= maxCipherNonce) && overhead >= 16 && overhead <= maxCipherOverhead
}

// Keep the authenticated prefix separate from the AEAD destination.
func opcodeCipherAAD(prefix, aad []byte) []byte {
	ad := make([]byte, len(prefix)+len(aad))
	copy(ad, prefix)
	copy(ad[len(prefix):], aad)
	return ad
}

func (c OpcodeCipher) seal(ctx context.Context, kind byte, marshal func() ([]byte, error), aad []byte) (out []byte, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := contextStatus(ctx); err != nil {
		return nil, err
	}
	if len(aad) > MaxAssociatedData {
		return nil, ErrLimit
	}
	if c.Resolve == nil || !validOpcodeKeyID(c.KeyID) {
		return nil, ErrOpcodeCipher
	}
	// A panic in the host resolver or AEAD must not expose key material.
	defer func() {
		if recover() != nil {
			out, err = nil, ErrOpcodeCipher
		}
	}()
	a, err := c.Resolve(ctx, c.KeyID)
	if err := contextStatus(ctx); err != nil {
		return nil, err
	}
	if err != nil || a == nil {
		return nil, ErrOpcodeCipher
	}
	n, overhead := a.NonceSize(), a.Overhead()
	if !validCipherSizes(n, overhead) {
		return nil, ErrOpcodeCipher
	}
	data, err := marshal()
	if err != nil {
		return nil, err
	}
	defer clear(data)
	if err := contextStatus(ctx); err != nil {
		return nil, err
	}
	if len(data) > MaxOpcodeSize {
		return nil, ErrLimit
	}

	// The authenticated prefix has fixed-width lengths. It binds the kind,
	// version, public identifier and nonce to the caller's independent AAD.
	end := opcodeCipherHeader + len(c.KeyID)
	prefix := end + n
	size := prefix + len(data) + overhead
	box := make([]byte, prefix, size)
	copy(box, opcodeCipherMagic)
	binary.BigEndian.PutUint16(box[4:], opcodeCipherVersion)
	box[6], box[7], box[8] = kind, byte(len(c.KeyID)), byte(n)
	// Byte 9 is reserved and remains zero.
	binary.BigEndian.PutUint16(box[10:], uint16(overhead))
	binary.BigEndian.PutUint32(box[12:], uint32(len(data)))
	copy(box[opcodeCipherHeader:], c.KeyID)
	nonce := box[end:prefix:prefix]
	if _, err := rand.Read(nonce); err != nil {
		return nil, ErrOpcodeCipher
	}
	ad := opcodeCipherAAD(box, aad)
	defer clear(ad)
	box = a.Seal(box, nonce, data, ad)
	if err := contextStatus(ctx); err != nil {
		return nil, err
	}
	if len(box) != size {
		return nil, ErrOpcodeCipher
	}
	return box, nil
}

func (c OpcodeCipher) open(ctx context.Context, kind byte, box, aad []byte) (out []byte, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := contextStatus(ctx); err != nil {
		return nil, err
	}
	if len(aad) > MaxAssociatedData {
		return nil, ErrLimit
	}
	if len(box) < opcodeCipherHeader || len(box) > MaxOpcodeEnvelopeSize ||
		string(box[:4]) != opcodeCipherMagic || binary.BigEndian.Uint16(box[4:]) != opcodeCipherVersion ||
		box[6] != kind || box[9] != 0 {
		return nil, ErrAuthentication
	}

	idSize, n := int(box[7]), int(box[8])
	overhead := int(binary.BigEndian.Uint16(box[10:]))
	size := binary.BigEndian.Uint32(box[12:])
	end := opcodeCipherHeader + idSize
	prefix := end + n
	if idSize > MaxOpcodeKeyID || !validCipherSizes(n, overhead) || size < imageHeader+imageTrailer || size > MaxOpcodeSize ||
		prefix+int(size)+overhead != len(box) {
		return nil, ErrAuthentication
	}
	id := string(box[opcodeCipherHeader:end])
	if c.Resolve == nil || !validOpcodeKeyID(id) {
		return nil, ErrAuthentication
	}
	defer func() {
		if recover() != nil {
			out, err = nil, ErrAuthentication
		}
	}()
	a, err := c.Resolve(ctx, id)
	if err := contextStatus(ctx); err != nil {
		return nil, err
	}
	if err != nil || a == nil || a.NonceSize() != n || a.Overhead() != overhead {
		return nil, ErrAuthentication
	}
	ad := opcodeCipherAAD(box[:prefix], aad)
	defer clear(ad)
	data, err := a.Open(nil, box[end:prefix:prefix], box[prefix:], ad)
	if err := contextStatus(ctx); err != nil {
		clear(data)
		return nil, err
	}
	if err != nil || len(data) != int(size) {
		clear(data)
		return nil, ErrAuthentication
	}
	return data, nil
}
