package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/app"
	"github.com/jmmaranan/ship-herdr/internal/cli"
	"github.com/jmmaranan/ship-herdr/internal/hc"
)

var (
	version   = "0.3.15"
	commit    = "dev"
	buildDate = ""
)

func versionString() string {
	var meta []string
	if c := strings.TrimSpace(commit); c != "" && c != "dev" {
		meta = append(meta, c)
	}
	if d := strings.TrimSpace(buildDate); d != "" {
		meta = append(meta, d)
	}
	if len(meta) == 0 {
		return fmt.Sprintf("ship-herdr %s", version)
	}
	return fmt.Sprintf("ship-herdr %s (%s)", version, strings.Join(meta, ", "))
}

func isTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

func main() {
	fs := flag.NewFlagSet("ship", flag.ContinueOnError)
	var (
		sessionFlag     = fs.String("session", "", "herdr-core session name (overrides HC_SESSION)")
		socketFlag      = fs.String("socket", "", "direct path to herdr-core Unix socket")
		controlSockFlag = fs.String("control-socket", "", "override ship live control Unix socket (or SHIP_CONTROL_SOCKET)")
		hcBinFlag       = fs.String("hc", "hc", "path to herdr-core (hc) executable")
		configFlag      = fs.String("config", "", "path to ship-herdr config.toml")
		themeFlag       = fs.String("theme", "", "override UI theme (catppuccin, tokyo_night, dracula, nord, gruvbox, one_dark, solarized, terminal, ...)")
		layoutFlag      = fs.String("layout", "", "override responsive layout mode (auto, desktop, mobile)")
		jsonFlag        = fs.Bool("json", false, "force JSON output for CLI subcommands")
		textFlag        = fs.Bool("text", false, "force human-readable text output for CLI subcommands")
		nestedFlag      = fs.Bool("nested", false, "allow launching TUI inside an existing ship pane")
		takeoverFlag    = fs.Bool("takeover", false, "claim the session control socket from an existing ship TUI")
		noInstallHCFlag = fs.Bool("no-install-hc", false, "do not offer to auto-install herdr-core (hc) when missing")
		showSkill       = fs.Bool("skill", false, "print the agent skill guide and exit")
		showVersion     = fs.Bool("version", false, "print version and exit")
	)
	fs.Usage = func() {}
	if err := fs.Parse(os.Args[1:]); err != nil {
		if err == flag.ErrHelp {
			cli.Run(context.Background(), []string{"help"}, cli.GlobalOptions{StdoutIsTTY: true}, os.Stdout, os.Stderr)
			os.Exit(0)
		}
		cli.Run(context.Background(), []string{"help"}, cli.GlobalOptions{StdoutIsTTY: true}, os.Stderr, os.Stderr)
		os.Exit(2)
	}

	if *showVersion {
		fmt.Println(versionString())
		return
	}
	if *showSkill {
		fmt.Print(cli.SkillText())
		return
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()

	globalOpts := cli.GlobalOptions{
		Version:       version,
		Session:       *sessionFlag,
		Socket:        *socketFlag,
		ControlSocket: *controlSockFlag,
		HCBinary:      *hcBinFlag,
		ConfigPath:    *configFlag,
		JSON:          *jsonFlag,
		ForceText:     *textFlag,
		StdoutIsTTY:   isTerminal(os.Stdout),
	}

	// Subcommand mode: drive a running ship TUI (or run offline commands / headless `ls`).
	if fs.NArg() > 0 {
		code := cli.Run(ctx, fs.Args(), globalOpts, os.Stdout, os.Stderr)
		os.Exit(code)
	}

	// Guard against accidentally launching a recursive nested TUI inside an already-managed ship pane.
	if !*nestedFlag {
		if nested, termAddr := cli.CheckNested(ctx, globalOpts); nested {
			fmt.Fprintf(os.Stderr, "ship-herdr: already inside live ship pane %s (use `ship ls`, `ship tab`, `ship split`, or pass --nested to force)\n", termAddr)
			os.Exit(1)
		}
	}

	hcBin := *hcBinFlag
	if *socketFlag == "" {
		resolved, err := hc.EnsureInstalled(ctx, hc.InstallOptions{
			HCBinary:    hcBin,
			Interactive: !*noInstallHCFlag && isTerminal(os.Stdin) && isTerminal(os.Stderr),
			In:          os.Stdin,
			Out:         os.Stderr,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "ship-herdr: %v\n", err)
			os.Exit(1)
		}
		hcBin = resolved
	}

	client, err := hc.Connect(ctx, hc.ConnectOptions{
		Socket:   *socketFlag,
		Session:  *sessionFlag,
		HCBinary: hcBin,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "ship-herdr: failed to connect to herdr-core: %v\n", err)
		os.Exit(1)
	}
	defer client.Close()

	// Probe host terminal colors/cell size/Kitty graphics support (for "terminal" theme,
	// CSI 16t/Mode 2031 FACTS, and Kitty graphics passthrough) before tcell takes ownership.
	hostInfo := app.ProbeHostDisplayInfo()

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

	// Keep TUI heap overhead lean (~1.5x live heap instead of 2x) unless caller overrides GOGC.
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(50)
	}

	application := app.New(screen, client, app.Options{
		Version:           version,
		HostDisplay:       hostInfo.Display,
		HostKittyGraphics: hostInfo.KittyGraphics,
		HostKittyShm:      hostInfo.KittyShm,
		Session:           *sessionFlag,
		Socket:            *socketFlag,
		ControlSocket:     *controlSockFlag,
		Takeover:          *takeoverFlag,
		HCBinary:          hcBin,
		ConfigPath:        *configFlag,
		ThemeOverride:     *themeFlag,
		LayoutOverride:    *layoutFlag,
	})
	defer application.CloseClient()
	if err := application.Run(ctx); err != nil {
		screen.Fini()
		fmt.Fprintf(os.Stderr, "ship-herdr: %v\n", err)
		os.Exit(1)
	}
}
