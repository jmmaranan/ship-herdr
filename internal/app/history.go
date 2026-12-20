package app

import (
	"context"
	"time"

	"github.com/jmmaranan/ship-herdr/internal/state"
	"github.com/jmmaranan/ship-herdr/internal/ui"
	"github.com/jmmaranan/ship-herdr/internal/workspace"
)

func resetDrawerHistoryFields(d *state.DrawerState) {
	d.HistoryGen++
	d.HistoryEpoch++
	d.HistoryCommits = nil
	d.HistoryHasMore = false
	d.HistoryLoading = false
	d.HistorySelected = 0
	d.HistoryScroll = 0
	d.HistoryFilter = ""
	d.HistoryExpanded = nil
	d.HistoryCommitFiles = nil
	d.HistoryFilesLoading = nil
	d.HistoryHeadOID = ""
	d.DiffLoading = false
	if d.DiffCommitOID != "" {
		d.DiffCommitOID = ""
		d.DiffCommitSubject = ""
		d.DiffFileStatus = ""
		d.Diff = nil
		d.DiffPath = ""
		d.DiffScroll = 0
		d.DiffColScroll = 0
		d.DiffCursor = -1
	}
}

func (a *App) historyRepoRoot() string {
	d := &a.state.Drawer
	if d.Repo.Root != "" {
		return d.Repo.Root
	}
	return d.RootDir
}

func (a *App) toggleDrawerHistory(ctx context.Context, enabled bool) {
	d := &a.state.Drawer
	if !d.Open {
		a.openDrawerTab(ctx, ui.DrawerTabChanges, false)
	}
	d.Tab = int(ui.DrawerTabChanges)
	if enabled == d.HistoryMode {
		if enabled && len(d.HistoryCommits) == 0 && !d.HistoryLoading {
			a.refreshDrawerHistory(ctx, false, false)
		}
		return
	}
	d.HistoryMode = enabled
	d.Focus = int(ui.DrawerFocusList)
	d.ShowDetail = false
	d.DiffGen++
	d.DiffLoading = false
	d.Diff = nil
	d.DiffPath = ""
	d.DiffCommitOID = ""
	d.DiffCommitSubject = ""
	d.DiffFileStatus = ""
	d.DiffScroll = 0
	d.DiffColScroll = 0
	d.DiffCursor = -1
	a.drawerDetailCache().InvalidateDiff()
	if enabled {
		if len(d.HistoryCommits) == 0 || (d.Repo.HeadOID != "" && d.HistoryHeadOID != d.Repo.HeadOID) {
			a.refreshDrawerHistory(ctx, false, false)
		} else {
			a.clampHistorySelection()
		}
	} else {
		a.syncDrawerChangesIfStale(ctx)
		a.clampDrawerSelections()
	}
	a.recomputeAndSync(ctx)
}

