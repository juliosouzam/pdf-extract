package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

var (
	errUsage    = errors.New("invalid command arguments")
	errReported = errors.New("command error already reported")
)

func main() {
	err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return
	}
	exitCode := 1
	if errors.Is(err, errUsage) {
		exitCode = 2
	} else if errors.Is(err, errPartialExtraction) {
		exitCode = 3
	}
	if !errors.Is(err, errReported) {
		_, _ = fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(exitCode)
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		usage(stderr)
		return errUsage
	}
	if args[0] != "extract" {
		usage(stderr)
		return errUsage
	}
	return runExtract(args[1:], stdin, stdout, stderr)
}

func usage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Uso: ocr extract -input arquivo [-output documento.md] [-layout-json documento.json]")
}
