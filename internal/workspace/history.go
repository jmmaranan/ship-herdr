package workspace

import "strings"

// HistoryRowKind identifies the kind of entry in a flattened Git History list.
type HistoryRowKind uint8

const (
	// HistoryRowCommit is a top-level commit row (expandable to show changed files).
	HistoryRowCommit HistoryRowKind = iota
	// HistoryRowFullDiff is an expanded child row opening the full commit unified diff.
	HistoryRowFullDiff
	// HistoryRowFile is an expanded child row opening a single file's diff within a commit.
	HistoryRowFile
	// HistoryRowLoading is a transient placeholder while a commit's changed files load.
	HistoryRowLoading
	// HistoryRowEmpty indicates an expanded commit has no changed files to display.
	HistoryRowEmpty
	// HistoryRowLoadMore is a pagination row that fetches older commits.
	HistoryRowLoadMore
)

// HistoryRow is a flattened, render-ready entry in the Git History list.
type HistoryRow struct {
	Kind      HistoryRowKind
	CommitIdx int
	Commit    CommitSummary
	Expanded  bool
	File      ChangedFile
}

// CommitMatchesFilter reports whether commit matches a case-insensitive substring
// query across OID, ShortOID, Subject, Author, and Refs. An empty query matches all.
func CommitMatchesFilter(c CommitSummary, query string) bool {
	return commitMatchesFilterLower(c, strings.ToLower(strings.TrimSpace(query)))
}

func commitMatchesFilterLower(c CommitSummary, q string) bool {
	if q == "" {
		return true
	}
	if strings.Contains(strings.ToLower(c.OID), q) ||
		strings.Contains(strings.ToLower(c.ShortOID), q) ||
		strings.Contains(strings.ToLower(c.Subject), q) ||
		strings.Contains(strings.ToLower(c.Author), q) {
		return true
	}
	for _, ref := range c.Refs {
		if strings.Contains(strings.ToLower(ref), q) {
			return true
		}
	}
	return false
}

// BuildHistoryRows flattens commits, expanded commit file lists, loading placeholders,
// and an optional "Load more" row according to filter, expanded state, and pagination.
func BuildHistoryRows(
	commits []CommitSummary,
	filter string,
	expanded map[string]bool,
	filesByOID map[string][]ChangedFile,
	loadingByOID map[string]bool,
	hasMore bool,
) []HistoryRow {
	q := strings.ToLower(strings.TrimSpace(filter))
	rows := make([]HistoryRow, 0, len(commits))
	for i, c := range commits {
		if !commitMatchesFilterLower(c, q) {
			continue
		}
		isExp := expanded != nil && expanded[c.OID]
		rows = append(rows, HistoryRow{
			Kind:      HistoryRowCommit,
			CommitIdx: i,
			Commit:    c,
			Expanded:  isExp,
		})
		if !isExp {
			continue
		}
		rows = append(rows, HistoryRow{
			Kind:      HistoryRowFullDiff,
			CommitIdx: i,
			Commit:    c,
			Expanded:  true,
		})
		if loadingByOID != nil && loadingByOID[c.OID] {
			rows = append(rows, HistoryRow{
				Kind:      HistoryRowLoading,
				CommitIdx: i,
				Commit:    c,
			})
			continue
		}
		files, loaded := filesByOID[c.OID]
		if !loaded {
			continue
		}
		if len(files) == 0 {
			rows = append(rows, HistoryRow{
				Kind:      HistoryRowEmpty,
				CommitIdx: i,
				Commit:    c,
			})
			continue
		}
		for _, f := range files {
			rows = append(rows, HistoryRow{
				Kind:      HistoryRowFile,
				CommitIdx: i,
				Commit:    c,
				File:      f,
			})
		}
	}
	if hasMore {
		rows = append(rows, HistoryRow{
			Kind:      HistoryRowLoadMore,
			CommitIdx: -1,
		})
	}
	return rows
}
