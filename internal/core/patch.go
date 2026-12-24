package core

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

// PatchConflict is a structured, machine-readable patch error.
type PatchConflict struct {
	File    string `json:"file"`
	Hunk    int    `json:"hunk,omitempty"`
	Line    int    `json:"line,omitempty"`
	Reason  string `json:"reason"`
	BaseSHA string `json:"base_sha256,omitempty"`
}

func (e *PatchConflict) Error() string {
	return fmt.Sprintf("patch conflict in %s: %s", e.File, e.Reason)
}

type PatchOp struct {
	Path                string   `json:"path"`
	Op                  string   `json:"op"` // replace | insert | delete | create | remove_file | search_replace
	Search              string   `json:"search,omitempty"`
	Replace             string   `json:"replace,omitempty"`
	ExpectedOccurrences int      `json:"expected_occurrences,omitempty"`
	StartLine           int      `json:"start_line,omitempty"` // 1-based inclusive
	EndLine             int      `json:"end_line,omitempty"`
	Lines               []string `json:"lines,omitempty"`
	BaseSHA256          string   `json:"base_sha256,omitempty"`
	Content             string   `json:"content,omitempty"`
}

type PatchRequest struct {
	ProjectID   string    `json:"project_id"`
	UnifiedDiff string    `json:"unified_diff,omitempty"`
	Operations  []PatchOp `json:"operations,omitempty"`
	BaseSHA256  string    `json:"base_sha256,omitempty"` // for single-file unified diff
	DryRun      bool      `json:"dry_run,omitempty"`
}

type PreviewChange struct {
	Path       string `json:"path"`
	BeforeSHA  string `json:"before_sha256"`
	AfterSHA   string `json:"after_sha256"`
	BeforeSize int64  `json:"before_size"`
	AfterSize  int64  `json:"after_size"`
	Operation  string `json:"operation"`
}

type PatchResult struct {
	Changes  []PreviewChange `json:"changes"`
	Applied  bool            `json:"applied"`
	Revision int64           `json:"revision,omitempty"`
	Diff     string          `json:"diff,omitempty"`
}

// ReadFileRange returns numbered lines [from, to] (1-based, inclusive) plus file metadata.
func (a *App) ReadFileRange(p Principal, projectID, path string, from, to int) (FileEntry, int, []string, error) {
	e, rc, err := a.OpenFile(p, projectID, path)
	if err != nil {
		return FileEntry{}, 0, nil, err
	}
	defer rc.Close()
	if e.Size > MaxTextBytes {
		return FileEntry{}, 0, nil, fmt.Errorf("%w: file too large for range read; use create_download_url", ErrTooLarge)
	}
	data, err := io.ReadAll(rc)
	if err != nil {
		return FileEntry{}, 0, nil, err
	}
	lines := splitLines(string(data))
	if from <= 0 {
		from = 1
	}
	if to <= 0 || to > len(lines) {
		to = len(lines)
	}
	if from > to {
		return e, len(lines), []string{}, nil
	}
	return e, len(lines), lines[from-1 : to], nil
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	if len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

func joinLines(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

type diffHunk struct {
	oldStart, oldCount int
	newStart, newCount int
	oldLeft, newLeft   int      // remaining body lines expected from the hunk header
	lines              []string // ' ', '-', '+'
}

type diffFile struct {
	path  string
	isNew bool
	isDel bool
	hunks []diffHunk
}

// ParseUnifiedDiff parses a standard unified diff (git/apply_patch compatible).
func ParseUnifiedDiff(text string) ([]diffFile, error) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var files []diffFile
	var cur *diffFile
	var hunk *diffHunk
	i := 0
	for i < len(lines) {
		line := lines[i]
		switch {
		case hunk != nil && (hunk.oldLeft > 0 || hunk.newLeft > 0) && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "-") || strings.HasPrefix(line, "+")):
			hunk.lines = append(hunk.lines, line)
			switch line[0] {
			case ' ':
				hunk.oldLeft--
				hunk.newLeft--
			case '-':
				hunk.oldLeft--
			case '+':
				hunk.newLeft--
			}
			if hunk.oldLeft <= 0 && hunk.newLeft <= 0 {
				hunk = nil
			}
		case strings.HasPrefix(line, "--- ") && (hunk == nil || (hunk.oldLeft <= 0 && hunk.newLeft <= 0)):
			if cur != nil {
				files = append(files, *cur)
			}
			oldName := strings.TrimPrefix(line, "--- ")
			if sp := strings.IndexByte(oldName, '\t'); sp >= 0 {
				oldName = oldName[:sp]
			}
			cur = &diffFile{}
			if oldName == "/dev/null" {
				cur.isNew = true
			} else {
				cur.path = strings.TrimPrefix(oldName, "a/")
			}
			hunk = nil
		case strings.HasPrefix(line, "+++ ") && cur != nil && hunk == nil:
			newName := strings.TrimPrefix(line, "+++ ")
			if sp := strings.IndexByte(newName, '\t'); sp >= 0 {
				newName = newName[:sp]
			}
			if newName == "/dev/null" {
				cur.isDel = true
			} else {
				cur.path = strings.TrimPrefix(newName, "b/")
			}
		case strings.HasPrefix(line, "@@ ") && cur != nil:
			nh, err := parseHunkHeader(line)
			if err != nil {
				return nil, err
			}
			nh.oldLeft, nh.newLeft = nh.oldCount, nh.newCount
			cur.hunks = append(cur.hunks, nh)
			hunk = &cur.hunks[len(cur.hunks)-1]
		case strings.HasPrefix(line, "diff --git ") || strings.HasPrefix(line, "index ") || strings.HasPrefix(line, "====") || strings.HasPrefix(line, "\\ No newline"):
			// metadata ignored
		case line == "":
			// trailing blank line
		default:
			return nil, fmt.Errorf("%w: invalid unified diff line %q", ErrInvalid, line)
		}
		i++
	}
	if cur != nil {
		files = append(files, *cur)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%w: empty unified diff", ErrInvalid)
	}
	return files, nil
}

