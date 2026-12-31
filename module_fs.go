package php

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"strings"
)

// WithFS grants the VM permission to execute PHP source from fsys. Only
// mount trusted code. The host must confine links and symlinks, and handle
// concurrent access when sharing an FS. No filesystem is granted by default.
//
// WithModules wins at the same canonical path. Each successfully compiled
// file is pinned until Reset or ResetForReuse. A session can compile up to
// 1,024 files and 8 MiB of source, at most 1 MiB per file. For larger trees
// or shared caches, precompile the files with CompileFS.
//
// An FS implementing OpenContext(context.Context, string) (fs.File, error)
// receives the current execution context. A blocking FS must cooperate
// with cancellation. The VM cannot preempt a host operation.
func WithFS(fsys fs.FS) Option {
	return func(vm *VM) {
		if fsys == nil {
			vm.fsys = nil
			return
		}
		vm.fsys = &moduleFS{fsys: fsys}
	}
}

type moduleFS struct {
	fsys  fs.FS
	files map[string]*Program
	bytes int
}

const (
	maxSessionFiles  = 1024
	maxSessionSource = 8 << 20
)

func (s *moduleFS) compile(r *run, name string) *Program {
	if p := s.files[name]; p != nil {
		return p
	}
	// Bound both repeated misses and compile attempts, even if the
	// program catches a parse error. The logical allocation charge is an
	// estimate, not a limit on the Go heap used by the compiler or FS.
	r.step(1)
	r.alloc(256 + len(name))
	budget := min(int64(maxSource), int64(maxSessionSource-s.bytes), r.memory/8, r.steps)
	var consumed int
	src, found, err := readModule(r.context(), s.fsys, name, budget, &consumed)
	r.poll()
	// A failed read or close is catchable, so charge its bytes as well.
	r.step(int64(consumed))
	r.alloc(8 * consumed)
	if err != nil {
		if err == ErrLimit {
			limit("virtual module source budget exceeded")
		}
		e := hostFailure("HostError", "virtual module read failed", err)
		e.File = name
		panic(e)
	}
	if !found {
		return nil
	}
	r.checkDepth()
	if len(s.files) >= maxSessionFiles {
		limit("virtual module count exceeded")
	}

	// A short substring from a PHP path must not retain a much larger
	// input string through the session's cache or a declaration's file.
	name = strings.Clone(name)
	p, err := CompileFileContext(r.context(), name, src)
	if err != nil {
		panic(err)
	}
	r.poll()
	p.main.module = true
	table(&s.files)[name] = p
	s.bytes += len(src)
	return p
}

type contextOpener interface {
	OpenContext(context.Context, string) (fs.File, error)
}

// Only absence at open time allows a relative lookup or an include miss.
// A partial read, failed close, or policy denial must never execute source.
func readModule(ctx context.Context, fsys fs.FS, name string, budget int64, consumed *int) (src string, found bool, err error) {
	defer func() {
		if cause := recover(); cause != nil {
			src, found, err = "", false, hostPanic("HostError", "virtual filesystem panic", cause)
		}
	}()
	var f fs.File
	if opener, ok := fsys.(contextOpener); ok {
		f, err = opener.OpenContext(ctx, name)
	} else {
		f, err = fsys.Open(name)
	}
	if err != nil {
		failure, details := inspectFailure("HostError", "virtual module open failed", err, hostOpen)
		if details.missing && !failure.fatal() {
			return "", false, nil
		}
		return "", false, failure.Cause
	}
	defer func() {
		if e := f.Close(); e != nil {
			if err == nil {
				err = e
			} else {
				err = errors.Join(err, e)
			}
		}
	}()
	if err = ctx.Err(); err != nil {
		return "", false, err
	}
	info, err := f.Stat()
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() {
		return "", false, fs.ErrInvalid
	}
	if info.Size() > budget {
		return "", false, ErrLimit
	}
	// The reported size may be stale. Always enforce a streaming limit.
	b, err := io.ReadAll(io.LimitReader(moduleReader{ctx, f}, budget+1))
	if consumed != nil {
		*consumed = len(b)
	}
	if err != nil {
		return "", false, err
	}
	if int64(len(b)) > budget {
		return "", false, ErrLimit
	}
	return string(b), true, nil
}

type moduleReader struct {
	ctx  context.Context
	file fs.File
}

func (r moduleReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.file.Read(p)
	if n == 0 && err == nil {
		return 0, io.ErrNoProgress
	}
	return n, err
}
