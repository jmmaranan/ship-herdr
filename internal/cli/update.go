package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/jmmaranan/ship-herdr/internal/update"
)

const updateUsage = `usage: ship update [flags]

Check for and install ship-herdr updates using the detected installation method
(install script, Homebrew, pacman, dpkg, rpm, or go install).

Flags:
  --check                 Check for updates and show the upgrade command without running it
  --dry-run               Print the exact upgrade command without executing it
  -v, --version <tag>     Install a specific release tag (e.g. v0.1.12)
  -f, --force             Re-run the upgrade even if already at the target version
  --json                  Output machine-readable JSON (for --check / --dry-run / status)
  --text                  Force human-readable output
  -h, --help              Show this help message`

type updateReport struct {
	CurrentVersion string `json:"current_version"`
	TargetVersion  string `json:"target_version"`
	TargetTag      string `json:"target_tag"`
	HasUpdate      bool   `json:"has_update"`
	UpToDate       bool   `json:"up_to_date"`
	Pinned         bool   `json:"pinned,omitempty"`
	Method         string `json:"method"`
	MethodLabel    string `json:"method_label"`
	ExecPath       string `json:"exec_path,omitempty"`
	Command        string `json:"command"`
	ReleaseURL     string `json:"release_url,omitempty"`
	CheckedOnly    bool   `json:"checked_only,omitempty"`
	DryRun         bool   `json:"dry_run,omitempty"`
	Executed       bool   `json:"executed"`
}

