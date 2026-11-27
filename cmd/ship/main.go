package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/gdamore/tcell/v2"

	"github.com/herdrdev/ship-herdr/internal/app"
	"github.com/herdrdev/ship-herdr/internal/hc"
)

const version = "0.1.0"

func main() {
	var (
		sessionFlag = flag.String("session", "", "herdr-core session name (overrides HC_SESSION)")
		socketFlag  = flag.String("socket", "", "direct path to herdr-core Unix socket")
		hcBinFlag   = flag.String("hc", "hc", "path to herdr-core (hc) executable")
		configFlag  = flag.String("config", "", "path to ship-herdr config.toml")
		themeFlag   = flag.String("theme", "", "override UI theme (catppuccin, tokyo_night, dracula, nord, gruvbox, one_dark, solarized, terminal, ...)")
		showVersion = flag.Bool("version", false, "print version and exit")
	)
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "ship-herdr (ship) %s — Go TUI workspace manager powered by herdr-core\n\nUsage:\n  ship [flags]\n\nFlags:\n", version)
		flag.PrintDefaults()
	}
	flag.Parse()

	if *showVersion {
		fmt.Printf("ship-herdr %s\n", version)
		return
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	client, err := hc.Connect(ctx, hc.ConnectOptions{
		Socket:   *socketFlag,
		Session:  *sessionFlag,
		HCBinary: *hcBinFlag,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "ship-herdr: failed to connect to herdr-core: %v\n", err)
		os.Exit(1)
	}
	defer client.Close()

	screen, err := tcell.NewScreen()
	if err != nil {
		fmt.Fprintf(os.Stderr, "ship-herdr: failed to create terminal screen: %v\n", err)
		os.Exit(1)
	}
	if err := screen.Init(); err != nil {
		fmt.Fprintf(os.Stderr, "ship-herdr: failed to initialize screen: %v\n", err)
		os.Exit(1)
	}
	defer screen.Fini()

	application := app.New(screen, client, app.Options{
		Session:       *sessionFlag,
		Socket:        *socketFlag,
		HCBinary:      *hcBinFlag,
		ConfigPath:    *configFlag,
		ThemeOverride: *themeFlag,
	})
	defer application.CloseClient()
	if err := application.Run(ctx); err != nil {
		screen.Fini()
		fmt.Fprintf(os.Stderr, "ship-herdr: %v\n", err)
		os.Exit(1)
	}
}
