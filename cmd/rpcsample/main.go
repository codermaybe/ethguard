// Command rpcsample captures versioned, redacted JSON-RPC wire observations.
// It records evidence; it does not decide whether a provider is compatible.
package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/codermaybe/ethguard/internal/diagnostics/rpcsample"
)

func main() {
	planPath := flag.String("plan", "", "path to a v1 sample plan (required)")
	outDir := flag.String("out", "", "new or existing output directory (required)")
	timeout := flag.Duration("timeout", 30*time.Second, "timeout for each HTTP request")
	maxBytes := flag.Int64("max-response-bytes", 0, "response byte limit; non-positive uses the default 32 MiB limit")
	scenario := flag.String("scenario", "", "optional capture scenario: transaction")
	flag.Parse()
	if *planPath == "" || *outDir == "" {
		flag.Usage()
		os.Exit(2)
	}
	plan, err := rpcsample.LoadPlan(*planPath)
	if err != nil {
		fail("load plan: %v", err)
	}
	collector := rpcsample.Collector{Client: &http.Client{Timeout: *timeout}, MaxResponseBytes: *maxBytes}
	var index rpcsample.Index
	switch *scenario {
	case "":
		index, err = collector.Collect(context.Background(), plan, *outDir)
	case "transaction":
		index, err = collector.CollectTransaction(context.Background(), plan, *outDir)
	default:
		fail("unknown scenario %q", *scenario)
	}
	if err != nil {
		fail("collect: %v", err)
	}
	fmt.Printf("recorded %d observations in %s; compatibility remains unassessed\n", len(index.Records), *outDir)
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "rpcsample: "+format+"\n", args...)
	os.Exit(1)
}
