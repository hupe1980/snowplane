// Command tfimport turns a local raw v4 snapshot into an observation bundle.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"

	"k8s.io/apimachinery/pkg/util/validation"
)

type options struct {
	state, out, provider, namespace string
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout))
}

// Never send parser errors, paths, or untrusted values to the console.
func run(args []string, out io.Writer) int {
	result := summary{Version: 1, Outcome: "error", Reasons: make(map[string]int)}
	finish := func(code int, reason string) int {
		if reason != "" {
			result.Reasons[reason]++
		}
		if code == 1 {
			result.Outcome = "error"
		}
		if err := json.NewEncoder(out).Encode(result); err != nil {
			return 1
		}
		return code
	}
	var opts options
	var check bool
	flags := flag.NewFlagSet("tfimport", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.BoolVar(&check, "check", false, "validate and summarize without writing a bundle (omit -out)")
	flags.StringVar(&opts.state, "state", "", "local raw Terraform state v4 snapshot")
	flags.StringVar(&opts.out, "out", "", "new private output directory")
	flags.StringVar(&opts.provider, "provider", "", "target ProviderConfig name")
	flags.StringVar(&opts.namespace, "namespace", "", "target namespace")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || opts.state == "" || (check == (opts.out != "")) ||
		len(validation.IsDNS1123Subdomain(opts.provider)) != 0 || len(validation.IsDNS1123Label(opts.namespace)) != 0 {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(out)
			flags.PrintDefaults()
			return 0
		}
		return finish(1, "usage")
	}

	data, err := readSnapshot(opts.state)
	if err != nil {
		return finish(1, "readFailed")
	}
	report := review(data, opts)
	result = report.Summary
	if result.Outcome == "blocked" {
		return finish(2, "")
	}
	reportBytes, docs, err := report.encode()
	if err != nil {
		return finish(1, "serializationFailed")
	}
	if check {
		result.Outcome = "checked"
		return finish(0, "")
	}
	if err := publish(opts.out, reportBytes, docs, stageFile); err != nil {
		return finish(1, "publicationFailed")
	}
	result.Outcome = "published"
	return finish(0, "")
}
