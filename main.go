package kwyte

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
)

// Main is the command line of a tool, with the commands dev and build. It ends the program.
//
//	go run ./tool dev [-addr localhost:8080]
//	go run ./tool build [-out dist] [-manifest manifest.json] [-dev]
func Main(cfg Config) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := run(ctx, cfg, os.Args[1:], os.Stderr)
	if errors.Is(err, errUsage) {
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

var errUsage = errors.New("wrong usage")

func run(ctx context.Context, cfg Config, args []string, messages io.Writer) error {
	command := ""
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(messages)
	parse := func() error {
		if err := flags.Parse(args); err != nil {
			return errUsage // it says why
		}
		if flags.NArg() > 0 {
			flags.Usage()
			return errUsage
		}
		return nil
	}
	switch command {
	case "dev":
		addr := flags.String("addr", "localhost:8080", "`address` to listen on")
		if err := parse(); err != nil {
			return err
		}
		return Serve(ctx, cfg, *addr)
	case "build":
		o := BuildOptions{}
		flags.StringVar(&o.Out, "out", "dist", "`directory` for the output")
		flags.StringVar(&o.Manifest, "manifest", "manifest.json", "`name` of the manifest in the output, or - for none, if nothing in Go reads it")
		flags.BoolVar(&o.Development, "dev", false, "write output that is easy to read")
		if err := parse(); err != nil {
			return err
		}
		if _, err := Build(ctx, cfg, o); err != nil {
			return err
		}
		fmt.Fprintln(messages, "wrote", filepath.Join(cfg.Dir, o.Out))
		return nil
	}
	fmt.Fprintln(messages, "usage: dev [flags] | build [flags]")
	return errUsage
}

// Serve runs a development server at an address until ctx is canceled.
func Serve(ctx context.Context, cfg Config, addr string) error {
	s, err := NewServer(cfg)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", addr) // before building, in case it is in use
	if err != nil {
		return err
	}
	server := &http.Server{Handler: s}
	defer server.Close()
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	go func() { stop(server.Serve(listener)) }()
	s.cfg.Log.Printf("http://%s", listener.Addr())
	if err := s.Run(ctx); err != nil {
		return err
	}
	if err := context.Cause(ctx); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}
