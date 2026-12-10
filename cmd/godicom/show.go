package main

import (
	"flag"
	"fmt"
	"io"
	"log/slog"

	"github.com/godicom-dev/godicom"
)

type showOptions struct {
	noMeta      bool
	topLevel    bool
	tagKeywords []string
}

// newShowFlagSet registers the flags for show and read. Kept separate from
// runShow so a test can enumerate them and check printUsage against the real set
// rather than against a hand-maintained copy of it.
func newShowFlagSet(opts *showOptions, debug *bool) *flag.FlagSet {
	// ContinueOnError so a bad flag is a return code the test can see, rather
	// than an exit from inside the flag package. runShow sends the message to
	// its own stderr.
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	fs.BoolVar(&opts.noMeta, "no-meta", false, "skip file meta information")
	fs.BoolVar(&opts.topLevel, "top", false, "restrict -t to top-level elements instead of searching inside sequences")
	fs.BoolVar(debug, "debug", false, "emit godicom reader debug logs to stderr")
	fs.Func("t", "show only elements with this tag (keyword or hex; repeatable)", func(s string) error {
		opts.tagKeywords = append(opts.tagKeywords, s)
		return nil
	})
	fs.Func("tag", "alias for -t", func(s string) error {
		opts.tagKeywords = append(opts.tagKeywords, s)
		return nil
	})
	return fs
}

func runShow(args []string, stdout, stderr io.Writer) int {
	opts := showOptions{}
	var debug bool
	fs := newShowFlagSet(&opts, &debug)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	rest := fs.Args()
	if len(rest) < 1 {
		fmt.Fprintln(stderr, "Usage: godicom show [-debug] [-no-meta] [-top] [-t tag]... <file>")
		return 1
	}

	readOpts := (*godicom.ReadOptions)(nil)
	if debug {
		h := slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelDebug})
		readOpts = &godicom.ReadOptions{Logger: slog.New(h)}
	}

	ds, err := godicom.ReadFile(rest[0], readOpts)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return 1
	}

	filterTags, err := parseShowTags(opts.tagKeywords)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return 1
	}

	if err := writeShow(stdout, ds, opts, filterTags); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return 1
	}
	return 0
}

func parseShowTags(keywords []string) (map[godicom.Tag]struct{}, error) {
	if len(keywords) == 0 {
		return nil, nil
	}
	tags := make(map[godicom.Tag]struct{}, len(keywords))
	for _, keyword := range keywords {
		tag, err := godicom.ParseTag(keyword)
		if err != nil {
			return nil, err
		}
		tags[tag] = struct{}{}
	}
	return tags, nil
}

func writeShow(w io.Writer, ds *godicom.FileDataset, opts showOptions, filterTags map[godicom.Tag]struct{}) error {
	fmt.Fprintf(w, "File: %s\n", ds.Filename)

	if !opts.noMeta && ds.FileMeta != nil && ds.FileMeta.Len() > 0 {
		fmt.Fprintln(w, "--- File Meta ---")
		if len(filterTags) == 0 {
			for _, elem := range ds.FileMeta.Iter() {
				fmt.Fprintln(w, elem)
			}
		} else {
			printMatchingElements(w, ds.FileMeta.Dataset, filterTags, true)
		}
		if ts, ok := ds.FileMeta.GetString(godicom.MustTag("TransferSyntaxUID")); ok && len(filterTags) == 0 {
			fmt.Fprintf(w, "Transfer Syntax: %s\n", ts)
		}
		fmt.Fprintln(w, "--- Dataset ---")
	}

	if len(filterTags) == 0 {
		fmt.Fprintf(w, "Elements: %d\n", ds.Len())
		for _, elem := range ds.Iter() {
			fmt.Fprintln(w, elem)
		}
		return nil
	}

	count := printMatchingElements(w, ds.Dataset, filterTags, !opts.topLevel)
	fmt.Fprintf(w, "Matching elements: %d\n", count)
	return nil
}

func hasTag(tags map[godicom.Tag]struct{}, tag godicom.Tag) bool {
	_, ok := tags[tag]
	return ok
}

func printMatchingElements(w io.Writer, ds *godicom.Dataset, filterTags map[godicom.Tag]struct{}, recursive bool) int {
	count := 0
	visit := func(_ *godicom.Dataset, elem *godicom.Element) {
		if !hasTag(filterTags, elem.Tag) {
			return
		}
		fmt.Fprintln(w, elem)
		count++
	}
	if recursive {
		ds.Walk(visit, true)
		return count
	}
	for _, elem := range ds.Iter() {
		visit(ds, elem)
	}
	return count
}