func (a *App) refreshDrawerHistory(ctx context.Context, resetScroll, appendPage bool) {
	d := &a.state.Drawer
	if d.RootDir == "" {
		return
	}
	if appendPage && d.HistoryLoading {
		return
	}
	repoRoot := a.historyRepoRoot()
	if repoRoot == "" {
		return
	}
	ex := a.drawerExecutor(d.Machine)
	if ex == nil {
		d.Error = "not connected to remote machine"
		return
	}

	skip := 0
	if appendPage {
		skip = len(d.HistoryCommits)
	}
	limit := workspace.DefaultHistoryPageSize

	epoch := d.HistoryEpoch
	d.HistoryGen++
	histGen := d.HistoryGen
	rootDir := d.RootDir
	machine := d.Machine
	d.HistoryLoading = true
	if !appendPage {
		d.Error = ""
	}
	headOID := d.Repo.HeadOID

	// Preserve selected row identity (commit OID + optional file path) across non-append refreshes.
	var prevOID, prevFile string
	var prevKind workspace.HistoryRowKind
	if !resetScroll && !appendPage {
		rows := d.HistoryRows()
		if d.HistorySelected >= 0 && d.HistorySelected < len(rows) {
			r := rows[d.HistorySelected]
			prevKind = r.Kind
			prevOID = r.Commit.OID
			prevFile = r.File.Path
		}
	}

	a.safeGo("drawer-history", func() {
		rctx, cancel := context.WithTimeout(a.bgCtx(), 8*time.Second)
		defer cancel()
		commits, hasMore, err := workspace.ListCommits(rctx, ex, machine, repoRoot, limit, skip)
		a.post(func() {
			cur := &a.state.Drawer
			if cur.HistoryEpoch != epoch || cur.HistoryGen != histGen || cur.RootDir != rootDir || cur.Machine != machine {
				return
			}
			cur.HistoryLoading = false
			if err != nil {
				cur.Error = err.Error()
				a.logDiagError("git-history", "list commits failed", err)
				a.markDirty()
				return
			}
			cur.Error = ""
			cur.HistoryHasMore = hasMore
			if appendPage {
				seen := make(map[string]bool, len(cur.HistoryCommits))
				for _, c := range cur.HistoryCommits {
					seen[c.OID] = true
				}
				for _, c := range commits {
					if !seen[c.OID] {
						cur.HistoryCommits = append(cur.HistoryCommits, c)
						seen[c.OID] = true
					}
				}
			} else {
				cur.HistoryCommits = commits
				if headOID != "" {
					cur.HistoryHeadOID = headOID
				} else if len(commits) > 0 {
					cur.HistoryHeadOID = commits[0].OID
				}
				// Drop cached files for commits no longer in the list.
				if cur.HistoryExpanded != nil || cur.HistoryCommitFiles != nil {
					present := make(map[string]bool, len(commits))
					for _, c := range commits {
						present[c.OID] = true
					}
					for oid := range cur.HistoryExpanded {
						if !present[oid] {
							delete(cur.HistoryExpanded, oid)
						}
					}
					for oid := range cur.HistoryCommitFiles {
						if !present[oid] {
							delete(cur.HistoryCommitFiles, oid)
						}
					}
				}
				if resetScroll {
					cur.HistorySelected = 0
					cur.HistoryScroll = 0
				} else if prevOID != "" {
					rows := cur.HistoryRows()
					for i, r := range rows {
						if r.Commit.OID == prevOID && r.Kind == prevKind && r.File.Path == prevFile {
							cur.HistorySelected = i
							break
						}
					}
				}
			}
			a.clampHistorySelection()
			a.markDirty()
		})
	})
}

func (a *App) toggleExpandHistoryCommit(ctx context.Context, commit workspace.CommitSummary) {
	d := &a.state.Drawer
	if d.HistoryExpanded == nil {
		d.HistoryExpanded = make(map[string]bool)
	}
	next := !d.HistoryExpanded[commit.OID]
	d.HistoryExpanded[commit.OID] = next
	if next {
		if _, loaded := d.HistoryCommitFiles[commit.OID]; !loaded && !d.HistoryFilesLoading[commit.OID] {
			a.loadHistoryCommitFiles(ctx, commit.OID)
		}
	}
	a.clampHistorySelection()
}

func (a *App) loadHistoryCommitFiles(ctx context.Context, oid string) {
	d := &a.state.Drawer
	repoRoot := a.historyRepoRoot()
	if repoRoot == "" || oid == "" {
		return
	}
	ex := a.drawerExecutor(d.Machine)
	if ex == nil {
		return
	}
	if d.HistoryFilesLoading == nil {
		d.HistoryFilesLoading = make(map[string]bool)
	}
	if d.HistoryFilesLoading[oid] {
		return
	}
	d.HistoryFilesLoading[oid] = true
	epoch := d.HistoryEpoch
	rootDir := d.RootDir
	machine := d.Machine

	a.safeGo("drawer-history-files", func() {
		rctx, cancel := context.WithTimeout(a.bgCtx(), 8*time.Second)
		defer cancel()
		files, err := workspace.InspectCommitFiles(rctx, ex, machine, repoRoot, oid)
		a.post(func() {
			cur := &a.state.Drawer
			if cur.HistoryEpoch != epoch || cur.RootDir != rootDir || cur.Machine != machine {
				return
			}
			delete(cur.HistoryFilesLoading, oid)
			if err != nil {
				cur.Error = err.Error()
				a.logDiagError("git-history", "inspect commit files failed", err)
				a.markDirty()
				return
			}
			if cur.HistoryCommitFiles == nil {
				cur.HistoryCommitFiles = make(map[string][]workspace.ChangedFile)
			}
			cur.HistoryCommitFiles[oid] = files
			a.clampHistorySelection()
			a.markDirty()
		})
	})
}

