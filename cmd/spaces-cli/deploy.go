package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type DeployOptions struct {
	Dir                   string
	Project               string
	Workspace             string
	Draft                 bool
	DryRun                bool
	Mode                  string // sync (default) or patch
	Retries               int
	ConfirmClassification bool
	Verbose               bool
}

type DeployResult struct {
	Project   Project
	Mode      string
	DryRun    bool
	Draft     bool
	Manifest  Manifest
	Added     int
	Modified  int
	Deleted   int
	Uploaded  int
	Reused    int
	Revision  int64
	Changes   ChangeStats
	Published *Deployment
}

func resolveProject(ctx context.Context, c *Client, project, workspace string, local ProjectConfig) (Project, error) {
	if project == "" {
		project = local.Project
	}
	if workspace == "" {
		workspace = local.Workspace
	}
	if project == "" {
		return Project{}, errors.New("no project specified: use --project <slug> or run `spaces init`")
	}
	if strings.HasPrefix(project, "prj_") {
		pr, err := c.GetProject(ctx, project)
		if err != nil {
			return Project{}, err
		}
		if workspace != "" && pr.WorkspaceID != workspace {
			return Project{}, fmt.Errorf("project %s belongs to workspace %s, not %s", project, pr.WorkspaceID, workspace)
		}
		return pr, nil
	}
	projects, err := c.ListProjects(ctx, workspace, "")
	if err != nil {
		return Project{}, err
	}
	for _, pr := range projects {
		if pr.Slug == project {
			return pr, nil
		}
	}
	for _, pr := range projects {
		if strings.EqualFold(pr.Slug, project) {
			return pr, nil
		}
	}
	return Project{}, fmt.Errorf("project %q not found%s", project, workspaceHint(workspace))
}

func workspaceHint(workspace string) string {
	if workspace == "" {
		return ""
	}
	return " in workspace " + workspace
}

func runDeploy(ctx context.Context, c *Client, opts DeployOptions, local ProjectConfig, out, progress io.Writer) (DeployResult, error) {
	var res DeployResult
	mode := opts.Mode
	if mode == "" {
		mode = local.Mode
	}
	if mode == "" {
		mode = "sync"
	}
	if mode != "sync" && mode != "patch" {
		return res, fmt.Errorf("invalid mode %q: must be sync or patch", mode)
	}
	res.Mode, res.DryRun, res.Draft = mode, opts.DryRun, opts.Draft

	pr, err := resolveProject(ctx, c, opts.Project, opts.Workspace, local)
	if err != nil {
		return res, err
	}
	res.Project = pr
	// Pin optimistic concurrency to the revision observed when planning.
	// Staged blob uploads never advance the revision, so any change during
	// upload must cause a conflict rather than being silently overwritten.
	baseRevision := strconv.FormatInt(pr.CurrentRevision, 10)

	dir := opts.Dir
	if dir == "" {
		dir = local.Dir
	}
	if dir == "" {
		dir = "."
	}
	fmt.Fprintf(progress, "scanning %s\n", dir)
	m, err := WalkManifest(dir, WalkOptions{SkipHidden: true})
	if err != nil {
		return res, err
	}
	res.Manifest = m
	fmt.Fprintf(progress, "manifest: %d files, %d bytes, hash %s\n", len(m), m.TotalBytes(), m.Hash()[:16])

	remote, err := c.ListFiles(ctx, pr.ID)
	if err != nil {
		return res, err
	}
	added, modified, deleted := Compare(remote, m)
	res.Added, res.Modified, res.Deleted = len(added), len(modified), len(deleted)

	if opts.DryRun {
		printDryRun(out, res, added, modified, deleted, opts.Verbose)
		return res, nil
	}

	// Determine which blobs actually need uploading (server-side content dedup).
	fmt.Fprintln(progress, "checking missing blobs")
	missing, err := c.MissingBlobs(ctx, pr.ID, m)
	if err != nil {
		return res, fmt.Errorf("missing-blobs: %w", err)
	}
	byPath := make(map[string]FileEntry, len(m))
	for _, e := range m {
		byPath[e.Path] = e
	}

	retries := opts.Retries
	if retries < 0 {
		retries = 0
	}
	for i, mb := range missing {
		fe, ok := byPath[mb.Path]
		if !ok {
			return res, fmt.Errorf("server requested unknown local path %q", mb.Path)
		}
		if fe.SHA256 != mb.SHA256 {
			return res, fmt.Errorf("hash mismatch for %s: local %s, server expected %s", mb.Path, fe.SHA256, mb.SHA256)
		}
		fmt.Fprintf(progress, "uploading %d/%d %s (%d bytes)\n", i+1, len(missing), fe.Path, fe.Size)
		reused, err := uploadBlob(ctx, c, dir, pr.ID, fe, retries)
		if err != nil {
			return res, err
		}
		if reused {
			res.Reused++
		} else {
			res.Uploaded++
		}
	}

	// Staged blobs are not attached to the working tree until the single atomic
	// manifest commit below, guarded by the planning-time baseRevision.
	inputs := make([]FileInput, 0, len(m)+len(deleted))
	if mode == "sync" {
		for _, e := range m {
			inputs = append(inputs, fileInput(e))
		}
	} else {
		for _, e := range append(append([]FileEntry{}, added...), modified...) {
			inputs = append(inputs, fileInput(e))
		}
		for _, e := range deleted {
			inputs = append(inputs, FileInput{Path: e.Path, Delete: true})
		}
	}
	fmt.Fprintf(progress, "committing manifest (mode=%s)\n", mode)
	rev, stats, err := c.WriteFiles(ctx, pr.ID, mode, baseRevision, inputs)
	if err != nil {
		return res, wrapConflict(err)
	}
	res.Revision, res.Changes = rev, stats

	if !opts.Draft {
		fmt.Fprintln(progress, "publishing")
		dep, _, err := c.PublishProject(ctx, pr.ID, pr.Slug, opts.ConfirmClassification)
		if err != nil {
			return res, wrapConflict(err)
		}
		res.Published = &dep
	}
	return res, nil
}

