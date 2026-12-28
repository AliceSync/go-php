// Package rules shares the same embedded PHP programs and fixed inputs
// between the showcase command and the local web application.
package rules

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	php "github.com/AliceSync/go-php"
	"github.com/AliceSync/go-php/pool"
)

//go:embed dispatch.php ranking.php stream.php review.php state.php freight.php build.php stock.php
var files embed.FS

type Source struct{ Name, Code string }
type Variant struct{ ID, Label, Input string }
type Example struct {
	Name, Title, Note string
	Variants          []Variant
	Files             []Source
}

type Suite struct {
	Examples []Example // Read-only display metadata. Run uses a separate allowlist.
	Entry    Source
	jobs     map[string]php.Value
	workers  *pool.Pool
}

var ErrUnknown = errors.New("unknown example")

func zoneFee(zone string) int64 {
	switch zone {
	case "local":
		return 800
	case "remote":
		return 1500
	}
	return 0
}

func bind(vm *php.VM) error {
	return vm.Bind("go_zone_fee", zoneFee)
}

func New(size, waiting int) (*Suite, error) {
	s := &Suite{jobs: make(map[string]php.Value)}
	entry, err := files.ReadFile("dispatch.php")
	if err != nil {
		return nil, err
	}
	s.Entry = Source{"dispatch.php", string(entry)}
	program, err := php.CompileFile(s.Entry.Name, s.Entry.Code)
	if err != nil {
		return nil, err
	}
	modules := make(map[string]string)
	for _, sc := range catalog() {
		ex := Example{Name: sc.name, Title: sc.title, Note: sc.note}
		names := []string{sc.name + ".php"}
		if sc.name == "review" {
			names = append(names, "state.php")
		}
		for _, name := range names {
			src, err := files.ReadFile(name)
			if err != nil {
				return nil, err
			}
			modules[name] = string(src)
			ex.Files = append(ex.Files, Source{name, modules[name]})
		}
		for _, v := range sc.samples {
			id := sc.name + "/" + v.id
			data, err := php.FromGo(v.input)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", id, err)
			}
			b, err := json.Marshal(v.input)
			if err != nil {
				return nil, err
			}
			s.jobs[id] = php.List(php.String(sc.name), data)
			ex.Variants = append(ex.Variants, Variant{id, v.label, string(b)})
		}
		s.Examples = append(s.Examples, ex)
	}
	m, err := php.CompileModules(modules)
	if err != nil {
		return nil, err
	}
	s.workers, err = pool.New(pool.Config{
		Program: program, Modules: m, Bind: bind, Size: size, MaxWaiting: waiting,
		Limits: php.Limits{
			MaxSteps: 50000, MaxDepth: 48, MaxMemory: 1 << 20,
			MaxArray: 512, MaxOutput: 256, Timeout: 100 * time.Millisecond,
		},
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}
