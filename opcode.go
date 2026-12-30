package php

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
)

// OpcodeVersion identifies this library's portable format, independent of
// the PHP and Go versions. It is not a Zend op_array or a native executable.
const OpcodeVersion = 1

// Feature flags live in header byte 7. Readers predating intersection
// types require this byte to be zero, so they cannot silently interpret
// A&B as a single class name. Images with no new types remain identical.
const imageIntersections byte = 1

// MaxOpcodeSize includes header and checksum. An independent limit applies
// to decoded structures, so an attacker cannot force huge slice allocations
// by setting a count in a tiny file.
const MaxOpcodeSize = 32 << 20
const (
	imageMagic    = "GPHO"
	imageHeader   = 12
	imageTrailer  = sha256.Size
	kindProgram   = 1
	kindModules   = 2
	kindSource    = 3
	maxRecords    = 1 << 20
	maxImageDepth = 256
	maxImageText  = 2 << 20
	maxImageHeap  = 128 << 20
)

var (
	// ErrOpcode indicates malformed, damaged or unsupported portable bytecode.
	ErrOpcode = errors.New("invalid PHP opcode image")
	// ErrOpcodeVersion means the package must be rebuilt for this runtime.
	ErrOpcodeVersion = fmt.Errorf("%w: incompatible version", ErrOpcode)
)

type formatFailure string

func invalid(reason string) { panic(formatFailure(reason)) }
func requireImage(ok bool, reason string) {
	if !ok {
		invalid(reason)
	}
}
func imageError(x any) error {
	switch e := x.(type) {
	case formatFailure:
		return fmt.Errorf("%w: %s", ErrOpcode, e)
	case *Error:
		return e
	case error:
		if errors.Is(e, ErrOpcode) {
			return e
		}
	}
	// No input values or implementation panic strings in diagnostics.
	return ErrOpcode
}

type imageMeter struct {
	cost     int
	features byte
}

func (m *imageMeter) bill(n, unit int) {
	if n < 0 || n > maxRecords || n > (maxImageHeap-m.cost)/unit {
		invalid("structure budget")
	}
	m.cost += n * unit
}
func (m *imageMeter) text(n int) {
	if n < 0 || n > maxImageText || n > maxImageHeap-m.cost {
		invalid("string budget")
	}
	m.cost += n
}

// MarshalBinary encodes an immutable program. A checksum detects accidental
// damage only. Never accept unauthenticated executable code from an
// untrusted party. Prefer Seal for distribution.
func (p *Program) MarshalBinary() ([]byte, error) { return marshalImage(kindProgram, p, nil) }

// MarshalBinary stores the complete virtual module set, in path order.
func (m *Modules) MarshalBinary() ([]byte, error) { return marshalImage(kindModules, nil, m) }

func marshalImage(kind byte, p *Program, m *Modules) (out []byte, err error) {
	defer func() {
		if x := recover(); x != nil {
			out = nil
			err = imageError(x)
		}
	}()
	w := imageWriter{buf: make([]byte, imageHeader, 512)}
	if kind == kindProgram {
		requireImage(!p.IsZero() && !p.main.module, "missing program")
		w.program(p)
	} else {
		requireImage(m != nil, "missing modules")
		w.count(len(m.files), 128)
		for _, n := range m.names() {
			w.program(m.files[n])
		}
	}
	b := w.buf
	requireImage(len(b) <= MaxOpcodeSize-imageTrailer, "image too large")
	copy(b, imageMagic)
	binary.BigEndian.PutUint16(b[4:], OpcodeVersion)
	b[6], b[7] = kind, w.features
	binary.BigEndian.PutUint32(b[8:], uint32(len(b)-imageHeader))
	sum := sha256.Sum256(b)
	return append(b, sum[:]...), nil
}

// LoadProgram loads a trusted, checksummed compiler cache. No PHP source
// parsing, VM initialization or host calls occur during decoding.
func LoadProgram(b []byte) (*Program, error) { return LoadProgramContext(nil, b) }

// LoadProgramContext observes cancellation while decoding a trusted cache.
func LoadProgramContext(ctx context.Context, b []byte) (*Program, error) {
	p, _, e := decodeImage(ctx, b, kindProgram)
	return p, e
}

// LoadModules loads a trusted, checksummed set of precompiled modules.
func LoadModules(b []byte) (*Modules, error) { return LoadModulesContext(nil, b) }

// LoadModulesContext observes cancellation while loading a module set.
func LoadModulesContext(ctx context.Context, b []byte) (*Modules, error) {
	_, m, e := decodeImage(ctx, b, kindModules)
	return m, e
}

func decodeImage(ctx context.Context, b []byte, kind byte) (p *Program, m *Modules, err error) {
	defer func() {
		if x := recover(); x != nil {
			p, m, err = nil, nil, imageError(x)
		}
	}()
	var g *compileGuard
	if ctx != nil {
		g = &compileGuard{ctx, contextDeadline(ctx)}
		g.poll()
	}
	requireImage(len(b) >= imageHeader+imageTrailer && len(b) <= MaxOpcodeSize, "image size")
	requireImage(string(b[:4]) == imageMagic && b[6] == kind, "header or package type")
	if binary.BigEndian.Uint16(b[4:]) != OpcodeVersion || b[7]&^imageIntersections != 0 {
		panic(ErrOpcodeVersion)
	}
	body := b[:len(b)-imageTrailer]
	requireImage(binary.BigEndian.Uint32(b[8:]) == uint32(len(body)-imageHeader), "payload size")
	hash := sha256.New()
	for rest := body; len(rest) > 0; {
		n := min(65536, len(rest))
		hash.Write(rest[:n])
		rest = rest[n:]
		g.poll()
	}
	var digest [sha256.Size]byte
	requireImage(bytes.Equal(hash.Sum(digest[:0]), b[len(body):]), "checksum")
	d := imageReader{buf: body[imageHeader:], guard: g}
	if kind == kindProgram {
		p = d.program(false)
	} else {
		count := d.count(128)
		m = &Modules{files: make(map[string]*Program, count)}
		prev := ""
		for i := 0; i < count; i++ {
			file := d.program(true)
			name := file.main.file
			requireImage(validFile(name) && name > prev, "invalid or duplicate path")
			m.files[name] = file
			prev = name
		}
	}
	requireImage(len(d.buf) == 0, "trailing data")
	requireImage(d.features == b[7], "inconsistent type features")
	// Optional, reconstructed metadata only uses remaining image budget.
	// Skip the optimization if it would reject a previously valid package.
	if maxImageHeap-d.cost >= classPlanReserve {
		if p != nil {
			p.prepareClasses()
		} else if len(m.files) <= (maxImageHeap-d.cost)/classPlanReserve {
			for _, file := range m.files {
				g.poll()
				file.prepareClasses()
			}
		}
	}
	g.poll()
	return p, m, nil
}
