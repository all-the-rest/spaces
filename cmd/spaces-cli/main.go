// Command spaces is the command-line client for the Spaces management API.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const usage = `spaces — command-line client for Spaces

Usage:
  spaces login [--server URL] [--key KEY | --key-stdin]
  spaces workspaces list [--json]
  spaces projects list [--workspace ID] [--q QUERY] [--json]
  spaces init --project SLUG [--workspace ID] [--dir DIR] [--create] [--force]
  spaces deploy ./dist [--project SLUG | --workspace ID] [--draft] [--dry-run] [--mode sync|patch]
  spaces diff [DIR] [--project SLUG] [--from SNAP --to SNAP] [--json]
  spaces snapshot create [--project SLUG] [--description TEXT]
  spaces rollback [--project SLUG] [--deployment ID]
  spaces share create --project SLUG [--label TEXT] [--password TEXT] [--expires-at RFC3339]

Config: ~/.config/spaces/config.json (or SPACES_CONFIG), env SPACES_SERVER / SPACES_API_KEY.
`

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	return fs
}

// parseFlags allows options after positional arguments (Go's flag package
// otherwise stops parsing at the first non-flag argument).
func parseFlags(fs *flag.FlagSet, args []string) error {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			pos = append(pos, a)
			continue
		}
		name := strings.TrimLeft(a, "-")
		if j := strings.IndexByte(name, '='); j >= 0 {
			name = name[:j]
		}
		f := fs.Lookup(name)
		flags = append(flags, a)
		if f != nil && !isBoolFlag(f) && !strings.Contains(a, "=") && i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	return fs.Parse(append(flags, pos...))
}

func isBoolFlag(f *flag.Flag) bool {
	bf, ok := f.Value.(interface{ IsBoolFlag() bool })
	return ok && bf.IsBoolFlag()
}

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(os.Stdout, usage)
			return
		}
		fmt.Fprintf(os.Stderr, "spaces: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(out, usage)
		return nil
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "login":
		return cmdLogin(ctx, rest, cfg, out, errOut)
	case "version", "--version":
		fmt.Fprintln(out, "spaces-cli 0.1.0")
		return nil
	}

	// All remaining commands require a configured server and API key.
	c, err := requireAuth(cfg)
	if err != nil {
		return err
	}
	// Project-local defaults (.spaces.json) are looked up from cwd unless a
	// directory argument points elsewhere.
	local, err := loadProjectConfig(".")
	if err != nil {
		return err
	}
	// Use a pinned server from .spaces.json only when it matches the configured origin,
	// avoiding accidental credential disclosure to a different server.
	if local.Server != "" && local.Server != c.Server {
		fmt.Fprintf(errOut, "warning: .spaces.json server %s differs from configured server %s; using configured server\n", local.Server, c.Server)
	}

	switch cmd {
	case "workspaces":
		if len(rest) == 0 || rest[0] != "list" {
			return errors.New("usage: spaces workspaces list [--json]")
		}
		return cmdWorkspaces(ctx, rest[1:], cfg, out)
	case "projects":
		if len(rest) == 0 || rest[0] != "list" {
			return errors.New("usage: spaces projects list [--workspace ID] [--q QUERY] [--json]")
		}
		return cmdProjects(ctx, rest[1:], cfg, out)
	case "init":
		return cmdInit(ctx, rest, cfg, out)
	case "deploy":
		return cmdDeploy(ctx, rest, cfg, c, local, out, errOut)
	case "diff":
		return cmdDiff(ctx, rest, cfg, local, out)
	case "snapshot":
		if len(rest) == 0 || rest[0] != "create" {
			return errors.New("usage: spaces snapshot create [--project SLUG] [--description TEXT]")
		}
		return cmdSnapshotCreate(ctx, rest[1:], cfg, local, out)
	case "rollback":
		return cmdRollback(ctx, rest, cfg, local, out)
	case "share":
		if len(rest) == 0 || rest[0] != "create" {
			return errors.New("usage: spaces share create --project SLUG")
		}
		return cmdShareCreate(ctx, rest[1:], cfg, local, out)
	default:
		return fmt.Errorf("unknown command %q (try `spaces --help`)", cmd)
	}
}

func cmdDeploy(ctx context.Context, args []string, cfg Config, c *Client, local ProjectConfig, out, errOut io.Writer) error {
	fs := newFlagSet("deploy")
	project := fs.String("project", "", "project slug or ID")
	workspace := fs.String("workspace", "", "workspace ID")
	draft := fs.Bool("draft", false, "upload and commit without publishing")
	dryRun := fs.Bool("dry-run", false, "show plan only; perform no writes")
	mode := fs.String("mode", "", "commit mode: sync (default) or patch")
	retries := fs.Int("retries", 3, "retries per failed transfer")
	confirmClass := fs.Bool("confirm-classification", false, "confirm YELLOW/policy classification on publish")
	verbose := fs.Bool("verbose", false, "list every file in dry-run output")
	asJSON := fs.Bool("json", false, "print result summary as JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	dir := fs.Arg(0)
	if dir == "" {
		dir = local.Dir
	}
	if dir == "" {
		return errors.New("usage: spaces deploy ./dist [--project SLUG]")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	opts := DeployOptions{
		Dir:                   abs,
		Project:               *project,
		Workspace:             *workspace,
		Draft:                 *draft,
		DryRun:                *dryRun,
		Mode:                  *mode,
		Retries:               *retries,
		ConfirmClassification: *confirmClass,
		Verbose:               *verbose,
	}
	res, err := runDeploy(ctx, c, opts, local, out, errOut)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(out, res)
	}
	if !res.DryRun {
		fmt.Fprintf(out, "deployed %s: %d files, revision %d (+%d ~%d -%d, uploaded %d, reused %d)\n",
			res.Project.Slug, len(res.Manifest), res.Revision, res.Changes.Added, res.Changes.Modified,
			res.Changes.Deleted, res.Uploaded, res.Reused)
		if res.Published != nil {
			fmt.Fprintf(out, "published: %s\n", res.Published.PublishURL)
		} else {
			fmt.Fprintln(out, "draft: not published")
		}
	}
	return nil
}