func parseHunkHeader(line string) (diffHunk, error) {
	end := strings.Index(line[3:], "@@")
	if end < 0 {
		return diffHunk{}, fmt.Errorf("%w: malformed hunk header", ErrInvalid)
	}
	spec := strings.TrimSpace(line[3 : 3+end])
	fields := strings.Fields(spec)
	if len(fields) < 2 {
		return diffHunk{}, fmt.Errorf("%w: malformed hunk header", ErrInvalid)
	}
	parseRange := func(s string) (int, int, error) {
		s = strings.TrimPrefix(strings.TrimPrefix(s, "-"), "+")
		parts := strings.Split(s, ",")
		start, err := strconv.Atoi(parts[0])
		if err != nil || start < 0 {
			return 0, 0, fmt.Errorf("%w: bad hunk range", ErrInvalid)
		}
		count := 1
		if len(parts) > 1 {
			count, err = strconv.Atoi(parts[1])
			if err != nil || count < 0 {
				return 0, 0, fmt.Errorf("%w: bad hunk count", ErrInvalid)
			}
		}
		return start, count, nil
	}
	os, oc, err := parseRange(fields[0])
	if err != nil {
		return diffHunk{}, err
	}
	ns, nc, err := parseRange(fields[1])
	if err != nil {
		return diffHunk{}, err
	}
	return diffHunk{oldStart: os, oldCount: oc, newStart: ns, newCount: nc}, nil
}

// MaxTextBytes bounds in-memory text operations (read range, diff, patch).
// Larger or binary files must be transferred via temporary upload/download URLs.
const MaxTextBytes = 8 << 20

func readTextBounded(a *App, sha string) (string, error) {
	f, size, err := a.Blob.Open(sha)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if size > MaxTextBytes {
		return "", fmt.Errorf("%w: text operation exceeds %d bytes; use create_download_url", ErrTooLarge, MaxTextBytes)
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return "", err
	}
	if bytes.IndexByte(b, 0) >= 0 {
		return "", fmt.Errorf("%w: binary file cannot be patched as text", ErrInvalid)
	}
	return string(b), nil
}

