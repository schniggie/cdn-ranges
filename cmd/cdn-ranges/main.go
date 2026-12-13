package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	cdn_ranges "github.com/taythebot/cdn-ranges"
	"github.com/taythebot/cdn-ranges/provider"
)

var formats = []string{"txt", "csv", "json"}

type Output struct {
	Provider string `json:"provider"`
	Type     string `json:"type"`
	Range    string `json:"range"`
}

type providerFailure struct {
	name   string
	detail string
}

func main() {
	os.Exit(run())
}

func run() int {
	outputFlag := flag.String("output", "ranges.txt", "output file name")
	formatFlag := flag.String("format", "txt", "output format (txt, csv, json)")
	providerFlag := flag.String("provider", "", "provider name (case insensitive)")
	failuresFlag := flag.String("failures", "", "write failed provider names, one per line")
	listFlag := flag.Bool("list", false, "List available providers and exit")
	var v4Only, v6Only bool
	flag.BoolVar(&v4Only, "ipv4", false, "Fetch IPv4 ranges only")
	flag.BoolVar(&v4Only, "v4", false, "Alias for -ipv4")
	flag.BoolVar(&v6Only, "ipv6", false, "Fetch IPv6 ranges only")
	flag.BoolVar(&v6Only, "v6", false, "Alias for -ipv6")
	flag.Parse()
	v4Flag, v6Flag := &v4Only, &v6Only

	if *listFlag {
		for _, p := range provider.Providers {
			fmt.Println(strings.ToLower(p.Name()))
		}
		return 0
	}

	if !slices.Contains(formats, *formatFlag) {
		fmt.Println("[Fatal] Format must be one of (txt, csv, json)")
		return 1
	}

	providers := provider.Providers
	if *providerFlag != "" {
		var valid bool
		for _, p := range provider.Providers {
			if strings.ToLower(p.Name()) == strings.ToLower(*providerFlag) {
				valid = true
				providers = []provider.Provider{p}
				break
			}
		}

		if !valid {
			fmt.Println("[Fatal] Invalid provider. Check documentation for list of available providers")
			return 1
		}
	}

	if *outputFlag == "" {
		fmt.Println("[Fatal] Output file must be specified (-output <file>)")
		return 1
	}

	if *v4Flag {
		fmt.Println("[Info] Fetching only IPv4 ranges")
	} else if *v6Flag {
		fmt.Println("[Info] Fetching only IPv6 ranges")
	} else {
		fmt.Println("[Info] Fetching IPv4 and IPv6 ranges")
	}

	outputFile, err := os.Create(*outputFlag)
	if err != nil {
		fmt.Printf("[Fatal] Failed to create output file: %v\n", err)
		return 1
	}
	defer outputFile.Close()

	var (
		count    int // No atomic usage since writer thread is 1
		output   = make(chan Output, 1)
		queue    = make(chan provider.Provider, 4)
		writerWG sync.WaitGroup
	)

	// Output file write
	writerWG.Add(1)
	go func() {
		defer writerWG.Done()

		var csvWriter *csv.Writer
		if *formatFlag == "csv" {
			csvWriter = csv.NewWriter(outputFile)
			csvWriter.Write([]string{"provider", "type", "range"})
		}

		for o := range output {
			switch *formatFlag {
			case "txt":
				outputFile.WriteString(o.Range + "\n")
			case "json":
				j, _ := json.Marshal(o)
				outputFile.WriteString(string(j) + "\n")
			case "csv":
				csvWriter.Write([]string{o.Provider, o.Type, o.Range})
			}

			count++
		}

		if *formatFlag == "csv" {
			csvWriter.Flush()
		}
	}()

	go func() {
		for _, p := range providers {
			queue <- p
		}
		close(queue)
	}()

	var (
		failMu      sync.Mutex
		failures    []providerFailure
		workerWG    sync.WaitGroup
		ctx         = context.Background()
		noteFailure = func(name, detail string) {
			failMu.Lock()
			defer failMu.Unlock()
			failures = append(failures, providerFailure{name: name, detail: detail})
			fmt.Printf("[Warn] %s: %s\n", name, detail)
			if os.Getenv("GITHUB_ACTIONS") == "true" {
				fmt.Println(formatProviderWarning(name, detail))
			}
		}
	)

	for i := 0; i < 4; i++ {
		workerWG.Add(1)
		go func() {
			defer workerWG.Done()

			for p := range queue {
				fmt.Printf("[Info] Fetching %s ranges\n", p.Name())

				rawV4, rawV6, err := p.Fetch(ctx)
				if err != nil {
					noteFailure(p.Name(), fmt.Sprintf("failed to fetch ranges: %v", err))
					continue
				}

				v4, v6, err := cdn_ranges.Sanitize(append(rawV4, rawV6...))
				if err != nil {
					noteFailure(p.Name(), fmt.Sprintf("returned bad data: %v", err))
					continue
				}

				if len(v4)+len(v6) == 0 {
					fmt.Printf("[Warn] %s returned no ranges\n", p.Name())
				} else {
					fmt.Printf("[Info] Fetched %s: %d ipv4, %d ipv6\n", p.Name(), len(v4), len(v6))
				}

				if *v4Flag || (!*v4Flag && !*v6Flag) {
					for _, r := range v4 {
						output <- Output{
							Provider: p.Name(),
							Type:     "ipv4",
							Range:    r,
						}
					}
				}

				if *v6Flag || (!*v4Flag && !*v6Flag) {
					for _, r := range v6 {
						output <- Output{
							Provider: p.Name(),
							Type:     "ipv6",
							Range:    r,
						}
					}
				}
			}
		}()
	}

	workerWG.Wait()
	close(output)
	writerWG.Wait()

	slices.SortFunc(failures, func(a, b providerFailure) int {
		return strings.Compare(a.name, b.name)
	})

	if *failuresFlag != "" {
		var b strings.Builder
		for _, f := range failures {
			b.WriteString(f.name)
			b.WriteByte('\n')
		}
		if err := os.WriteFile(*failuresFlag, []byte(b.String()), 0o644); err != nil {
			fmt.Printf("[Fatal] Failed to write failures file: %v\n", err)
			return 1
		}
	}

	if len(providers) > 0 && len(failures) == len(providers) {
		fmt.Println("[Fatal] Failed to fetch ranges: every provider failed")
		for _, f := range failures {
			fmt.Printf("[Fatal] %s: %s\n", f.name, f.detail)
		}
		return 1
	}

	if len(failures) > 0 {
		names := make([]string, len(failures))
		for i, f := range failures {
			names[i] = f.name
		}
		fmt.Printf("[Warn] Finished with %d provider failure(s): %s\n", len(failures), strings.Join(names, ", "))
		fmt.Printf("[Info] Wrote %d ranges to %s\n", count, *outputFlag)
		return 2
	}

	fmt.Printf("[Info] Successfully downloaded %d ranges in %s\n", count, *outputFlag)
	return 0
}

// formatProviderWarning is a GitHub Actions workflow command. %, CR and LF
// are escaped so a provider error cannot break out of the annotation.
func formatProviderWarning(name, detail string) string {
	return "::warning title=" + name + "::" + name + ": " + workflowCommandEscape(detail)
}

func workflowCommandEscape(s string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(s)
}