func wrapConflict(err error) error {
	if ae, ok := asAPIError(err); ok && ae.IsConflict() {
		return fmt.Errorf("conflict: remote state changed; re-run `spaces deploy` to reconcile: %w", err)
	}
	return err
}

func fileInput(e FileEntry) FileInput {
	return FileInput{Path: e.Path, SHA256: e.SHA256, Size: e.Size, MIME: e.MIME}
}

// uploadBlob retries transient failures. Each attempt uses a fresh single-use
// upload session because a consumed PUT token cannot be reused.
func uploadBlob(ctx context.Context, c *Client, dir, projectID string, fe FileEntry, retries int) (bool, error) {
	client := *c
	client.Retries = 0 // outer loop owns retries
	open := func() (io.ReadCloser, error) {
		return os.Open(filepath.Join(dir, filepath.FromSlash(fe.Path)))
	}
	var lastErr error
	for attempt := 0; attempt <= retries; attempt++ {
		sess, err := client.CreateUploadSession(ctx, projectID, fe)
		if err == nil && sess.ReuseBlob {
			return true, nil
		}
		if err == nil {
			_, err = client.PutBlob(ctx, resolveURL(client.Server, sess.UploadURL), fe, open)
		}
		if err == nil {
			// Intentionally no CompleteUpload: the blob stays staged as an authorized
			// upload session until the full manifest is committed atomically.
			return false, nil
		}
		lastErr = err
		var ae *APIError
		if errors.As(err, &ae) && ae.Status < 500 && ae.Status != http.StatusTooManyRequests {
			return false, wrapConflict(err) // 4xx (including conflict) is not retryable
		}
		if attempt < retries {
			if err := backoff(ctx, attempt); err != nil {
				return false, err
			}
		}
	}
	return false, fmt.Errorf("upload %s failed after %d attempts: %w", fe.Path, retries+1, lastErr)
}

func printDryRun(out io.Writer, res DeployResult, added, modified, deleted Manifest, verbose bool) {
	fmt.Fprintf(out, "dry-run: %s (%s) -> %s [%s mode]\n", res.Project.Slug, res.Project.ID, res.Project.WorkspaceID, res.Mode)
	fmt.Fprintf(out, "local: %d files, %d bytes, manifest %s\n", len(res.Manifest), res.Manifest.TotalBytes(), res.Manifest.Hash())
	fmt.Fprintf(out, "changes: +%d added, ~%d modified, -%d deleted\n", len(added), len(modified), len(deleted))
	if verbose {
		for _, e := range added {
			fmt.Fprintf(out, "  + %s (%d bytes, sha256:%s)\n", e.Path, e.Size, e.SHA256)
		}
		for _, e := range modified {
			fmt.Fprintf(out, "  ~ %s (%d bytes, sha256:%s)\n", e.Path, e.Size, e.SHA256)
		}
		for _, e := range deleted {
			fmt.Fprintf(out, "  - %s (%d bytes)\n", e.Path, e.Size)
		}
	}
	if res.Draft {
		fmt.Fprintln(out, "publish: skipped (--draft)")
	} else {
		fmt.Fprintf(out, "publish: would publish slug %q\n", res.Project.Slug)
	}
	fmt.Fprintln(out, "dry-run: no changes made")
}