func applyHunks(base string, hunks []diffHunk, file string) (string, error) {
	lines := splitLines(base)
	offset := 0
	for hi, h := range hunks {
		var oldLines, newLines []string
		for _, l := range h.lines {
			switch l[0] {
			case ' ':
				oldLines = append(oldLines, l[1:])
				newLines = append(newLines, l[1:])
			case '-':
				oldLines = append(oldLines, l[1:])
			case '+':
				newLines = append(newLines, l[1:])
			}
		}
		if len(oldLines) != h.oldCount || len(newLines) != h.newCount {
			return "", &PatchConflict{File: file, Hunk: hi + 1, Reason: "hunk line counts do not match header"}
		}
		start := h.oldStart - 1 + offset
		if h.oldStart == 0 {
			start = offset
		}
		if start < 0 || start+len(oldLines) > len(lines) {
			return "", &PatchConflict{File: file, Hunk: hi + 1, Line: start + 1, Reason: "hunk out of range"}
		}
		for k, want := range oldLines {
			if lines[start+k] != want {
				return "", &PatchConflict{File: file, Hunk: hi + 1, Line: start + k + 1, Reason: "context mismatch (no fuzzy matching)"}
			}
		}
		replacement := make([]string, 0, len(lines)-len(oldLines)+len(newLines))
		replacement = append(replacement, lines[:start]...)
		replacement = append(replacement, newLines...)
		replacement = append(replacement, lines[start+len(oldLines):]...)
		lines = replacement
		offset += len(newLines) - len(oldLines)
	}
	return joinLines(lines), nil
}

