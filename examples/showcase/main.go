// Command showcase runs all examples, a group (ranking), or one case
// (ranking/ties). Use -list to see available inputs.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/AliceSync/go-php/examples/showcase/rules"
)

type record struct {
	ID     string          `json:"id"`
	Input  json.RawMessage `json:"input"`
	Output json.RawMessage `json:"output"`
	Steps  int64           `json:"steps"`
	Depth  int             `json:"depth"`
}

func run(out io.Writer, filter string, list, asJSON bool) error {
	suite, err := rules.New(1, 0)
	if err != nil {
		return err
	}
	found := false
	for _, ex := range suite.Examples {
		for _, v := range ex.Variants {
			if filter != "" && filter != ex.Name && filter != v.ID {
				continue
			}
			found = true
			if list {
				_, err = fmt.Fprintf(out, "%-20s %s · %s\n", v.ID, ex.Title, v.Label)
			} else {
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				result, report, e := suite.Run(ctx, v.ID)
				cancel()
				if e != nil {
					return fmt.Errorf("%s: %w", v.ID, e)
				}
				if asJSON {
					err = json.NewEncoder(out).Encode(record{v.ID, json.RawMessage(v.Input), result, report.Stats.Steps, report.Stats.PeakDepth})
				} else {
					_, err = fmt.Fprintf(out, "%s  %s · %s  [%d steps, depth %d]\n  in   %s\n  out  %s\n",
						v.ID, ex.Title, v.Label, report.Stats.Steps, report.Stats.PeakDepth, v.Input, result)
				}
			}
			if err != nil {
				return err
			}
		}
	}
	if !found {
		return rules.ErrUnknown
	}
	return nil
}

func main() {
	list := flag.Bool("list", false, "show available scenario IDs")
	asJSON := flag.Bool("json", false, "emit one JSON object per case")
	flag.Parse()
	if flag.NArg() > 1 || *list && *asJSON {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(os.Stdout, flag.Arg(0), *list, *asJSON); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
