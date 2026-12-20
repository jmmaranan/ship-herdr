package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/jmmaranan/ship-herdr/internal/app"
	"github.com/jmmaranan/ship-herdr/internal/cli"
	"github.com/jmmaranan/ship-herdr/internal/diag"
	"github.com/jmmaranan/ship-herdr/internal/hc"
)

var (
	version   = "0.3.16"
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
		Commit:        commit,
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
	var finiOnce sync.Once
	finiScreen := func() { finiOnce.Do(screen.Fini) }
	defer finiScreen()

	// Keep TUI heap overhead lean (~1.5x live heap instead of 2x) unless caller overrides GOGC.
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(50)
	}

	diagStore := diag.NewStore(diag.StoreOptions{})
	buildMeta := diag.BuildMeta{
		Version: version,
		Commit:  commit,
		OS:      runtime.GOOS,
		Arch:    runtime.GOARCH,
	}

	application := app.New(screen, client, app.Options{
		Version:           version,
		Commit:            commit,
		DiagStore:         diagStore,
		CrashCleanup:      finiScreen,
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
	runErr, crash := diag.RunWithRecovery(diagStore, buildMeta, finiScreen, func() error {
		return application.Run(ctx)
	})
	if crash.Recovered {
		// Print crash notice BEFORE any teardown that could block after a panic.
		diag.FormatCrashNotice(os.Stderr, crash)
		os.Exit(1)
	}
	if diag.FatalCrashStarted() {
		// A background SafeGoFatal worker claimed the fatal crash latch (its screen.Fini
		// closed tcell's event channel). Wait briefly for it to finish writing last-crash.md,
		// printing the stderr notice, and calling os.Exit(1), without hanging indefinitely
		// if disk I/O stalls or the user sends Ctrl+C.
		select {
		case <-ctx.Done():
			os.Exit(1)
		case <-time.After(5 * time.Second):
			os.Exit(1)
		}
	}
	if runErr != nil {
		finiScreen()
		if ctx.Err() == nil {
			_ = diagStore.LogError(buildMeta, "main", "TUI exited with error", runErr, nil)
		}
		fmt.Fprintf(os.Stderr, "ship-herdr: %v\n", runErr)
		application.CloseClient()
		os.Exit(1)
	}
}