// ApplyPatch validates and optionally applies unified diffs and/or structured operations atomically.
func (a *App) ApplyPatch(p Principal, req PatchRequest) (PatchResult, error) {
	if !p.Has("files:write") {
		return PatchResult{}, ErrForbidden
	}
	pr, err := a.GetProject(p, req.ProjectID)
	if err != nil {
		return PatchResult{}, err
	}
	manifest, err := a.ListFiles(p, req.ProjectID)
	if err != nil {
		return PatchResult{}, err
	}
	proposed := map[string]*string{} // nil = delete
	original := map[string]FileEntry{}
	for _, e := range manifest {
		original[e.Path] = e
	}
	load := func(path string) (string, FileEntry, error) {
		if v, ok := proposed[path]; ok {
			if v == nil {
				return "", FileEntry{}, ErrNotFound
			}
			return *v, original[path], nil
		}
		e, ok := original[path]
		if !ok {
			return "", FileEntry{}, ErrNotFound
		}
		text, err := readTextBounded(a, e.SHA256)
		return text, e, err
	}

	if req.UnifiedDiff != "" {
		files, err := ParseUnifiedDiff(req.UnifiedDiff)
		if err != nil {
			return PatchResult{}, err
		}
		for _, df := range files {
			path, err := NormalizePath(df.path)
			if err != nil {
				return PatchResult{}, err
			}
			base := ""
			entry, existed := original[path]
			if df.isNew && existed {
				return PatchResult{}, &PatchConflict{File: path, Reason: "new-file diff targets an existing file"}
			}
			if existed {
				var content string
				content, entry, err = load(path)
				if err != nil {
					return PatchResult{}, err
				}
				base = content
				if req.BaseSHA256 != "" && req.BaseSHA256 != entry.SHA256 {
					return PatchResult{}, &PatchConflict{File: path, Reason: "base hash mismatch", BaseSHA: entry.SHA256}
				}
			} else if !df.isNew {
				return PatchResult{}, &PatchConflict{File: path, Reason: "file does not exist"}
			}
			if df.isDel {
				if existed && req.BaseSHA256 == "" && len(df.hunks) > 0 {
					removed, err := applyHunks(base, df.hunks, path)
					if err != nil {
						return PatchResult{}, err
					}
					if strings.TrimSpace(removed) != "" {
						return PatchResult{}, &PatchConflict{File: path, Reason: "deletion content mismatch"}
					}
				}
				proposed[path] = nil
				continue
			}
			result, err := applyHunks(base, df.hunks, path)
			if err != nil {
				return PatchResult{}, err
			}
			proposed[path] = &result
		}
	}

	for _, op := range req.Operations {
		path, err := NormalizePath(op.Path)
		if err != nil {
			return PatchResult{}, err
		}
		base := ""
		entry, existed := original[path]
		if existed {
			base, entry, err = load(path)
			if err != nil {
				return PatchResult{}, err
			}
		}
		if op.BaseSHA256 != "" && (!existed || op.BaseSHA256 != entry.SHA256) {
			return PatchResult{}, &PatchConflict{File: path, Reason: "base hash mismatch", BaseSHA: entry.SHA256}
		}
		var result string
		switch op.Op {
		case "remove_file":
			if !existed {
				return PatchResult{}, &PatchConflict{File: path, Reason: "file does not exist"}
			}
			proposed[path] = nil
			continue
		case "create":
			if existed {
				return PatchResult{}, &PatchConflict{File: path, Reason: "file already exists"}
			}
			result = op.Content + trailingNewline(op.Content)
		case "replace":
			if !existed {
				return PatchResult{}, &PatchConflict{File: path, Reason: "file does not exist"}
			}
			result = joinLines(op.Lines)
		case "insert":
			lines := splitLines(base)
			pos := op.StartLine - 1
			if pos < 0 || pos > len(lines) {
				return PatchResult{}, &PatchConflict{File: path, Line: op.StartLine, Reason: "insert line out of range"}
			}
			out := make([]string, 0, len(lines)+len(op.Lines))
			out = append(out, lines[:pos]...)
			out = append(out, op.Lines...)
			out = append(out, lines[pos:]...)
			result = joinLines(out)
		case "delete":
			lines := splitLines(base)
			from, to := op.StartLine-1, op.EndLine-1
			if from < 0 || to < from || to >= len(lines) {
				return PatchResult{}, &PatchConflict{File: path, Line: op.StartLine, Reason: "delete range out of range"}
			}
			out := append(append([]string{}, lines[:from]...), lines[to+1:]...)
			result = joinLines(out)
		case "search_replace":
			if !existed {
				return PatchResult{}, &PatchConflict{File: path, Reason: "file does not exist"}
			}
			count := strings.Count(base, op.Search)
			want := op.ExpectedOccurrences
			if want == 0 {
				want = 1
			}
			if op.Search == "" || count != want {
				return PatchResult{}, &PatchConflict{File: path, Reason: fmt.Sprintf("expected %d exact matches, found %d (no fuzzy matching)", want, count)}
			}
			result = strings.ReplaceAll(base, op.Search, op.Replace)
		default:
			return PatchResult{}, fmt.Errorf("%w: unknown patch op %q", ErrInvalid, op.Op)
		}
		proposed[path] = &result
	}

	inputs := []FileInput{}
	changes := []PreviewChange{}
	for path, content := range proposed {
		oldEntry, existed := original[path]
		var before string
		if existed {
			before, err = readTextBounded(a, oldEntry.SHA256)
			if err != nil {
				return PatchResult{}, err
			}
		}
		after := ""
		if content != nil {
			after = *content
		}
		operation := "update"
		if !existed {
			operation = "create"
		} else if content == nil {
			operation = "delete"
		}
		changes = append(changes, PreviewChange{
			Path: path, BeforeSHA: oldEntry.SHA256, AfterSHA: SHA256Hex(after),
			BeforeSize: int64(len(before)), AfterSize: int64(len(after)), Operation: operation,
		})
		if content == nil {
			inputs = append(inputs, FileInput{Path: path, Delete: true})
		} else {
			inputs = append(inputs, FileInput{Path: path, Content: []byte(after)})
		}
	}
	res := PatchResult{Changes: changes, Applied: !req.DryRun}
	if req.DryRun {
		// Proposed content is not stored yet; build the diff directly from in-memory text.
		paths := make([]string, 0, len(changes))
		for _, c := range changes {
			paths = append(paths, c.Path)
		}
		sort.Strings(paths)
		var sb strings.Builder
		for _, path := range paths {
			var oldText, newText string
			if e, ok := original[path]; ok {
				oldText, err = readTextBounded(a, e.SHA256)
				if errors.Is(err, ErrTooLarge) {
					sb.WriteString(fmt.Sprintf("Binary or oversized file a/%s\n", path))
					continue
				}
				if err != nil {
					return PatchResult{}, err
				}
			}
			if c, ok := proposed[path]; ok && c != nil {
				newText = *c
			}
			if isBinary(rawFirstBytes(oldText)) || isBinary(rawFirstBytes(newText)) {
				sb.WriteString(fmt.Sprintf("Binary files a/%s and b/%s differ\n", path, path))
				continue
			}
			if oldText == newText {
				continue
			}
			sb.WriteString(unifiedDiffText(path, oldText, newText))
			if sb.Len() > MaxTextBytes {
				return PatchResult{}, fmt.Errorf("%w: unified diff output exceeds %d bytes", ErrTooLarge, MaxTextBytes)
			}
		}
		res.Diff = sb.String()
		return res, nil
	}
	rev, _, err := a.WriteFiles(p, req.ProjectID, "patch", inputs, fmt.Sprintf("%d", pr.CurrentRevision))
	if err != nil {
		return PatchResult{}, err
	}
	res.Revision = rev
	return res, nil
}

func trailingNewline(s string) string {
	if s == "" || strings.HasSuffix(s, "\n") {
		return ""
	}
	return "\n"
}

