package main

import (
	"flag"
	"fmt"
	"io"

	"github.com/godicom-dev/godicom"
	"github.com/godicom-dev/godicom/dicomjson"
)

// runJSON prints one DICOM file as DICOM JSON (PS3.18 Annex F), the form
// dicomjson.MarshalDataset produces.
func runJSON(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("json", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	rest := fs.Args()
	if len(rest) < 1 {
		fmt.Fprintln(stderr, "Usage: godicom json <file>")
		return 1
	}

	ds, err := godicom.ReadFile(rest[0], nil)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return 1
	}
	data, err := dicomjson.MarshalDataset(ds.Dataset)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, string(data))
	return 0
}
