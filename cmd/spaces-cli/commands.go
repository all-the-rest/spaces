package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func cmdLogin(ctx context.Context, args []string, cfg Config, out, errOut io.Writer) error {
	fs := newFlagSet("login")
	server := fs.String("server", cfg.Server, "management origin URL, e.g. https://spaces.all-the.rest")
	key := fs.String("key", "", "API key (prefer interactive prompt or SPACES_API_KEY)")
	keyStdin := fs.Bool("key-stdin", false, "read API key from stdin")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	srv := strings.TrimRight(*server, "/")
	if srv == "" {
		return errors.New("--server is required")
	}
	if *key != "" && !*keyStdin {
		fmt.Fprintln(errOut, "warning: --key passes a secret via argv; prefer --key-stdin or SPACES_API_KEY")
	}
	secret := *key
	if *keyStdin {
		data, err := io.ReadAll(io.LimitReader(os.Stdin, 8192))
		if err != nil {
			return err
		}
		secret = strings.TrimSpace(string(data))
	}
	if secret == "" {
		var err error
		secret, err = readSecret(os.Stdin, os.Stderr, "API key: ")
		if err != nil {
			return err
		}
	}
	if secret == "" {
		return errors.New("empty API key")
	}
	c := newClient(Config{Server: srv, APIKey: secret})
	c.Retries = 0
	me, err := c.AuthMe(ctx)
	if err != nil {
		return fmt.Errorf("authentication failed: %w", err)
	}
	p, _ := me["principal"].(map[string]any)
	if _, err := saveConfig(Config{Server: srv, APIKey: secret}); err != nil {
		return err
	}
	displayName, _ := p["display_name"].(string)
	if displayName == "" {
		displayName, _ = p["DisplayName"].(string) // core.Principal has no JSON tags
	}
	if displayName != "" {
		fmt.Fprintf(out, "logged in as %s at %s\n", displayName, srv)
	} else {
		fmt.Fprintf(out, "logged in at %s\n", srv)
	}
	fmt.Fprintf(errOut, "credentials saved to %s (mode 0600)\n", configDisplayPath())
	return nil
}

func configDisplayPath() string {
	p, err := configPath()
	if err != nil {
		return "~/.config/spaces/config.json"
	}
	return p
}

func cmdWorkspaces(ctx context.Context, args []string, cfg Config, out io.Writer) error {
	fs := newFlagSet("workspaces list")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	c, err := requireAuth(cfg)
	if err != nil {
		return err
	}
	ws, err := c.ListWorkspaces(ctx)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(out, ws)
	}
	fmt.Fprintf(out, "%-20s %-26s %-24s %-14s %s\n", "ID", "NAME", "BASE DOMAIN", "POLICY", "PROFILE")
	for _, w := range ws {
		fmt.Fprintf(out, "%-20s %-26s %-24s %-14s %s\n", w.ID, w.Name, w.BaseDomain, w.ClassificationPolicy, w.SecurityProfile)
	}
	return nil
}

func cmdProjects(ctx context.Context, args []string, cfg Config, out io.Writer) error {
	fs := newFlagSet("projects list")
	workspace := fs.String("workspace", "", "filter by workspace ID")
	query := fs.String("q", "", "filter by slug or title")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	c, err := requireAuth(cfg)
	if err != nil {
		return err
	}
	prs, err := c.ListProjects(ctx, *workspace, *query)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(out, prs)
	}
	fmt.Fprintf(out, "%-22s %-24s %-18s %-8s %s\n", "ID", "SLUG", "WORKSPACE", "REV", "PUBLISH URL")
	for _, p := range prs {
		fmt.Fprintf(out, "%-22s %-24s %-18s %-8d %s\n", p.ID, p.Slug, p.WorkspaceID, p.CurrentRevision, p.PublishURL)
	}
	return nil
}