func runUpdate(ctx context.Context, args []string, opts GlobalOptions, stdout, stderr io.Writer) int {
	args, opts = extractCommonFlags(args, opts)
	if hasHelpFlag(args) {
		fmt.Fprintln(stdout, updateUsage)
		return 0
	}

	var (
		checkOnly bool
		dryRun    bool
		force     bool
		pinRaw    string
	)
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--check":
			checkOnly = true
		case a == "--dry-run":
			dryRun = true
		case a == "--force" || a == "-f":
			force = true
		case (a == "--version" || a == "-v") && i+1 < len(args):
			pinRaw = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(a, "--version="):
			pinRaw = strings.TrimSpace(strings.TrimPrefix(a, "--version="))
		case strings.HasPrefix(a, "-v="):
			pinRaw = strings.TrimSpace(strings.TrimPrefix(a, "-v="))
		case a == "--version" || a == "-v":
			fmt.Fprintf(stderr, "ship update: %s requires a release tag (e.g. v0.1.12)\n", a)
			return 2
		default:
			fmt.Fprintf(stderr, "ship update: unexpected argument %q (run `ship update --help`)\n", a)
			return 2
		}
	}

	checkOpts := update.CheckOptions{
		CurrentVersion: opts.Version,
		Force:          true,
	}
	if opts.UpdateCheckOpts != nil {
		checkOpts = *opts.UpdateCheckOpts
		if checkOpts.CurrentVersion == "" {
			checkOpts.CurrentVersion = opts.Version
		}
		checkOpts.Force = true
	}
	curVer := update.NormalizeVersion(checkOpts.CurrentVersion)
	repo := checkOpts.Repo
	if repo == "" {
		repo = update.DefaultRepo
	}

	var (
		res    *update.Result
		pinned bool
	)
	if pinRaw != "" {
		tag := pinRaw
		if !strings.HasPrefix(tag, "v") && !strings.HasPrefix(tag, "V") {
			tag = "v" + tag
		} else if strings.HasPrefix(tag, "V") {
			tag = "v" + tag[1:]
		}
		if !update.IsValidReleaseTag(tag) {
			fmt.Fprintf(stderr, "ship update: invalid release tag %q (expected semver like v0.1.12)\n", pinRaw)
			return 2
		}
		pinned = true
		targetVer := update.NormalizeVersion(tag)
		install := update.WithPinnedTag(
			update.DetectInstallMethod(checkOpts.ExecPath, tag, repo, checkOpts.Env),
			tag,
		)
		res = &update.Result{
			CurrentVersion: curVer,
			LatestVersion:  targetVer,
			LatestTag:      tag,
			ReleaseURL:     fmt.Sprintf("https://github.com/%s/releases/tag/%s", repo, tag),
			HasUpdate:      update.IsNewer(curVer, targetVer),
			Install:        install,
		}
	} else {
		var err error
		res, err = update.Check(ctx, checkOpts)
		if err != nil {
			fmt.Fprintf(stderr, "ship update: failed to check latest release: %v\n", err)
			return 1
		}
	}

	upToDate := !res.HasUpdate && curVer != "" && curVer != "dev" && (!pinned || curVer == res.LatestVersion)
	report := updateReport{
		CurrentVersion: res.CurrentVersion,
		TargetVersion:  res.LatestVersion,
		TargetTag:      res.LatestTag,
		HasUpdate:      res.HasUpdate,
		UpToDate:       upToDate,
		Pinned:         pinned,
		Method:         string(res.Install.Method),
		MethodLabel:    res.Install.Label,
		ExecPath:       res.Install.ExecPath,
		Command:        res.Install.Command,
		ReleaseURL:     res.ReleaseURL,
		CheckedOnly:    checkOnly,
		DryRun:         dryRun,
		Executed:       false,
	}

	if checkOnly || dryRun {
		if opts.wantJSON() {
			return writePrettyJSON(stdout, report)
		}
		printUpdateSummary(stdout, report, dryRun)
		return 0
	}

	if upToDate && !force {
		if opts.JSON {
			return writePrettyJSON(stdout, report)
		}
		fmt.Fprintf(stdout, "ship %s is already up to date (installed via %s)\n", res.CurrentVersion, res.Install.Label)
		return 0
	}

	if res.Install.Method == update.MethodSource {
		fmt.Fprintf(stderr, "ship update: running from a source build (%s); rebuild manually:\n  %s\n", res.Install.Label, res.Install.Command)
		return 1
	}

	if pinned && res.Install.Method == update.MethodHomebrew {
		fmt.Fprintf(stderr, "ship update: note: Homebrew upgrades to the latest formula version rather than pinned tag %s\n", res.LatestTag)
	}

	statusOut := stdout
	if opts.JSON {
		statusOut = stderr
	}
	if res.CurrentVersion != "" {
		fmt.Fprintf(statusOut, "Updating ship %s -> %s via %s...\n", res.CurrentVersion, res.LatestVersion, res.Install.Label)
	} else {
		fmt.Fprintf(statusOut, "Updating ship -> %s via %s...\n", res.LatestVersion, res.Install.Label)
	}
	fmt.Fprintf(statusOut, "Running: %s\n", res.Install.Command)

	cmdStdout := stdout
	if opts.JSON {
		cmdStdout = stderr
	}
	runner := opts.RunUpdateCmd
	if runner == nil {
		runner = defaultRunUpdateCmd
	}
	if err := runner(ctx, res.Install.Command, cmdStdout, stderr); err != nil {
		fmt.Fprintf(stderr, "ship update: upgrade failed: %v\n", err)
		return 1
	}

	report.Executed = true
	if opts.JSON {
		return writePrettyJSON(stdout, report)
	}
	return 0
}

func defaultRunUpdateCmd(ctx context.Context, command string, stdout, stderr io.Writer) error {
	// #nosec G204 -- executes ship-generated install-method upgrade command validated with IsValidReleaseTag
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Stdin = os.Stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}

func printUpdateSummary(w io.Writer, r updateReport, dryRun bool) {
	switch {
	case r.Pinned:
		if r.CurrentVersion != "" {
			fmt.Fprintf(w, "target version: %s (current: %s)\n", r.TargetTag, r.CurrentVersion)
		} else {
			fmt.Fprintf(w, "target version: %s\n", r.TargetTag)
		}
	case r.HasUpdate:
		fmt.Fprintf(w, "update available: %s -> %s\n", r.CurrentVersion, r.TargetVersion)
	case r.CurrentVersion != "":
		fmt.Fprintf(w, "ship %s is already up to date (latest: %s)\n", r.CurrentVersion, r.TargetVersion)
	default:
		fmt.Fprintf(w, "latest version: %s\n", r.TargetVersion)
	}
	fmt.Fprintf(w, "install: %s\n", r.MethodLabel)
	if dryRun {
		fmt.Fprintf(w, "would run: %s\n", r.Command)
	} else {
		fmt.Fprintf(w, "command: %s\n", r.Command)
	}
	if r.ReleaseURL != "" {
		fmt.Fprintf(w, "release: %s\n", r.ReleaseURL)
	}
}