func (a *App) loadCommitDiff(ctx context.Context, commit workspace.CommitSummary, file workspace.ChangedFile) {
	d := &a.state.Drawer
	repoRoot := a.historyRepoRoot()
	if repoRoot == "" || commit.OID == "" {
		return
	}
	ex := a.drawerExecutor(d.Machine)
	if ex == nil {
		return
	}
	epoch := d.HistoryEpoch
	d.DiffGen++
	diffGen := d.DiffGen
	rootDir := d.RootDir
	machine := d.Machine
	d.DiffLoading = true
	d.Diff = nil
	d.DiffPath = file.Path
	d.DiffCommitOID = commit.OID
	d.DiffCommitSubject = commit.Subject
	d.DiffFileStatus = file.PrimaryStatus()
	d.DiffScroll = 0
	d.DiffColScroll = 0
	d.DiffCursor = -1
	a.drawerDetailCache().InvalidateDiff()

	a.safeGo("drawer-commit-diff", func() {
		rctx, cancel := context.WithTimeout(a.bgCtx(), 8*time.Second)
		defer cancel()
		diff, err := workspace.ReadCommitFileDiff(rctx, ex, machine, repoRoot, commit.OID, file.Path, file.OrigPath, workspace.DefaultDiffMaxBytes)
		a.post(func() {
			cur := &a.state.Drawer
			if cur.HistoryEpoch != epoch || cur.DiffGen != diffGen || cur.RootDir != rootDir || cur.Machine != machine {
				return
			}
			cur.DiffLoading = false
			if err != nil {
				cur.Error = err.Error()
				a.logDiagError("git-history", "read commit diff failed", err)
				a.markDirty()
				return
			}
			cur.Error = ""
			cp := diff
			cur.Diff = &cp
			a.drawerDetailCache().InvalidateDiff()
			cur.DiffPath = diff.Path
			cur.DiffStaged = false
			cur.DiffCommitOID = commit.OID
			cur.DiffCommitSubject = commit.Subject
			cur.DiffFileStatus = file.PrimaryStatus()
			cur.DiffScroll = 0
			cur.DiffColScroll = 0
			if len(diff.Hunks) > 0 {
				cur.DiffCursor = diff.Hunks[0].LineIdx
			} else if len(diff.Lines) > 0 {
				cur.DiffCursor = 0
			} else {
				cur.DiffCursor = -1
			}
			a.ensureDrawerDetailCursorVisible()
			a.markDirty()
		})
	})
}

func (a *App) activateHistoryRow(ctx context.Context) {
	d := &a.state.Drawer
	rows := d.HistoryRows()
	if d.HistorySelected < 0 || d.HistorySelected >= len(rows) {
		return
	}
	row := rows[d.HistorySelected]
	switch row.Kind {
	case workspace.HistoryRowCommit:
		a.toggleExpandHistoryCommit(ctx, row.Commit)
	case workspace.HistoryRowFullDiff:
		d.ShowDetail = true
		d.Focus = int(ui.DrawerFocusDetail)
		a.loadCommitDiff(ctx, row.Commit, workspace.ChangedFile{})
	case workspace.HistoryRowFile:
		d.ShowDetail = true
		d.Focus = int(ui.DrawerFocusDetail)
		a.loadCommitDiff(ctx, row.Commit, row.File)
	case workspace.HistoryRowLoadMore:
		a.refreshDrawerHistory(ctx, false, true)
	}
}

func (a *App) clampHistorySelection() {
	d := &a.state.Drawer
	rows := d.HistoryRows()
	if len(rows) == 0 {
		d.HistorySelected = 0
		d.HistoryScroll = 0
		return
	}
	if d.HistorySelected < 0 {
		d.HistorySelected = 0
	}
	if d.HistorySelected >= len(rows) {
		d.HistorySelected = len(rows) - 1
	}
	a.ensureHistoryRowVisible(len(rows))
}

func (a *App) ensureHistoryRowVisible(count int) {
	d := &a.state.Drawer
	listH := a.geom.Drawer.ChangesListRect.H
	if listH <= 0 {
		listH = a.geom.Drawer.ListRect.H
	}
	if listH <= 0 {
		listH = 10
	}
	slots := ui.VisibleRowSlots(listH, 1)
	if slots < 1 {
		slots = 1
	}
	if d.HistorySelected < d.HistoryScroll {
		d.HistoryScroll = d.HistorySelected
	}
	if d.HistorySelected >= d.HistoryScroll+slots {
		d.HistoryScroll = d.HistorySelected - slots + 1
	}
	maxScroll := count - slots
	if maxScroll < 0 {
		maxScroll = 0
	}
	if d.HistoryScroll > maxScroll {
		d.HistoryScroll = maxScroll
	}
	if d.HistoryScroll < 0 {
		d.HistoryScroll = 0
	}
}