func cmdInit(ctx context.Context, args []string, cfg Config, out io.Writer) error {
	fs := newFlagSet("init")
	dir := fs.String("dir", ".", "directory for .spaces.json")
	project := fs.String("project", "", "project slug or ID")
	workspace := fs.String("workspace", "", "workspace ID")
	mode := fs.String("mode", "sync", "default deploy mode (sync or patch)")
	deployDir := fs.String("deploy-dir", "", "default directory to deploy (e.g. dist)")
	server := fs.String("server", cfg.Server, "server URL to pin in .spaces.json")
	force := fs.Bool("force", false, "overwrite existing .spaces.json")
	create := fs.Bool("create", false, "also create the project on the server")
	title := fs.String("title", "", "project title (with --create)")
	classification := fs.String("classification", "", "project classification (with --create)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if *mode != "" && *mode != "sync" && *mode != "patch" {
		return fmt.Errorf("invalid mode %q", *mode)
	}
	target := filepath.Join(*dir, projectConfigFile)
	if !*force {
		if _, err := os.Stat(target); err == nil {
			return fmt.Errorf("%s already exists (use --force to overwrite)", target)
		}
	}
	if *project == "" {
		return errors.New("--project is required")
	}
	if *create {
		c, err := requireAuth(cfg)
		if err != nil {
			return err
		}
		if *workspace == "" {
			return errors.New("--workspace is required with --create")
		}
		in := map[string]string{
			"workspace_id":   *workspace,
			"slug":           *project,
			"title":          *title,
			"classification": *classification,
		}
		pr, err := c.CreateProject(ctx, in)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "created project %s (%s)\n", pr.Slug, pr.ID)
	}
	local := ProjectConfig{
		Server:    strings.TrimRight(*server, "/"),
		Project:   *project,
		Workspace: *workspace,
		Mode:      *mode,
		Dir:       *deployDir,
	}
	if err := saveProjectConfig(*dir, local); err != nil {
		return err
	}
	fmt.Fprintf(out, "wrote %s (project %s, workspace %s)\n", target, local.Project, local.Workspace)
	return nil
}

func cmdDiff(ctx context.Context, args []string, cfg Config, local ProjectConfig, out io.Writer) error {
	fs := newFlagSet("diff")
	project := fs.String("project", "", "project slug or ID")
	workspace := fs.String("workspace", "", "workspace ID")
	from := fs.String("from", "", "compare snapshot ID (with --to)")
	to := fs.String("to", "", "compare snapshot ID (with --from)")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	c, err := requireAuth(cfg)
	if err != nil {
		return err
	}
	pr, err := resolveProject(ctx, c, *project, *workspace, local)
	if err != nil {
		return err
	}
	if *from != "" || *to != "" {
		if *from == "" || *to == "" {
			return errors.New("--from and --to must be given together")
		}
		diff, changes, err := c.SnapshotDiff(ctx, pr.ID, *from, *to)
		if err != nil {
			return err
		}
		if *asJSON {
			return writeJSON(out, map[string]any{"diff": diff, "changes": changes})
		}
		fmt.Fprint(out, diff)
		fmt.Fprintf(out, "changes: %d (%s)\n", len(changes), strings.Join(changeOps(changes), ", "))
		return nil
	}

	dir := fs.Arg(0)
	if dir == "" {
		dir = local.Dir
	}
	if dir == "" {
		if info, err := os.Stat("dist"); err == nil && info.IsDir() {
			dir = "dist"
		} else {
			dir = "."
		}
	}
	localManifest, err := WalkManifest(dir, WalkOptions{SkipHidden: true})
	if err != nil {
		return err
	}
	remote, err := c.ListFiles(ctx, pr.ID)
	if err != nil {
		return err
	}
	added, modified, deleted := Compare(remote, localManifest)
	if *asJSON {
		return writeJSON(out, map[string]any{
			"project":  pr.Slug,
			"dir":      dir,
			"added":    added,
			"modified": modified,
			"deleted":  deleted,
		})
	}
	fmt.Fprintf(out, "diff %s (%s) vs %s\n", pr.Slug, pr.ID, dir)
	for _, e := range added {
		fmt.Fprintf(out, "+ %s (%d bytes, %s)\n", e.Path, e.Size, e.SHA256[:16])
	}
	for _, e := range modified {
		fmt.Fprintf(out, "~ %s (%d bytes, %s)\n", e.Path, e.Size, e.SHA256[:16])
	}
	for _, e := range deleted {
		fmt.Fprintf(out, "- %s (%d bytes)\n", e.Path, e.Size)
	}
	if len(added)+len(modified)+len(deleted) == 0 {
		fmt.Fprintln(out, "no differences")
	}
	return nil
}