// GenerateUnifiedDiff produces a unified diff between two manifests of the same project.
func (a *App) GenerateUnifiedDiff(p Principal, projectID string, before, after Manifest) (string, error) {
	if _, err := a.GetProject(p, projectID); err != nil {
		return "", err
	}
	allPaths := map[string]bool{}
	for _, e := range before {
		allPaths[e.Path] = true
	}
	for _, e := range after {
		allPaths[e.Path] = true
	}
	paths := make([]string, 0, len(allPaths))
	for k := range allPaths {
		paths = append(paths, k)
	}
	sortStrings(paths)
	var sb strings.Builder
	for _, path := range paths {
		b, bok := before.Find(path)
		af, aok := after.Find(path)
		if bok && aok && b.SHA256 == af.SHA256 {
			continue
		}
		var err error
		oldText, newText := "", ""
		if bok {
			oldText, err = readTextBounded(a, b.SHA256)
			if errors.Is(err, ErrTooLarge) {
				sb.WriteString(fmt.Sprintf("Binary or oversized file a/%s\n", path))
				continue
			}
			if err != nil {
				return "", err
			}
		}
		if aok {
			newText, err = readTextBounded(a, af.SHA256)
			if errors.Is(err, ErrTooLarge) {
				sb.WriteString(fmt.Sprintf("Binary or oversized file b/%s\n", path))
				continue
			}
			if err != nil {
				return "", err
			}
		}
		if isBinary(rawFirstBytes(oldText)) || isBinary(rawFirstBytes(newText)) {
			sb.WriteString(fmt.Sprintf("Binary files a/%s and b/%s differ\n", path, path))
			continue
		}
		sb.WriteString(unifiedDiffText(path, oldText, newText))
		if sb.Len() > MaxTextBytes {
			return "", fmt.Errorf("%w: unified diff output exceeds %d bytes", ErrTooLarge, MaxTextBytes)
		}
	}
	return sb.String(), nil
}

func rawFirstBytes(s string) []byte {
	if len(s) > 8000 {
		return []byte(s[:8000])
	}
	return []byte(s)
}

func isBinary(b []byte) bool { return bytes.IndexByte(b, 0) >= 0 }

func sortStrings(s []string) { sort.Strings(s) }

// unifiedDiffText produces a single-hunk unified diff using line-based LCS.
func unifiedDiffText(path, oldText, newText string) string {
	aLines, bLines := splitLines(oldText), splitLines(newText)
	ops := lineDiff(aLines, bLines)
	oldCount, newCount := 0, 0
	for _, op := range ops {
		if op.kind != '+' {
			oldCount++
		}
		if op.kind != '-' {
			newCount++
		}
	}
	var sb strings.Builder
	oldName, newName := "a/"+path, "b/"+path
	if oldText == "" {
		oldName = "/dev/null"
	}
	if newText == "" {
		newName = "/dev/null"
	}
	sb.WriteString("--- " + oldName + "\n")
	sb.WriteString("+++ " + newName + "\n")
	sb.WriteString(fmt.Sprintf("@@ -%d,%d +%d,%d @@\n", boolToStart(oldText != ""), oldCount, boolToStart(newText != ""), newCount))
	for _, op := range ops {
		sb.WriteString(string(op.kind) + op.line + "\n")
	}
	return sb.String()
}

func boolToStart(nonEmpty bool) int {
	if nonEmpty {
		return 1
	}
	return 0
}

type lineOp struct {
	kind byte
	line string
}

// lineDiff computes an LCS-based diff, guarded to bound memory for very large texts.
func lineDiff(a, b []string) []lineOp {
	const maxCells = 1_000_000
	if (len(a)+1)*(len(b)+1) > maxCells {
		// Fallback for very large files: replace entire block.
		out := make([]lineOp, 0, len(a)+len(b))
		for _, l := range a {
			out = append(out, lineOp{'-', l})
		}
		for _, l := range b {
			out = append(out, lineOp{'+', l})
		}
		return out
	}
	n, m := len(a), len(b)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	var out []lineOp
	i, j := 0, 0
	for i < n && j < m {
		if a[i] == b[j] {
			out = append(out, lineOp{' ', a[i]})
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			out = append(out, lineOp{'-', a[i]})
			i++
		} else {
			out = append(out, lineOp{'+', b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, lineOp{'-', a[i]})
	}
	for ; j < m; j++ {
		out = append(out, lineOp{'+', b[j]})
	}
	return out
}
