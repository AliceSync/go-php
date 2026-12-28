// Command gophp packages PHP scripts for the embedded Go runtime. It never
// executes scripts, launches a PHP CLI or follows a PHP require on disk.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	php "github.com/AliceSync/go-php"
)

const usage = `gophp keygen -out FILE
gophp pack -key FILE [-aad LABEL] [-mode program|modules|source] -out FILE INPUT...
gophp disasm -key FILE [-aad LABEL] [-mode program|modules|source] FILE

Use -plain instead of -key only for a trusted local opcode cache.
Module names must be explicit, relative, slash-separated paths.
Use -name to set the virtual name of a single input script.
Outputs are private files created exclusively. No script is executed.
`

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "gophp:", err)
		os.Exit(1)
	}
}

type options struct {
	key, out, mode, aad, name string
	plain                     bool
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, err := io.WriteString(out, usage)
		return err
	}
	cmd := args[0]
	flags := flag.NewFlagSet(cmd, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var o options
	switch cmd {
	case "keygen", "pack", "disasm":
	default:
		return errors.New("unknown command, use gophp help")
	}
	if cmd != "disasm" {
		flags.StringVar(&o.out, "out", "", "new output path")
	}
	if cmd != "keygen" {
		flags.StringVar(&o.mode, "mode", "program", "program, modules or source")
		flags.StringVar(&o.key, "key", "", "private binary key file")
		flags.StringVar(&o.aad, "aad", "", "application-specific public label")
		flags.BoolVar(&o.plain, "plain", false, "trusted plaintext opcode cache")
		if cmd == "pack" {
			flags.StringVar(&o.name, "name", "", "virtual script name")
		}
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, err = io.WriteString(out, usage)
			return err
		}
		return err
	}
	files := flags.Args()
	if cmd != "disasm" && o.out == "" {
		return errors.New("missing -out")
	}
	if cmd == "keygen" {
		if len(files) != 0 {
			return errors.New("unexpected keygen argument")
		}
		key, err := php.GenerateKey()
		if err != nil {
			return err
		}
		defer clear(key)
		return writeNew(o.out, key)
	}
	if o.mode != "program" && o.mode != "modules" && o.mode != "source" {
		return errors.New("unknown package mode")
	}
	if o.plain && (o.key != "" || o.aad != "" || o.mode == "source") {
		return errors.New("-plain is only valid for a local opcode cache without key or AAD")
	}
	if len(files) == 0 || (cmd == "disasm" || o.mode != "modules") && len(files) != 1 {
		return errors.New("wrong number of input files")
	}
	if o.name != "" && o.mode != "program" {
		return errors.New("-name requires program mode")
	}
	var key []byte
	if !o.plain {
		if o.key == "" {
			return errors.New("provide -key FILE for authenticated encryption")
		}
		b, err := readRegular(o.key, php.KeySize, true)
		if err != nil {
			return err
		}
		defer clear(b)
		if len(b) != php.KeySize {
			return php.ErrKeySize
		}
		key = b
	}
	if cmd == "disasm" {
		data, err := readRegular(files[0], php.MaxSealedSize, false)
		if err != nil {
			return err
		}
		return o.list(key, data, out)
	}
	data, err := o.pack(key, files)
	if err != nil {
		return err
	}
	return writeNew(o.out, data)
}

func (o options) pack(key []byte, names []string) ([]byte, error) {
	aad := []byte(o.aad)
	if o.mode == "modules" {
		src := make(map[string]string, len(names))
		total := 0
		for _, n := range names {
			if !fs.ValidPath(n) || n == "." || strings.ContainsAny(n, "\\:\x00") {
				return nil, errors.New("invalid module path")
			}
			if _, ok := src[n]; ok {
				return nil, errors.New("duplicate module path")
			}
			// Work in a trusted build directory. Reject links in module parents
			// as well as the final component. No directory traversal or globs.
			for parent := filepath.Dir(n); parent != "."; parent = filepath.Dir(parent) {
				info, err := os.Lstat(parent)
				if err != nil {
					return nil, err
				}
				if !info.IsDir() {
					return nil, fmt.Errorf("module parent %q is not a directory", parent)
				}
			}
			b, err := readRegular(n, 1<<20, false)
			if err != nil {
				return nil, err
			}
			total += len(b)
			if total > php.MaxOpcodeSize {
				return nil, errors.New("combined module source exceeds 32 MiB")
			}
			src[n] = string(b)
		}
		m, err := php.CompileModules(src)
		if err != nil {
			return nil, err
		}
		if o.plain {
			return m.MarshalBinary()
		}
		return m.Seal(key, aad)
	}
	b, err := readRegular(names[0], 1<<20, false)
	if err != nil {
		return nil, err
	}
	if o.mode == "source" {
		return php.SealSource(key, string(b), aad)
	}
	name := o.name
	if name == "" {
		name = filepath.Base(names[0])
	}
	p, err := php.CompileFile(name, string(b))
	if err != nil {
		return nil, err
	}
	if o.plain {
		return p.MarshalBinary()
	}
	return p.Seal(key, aad)
}

func (o options) list(key, data []byte, out io.Writer) error {
	aad := []byte(o.aad)
	var code interface{ Disassemble(io.Writer) error }
	var err error
	switch o.mode {
	case "modules":
		if o.plain {
			code, err = php.LoadModules(data)
		} else {
			code, err = php.OpenModules(key, data, aad)
		}
	case "program":
		if o.plain {
			code, err = php.LoadProgram(data)
		} else {
			code, err = php.OpenProgram(key, data, aad)
		}
	case "source":
		src, e := php.OpenSource(key, data, aad)
		if e != nil {
			return e
		}
		code, err = php.Compile(src)
	}
	if err != nil {
		return err
	}
	return code.Disassemble(out)
}

func readRegular(path string, limit int, private bool) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > int64(limit) {
		return nil, fmt.Errorf("expected a regular file of at most %d bytes", limit)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, actual) || !actual.Mode().IsRegular() {
		return nil, errors.New("input changed while opening")
	}
	if private && runtime.GOOS != "windows" && actual.Mode().Perm()&0077 != 0 {
		return nil, errors.New("key file must be private, e.g. mode 0600")
	}
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil || len(b) > limit {
		clear(b)
		return nil, errors.New("failed to read bounded input")
	}
	return b, nil
}
func writeNew(name string, b []byte) error {
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}