func cmdSnapshotCreate(ctx context.Context, args []string, cfg Config, local ProjectConfig, out io.Writer) error {
	fs := newFlagSet("snapshot create")
	project := fs.String("project", "", "project slug or ID")
	workspace := fs.String("workspace", "", "workspace ID")
	description := fs.String("description", "", "snapshot description")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	c, err := requireAuth(cfg)
	if err != nil {
		return err
	}
	pr, err := resolveProject(ctx, c, *project, *workspace, local)
	if err != nil {
		return err
	}
	snap, created, err := c.CreateSnapshot(ctx, pr.ID, *description)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(out, map[string]any{"snapshot": snap, "created": created})
	}
	if !created {
		fmt.Fprintln(out, "no snapshot created (manifest unchanged)")
		return nil
	}
	fmt.Fprintf(out, "snapshot %s created for %s (hash %s)\n", snap.ID, pr.Slug, snap.ManifestHash[:16])
	return nil
}

func cmdRollback(ctx context.Context, args []string, cfg Config, local ProjectConfig, out io.Writer) error {
	fs := newFlagSet("rollback")
	project := fs.String("project", "", "project slug or ID")
	workspace := fs.String("workspace", "", "workspace ID")
	deployment := fs.String("deployment", "", "deployment ID to roll back (default: active deployment)")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	c, err := requireAuth(cfg)
	if err != nil {
		return err
	}
	pr, err := resolveProject(ctx, c, *project, *workspace, local)
	if err != nil {
		return err
	}
	depID := *deployment
	if depID == "" {
		deps, err := c.ListDeployments(ctx, pr.ID)
		if err != nil {
			return err
		}
		for _, d := range deps {
			if d.Active {
				depID = d.ID
				break
			}
		}
		if depID == "" {
			return fmt.Errorf("no active deployment for %s", pr.Slug)
		}
	}
	dep, err := c.RollbackDeployment(ctx, depID)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(out, dep)
	}
	fmt.Fprintf(out, "rolled back to deployment %s (%s)\n", dep.ID, dep.PublishURL)
	return nil
}

func cmdShareCreate(ctx context.Context, args []string, cfg Config, local ProjectConfig, out io.Writer) error {
	fs := newFlagSet("share create")
	project := fs.String("project", "", "project slug or ID")
	workspace := fs.String("workspace", "", "workspace ID")
	label := fs.String("label", "", "share label")
	password := fs.String("password", "", "optional password")
	expiresAt := fs.String("expires-at", "", "expiry timestamp (RFC3339)")
	snapshot := fs.String("snapshot", "", "snapshot ID")
	deployment := fs.String("deployment", "", "deployment ID")
	email := fs.String("email", "", "recipient email (hashed)")
	confirmClass := fs.Bool("confirm-classification", false, "confirm YELLOW/policy classification")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	c, err := requireAuth(cfg)
	if err != nil {
		return err
	}
	pr, err := resolveProject(ctx, c, *project, *workspace, local)
	if err != nil {
		return err
	}
	sh, err := c.CreateShare(ctx, ShareOptions{
		ProjectID:    pr.ID,
		Label:        *label,
		Password:     *password,
		ExpiresAt:    *expiresAt,
		SnapshotID:   *snapshot,
		DeploymentID: *deployment,
		Email:        *email,
		ConfirmClass: *confirmClass,
	})
	if err != nil {
		return err
	}
	// The share token is a capability shown once on creation; it is not logged.
	shareURL := ""
	if sh.Token != "" {
		shareHost := ""
		if ws, err := c.GetWorkspace(ctx, pr.WorkspaceID); err == nil {
			shareHost = ws.ShareHost
		}
		if shareHost != "" {
			shareURL = "https://" + shareHost + "/share/" + sh.Token + "/"
		}
	}
	if *asJSON {
		return writeJSON(out, map[string]any{"id": sh.ID, "token": sh.Token, "url": shareURL, "expires_at": sh.ExpiresAt})
	}
	fmt.Fprintf(out, "share %s created for %s\n", sh.ID, pr.Slug)
	if shareURL != "" {
		fmt.Fprintf(out, "url: %s\n", shareURL)
	} else if sh.Token != "" {
		fmt.Fprintf(out, "token: %s\n", sh.Token)
	}
	fmt.Fprintln(out, "note: share token is shown only once; store it securely")
	return nil
}

func changeOps(changes []PreviewChange) []string {
	counts := map[string]int{}
	for _, ch := range changes {
		counts[ch.Operation]++
	}
	ops := make([]string, 0, len(counts))
	for _, op := range []string{"create", "update", "delete"} {
		if n := counts[op]; n > 0 {
			ops = append(ops, fmt.Sprintf("%d %s", n, op))
		}
	}
	return ops
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
