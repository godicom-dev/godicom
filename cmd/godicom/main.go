package main

import (
	"fmt"
	"io"
	"os"

	"github.com/godicom-dev/godicom"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run dispatches one command and returns the process exit code. Everything
// below main returns rather than exits, so the error paths can be tested in
// process instead of through a subprocess.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 {
		printUsage(stdout)
		return 1
	}

	cmd := args[0]

	switch cmd {
	case "read", "show":
		return runShow(args[1:], stdout, stderr)
	case "readcopy":
		return runReadCopy(args[1:], stdout, stderr)
	case "json":
		return runJSON(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown command %q\n", cmd)
		printUsage(stdout)
		return 1
	}
}

// printUsage writes the command and flag summary. Every flag listed under "Flags
// for show and read" has to exist in newShowFlagSet, and every flag registered
// there has to be listed here; TestPrintUsageMatchesShowFlags checks both ways.
func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: godicom <command> [flags] [args...]")
	fmt.Fprintln(w, "Commands:")
	fmt.Fprintln(w, "  show [flags] <file>  - Display DICOM file (file meta + dataset)")
	fmt.Fprintln(w, "  read [flags] <file>  - Alias for show")
	fmt.Fprintln(w, "  readcopy <src> <dst> - Read then write DICOM file")
	fmt.Fprintln(w, "  json <file>          - Print the dataset as DICOM JSON")
	fmt.Fprintln(w, "Flags for show and read:")
	fmt.Fprintln(w, "  -no-meta             - Skip file meta information")
	fmt.Fprintln(w, "  -top                 - Restrict -t to the top level, skipping sequences")
	fmt.Fprintln(w, "  -debug               - Emit reader debug logs to stderr")
	fmt.Fprintln(w, "  -t <tag>             - Show only this tag; keyword or hex (repeatable)")
	fmt.Fprintln(w, "  -tag <tag>           - Alias for -t")
}

func runReadCopy(args []string, stdout, stderr io.Writer) int {
	if len(args) < 2 {
		fmt.Fprintln(stderr, "Usage: godicom readcopy <src> <dst>")
		return 1
	}
	src := args[0]
	dst := args[1]

	ds, err := godicom.ReadFile(src, nil)
	if err != nil {
		fmt.Fprintf(stderr, "Read error: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Read %d elements from %s\n", ds.Len(), src)

	if err := ds.SaveAs(dst, nil); err != nil {
		fmt.Fprintf(stderr, "Write error: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Written to %s\n", dst)

	ds2, err := godicom.ReadFile(dst, nil)
	if err != nil {
		fmt.Fprintf(stderr, "Re-read error: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Re-read %d elements from %s\n", ds2.Len(), dst)
	if ds.Len() != ds2.Len() {
		fmt.Fprintf(stderr, "Warning: element count changed %d -> %d\n", ds.Len(), ds2.Len())
		return 1
	}
	return 0
}
