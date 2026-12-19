package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"golang.org/x/sys/unix"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
	"github.com/lowaa/slop-factory/slop-bot/internal/control"
)

func (a *app) artifactCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "artifact",
		Short: "Publish and inspect immutable ticket evidence",
	}
	c.AddCommand(a.artifactAddCmd(), a.artifactListCmd(), a.artifactShowCmd(), a.artifactGetCmd())
	return agentCmd(c)
}

func (a *app) artifactAddCmd() *cobra.Command {
	var file, title, repo string
	c := &cobra.Command{
		Use:   "add --file <path> --title <title> [--repo <name>]",
		Short: "Publish evidence on your ticket (same repo and title adds a revision)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			f, err := os.OpenFile(file, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0) // #nosec G304 -- the CLI reads an explicit local --file, checked below
			if err != nil {
				return err
			}
			defer func() { _ = f.Close() }()
			info, err := f.Stat()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return withExit(exitUsage, errors.New("--file must name a regular file"))
			}
			q := url.Values{"title": {title}, "repo": {repo}, "size": {strconv.FormatInt(info.Size(), 10)}}
			rev, err := call(a, cmd, api.ArtifactAddRoute, &api.Upload{Body: f}, control.Query(q))
			if err != nil {
				return err
			}
			return a.emitArtifact(cmd, rev)
		},
	}
	c.Flags().StringVar(&file, "file", "", "regular file to upload")
	c.Flags().StringVar(&title, "title", "", "title of this evidence")
	c.Flags().StringVar(&repo, "repo", "", "assigned repo (default primary)")
	_ = c.MarkFlagRequired("file")
	_ = c.MarkFlagRequired("title")
	return agentCmd(c)
}

func (a *app) artifactListCmd() *cobra.Command {
	var ticket string
	c := &cobra.Command{
		Use:   "list --ticket <id>",
		Short: "List the ticket's artifact revisions",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			rows, err := call(a, cmd, api.ArtifactListRoute, nil, control.Query(url.Values{"ticket": {ticket}}))
			if err != nil {
				return err
			}
			return a.emit(cmd, rows, func(w io.Writer) error {
				for i := range *rows {
					if err := writeArtifact(w, &(*rows)[i]); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
	c.Flags().StringVar(&ticket, "ticket", "", "ticket ID")
	_ = c.MarkFlagRequired("ticket")
	return agentCmd(c)
}

func (a *app) artifactShowCmd() *cobra.Command {
	return agentCmd(&cobra.Command{
		Use:   "show <id>",
		Short: "Show an exact artifact revision",
		Args:  artifactID,
		RunE: func(cmd *cobra.Command, args []string) error {
			rev, err := call(a, cmd, api.ArtifactShowRoute, nil, control.Params(args[0]))
			if err != nil {
				return err
			}
			return a.emitArtifact(cmd, rev)
		},
	})
}

func artifactID(cmd *cobra.Command, args []string) error {
	if err := cobra.ExactArgs(1)(cmd, args); err != nil {
		return err
	}
	if uuid.Validate(args[0]) != nil {
		return errors.New("invalid artifact ID")
	}
	return nil
}

func (a *app) emitArtifact(cmd *cobra.Command, r *api.Artifact) error {
	return a.emit(cmd, r, func(w io.Writer) error { return writeArtifact(w, r) })
}

func writeArtifact(w io.Writer, r *api.Artifact) error {
	if r.Agent == "" {
		_, err := fmt.Fprintf(w, "%s  private attachment %q (%d bytes)\n", r.ID, r.Title, r.Size)
		return err
	}
	_, err := fmt.Fprintf(w, "%s  v%d  %q (%d bytes)  ticket %s  repo %q  by %s\n", r.ID, r.Revision, r.Title, r.Size, r.Ticket, r.Repo, r.Agent)
	return err
}

func (a *app) artifactGetCmd() *cobra.Command {
	var output string
	c := &cobra.Command{
		Use:   "get <id> --output <path>",
		Short: "Extract a revision to a new file (user only, --json prints a receipt)",
		Args:  artifactID,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.client()
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), api.TransferTimeout)
			defer cancel()
			out, err := control.Download(ctx, c, api.ArtifactGetRoute, control.Params(args[0]))
			if err != nil {
				return err
			}
			defer func() { _ = out.Body.Close() }()
			if err = extractArtifact(output, out); err != nil {
				return err
			}
			receipt := struct {
				ID     string `json:"id"`
				Size   int64  `json:"size"`
				SHA256 string `json:"sha256"`
			}{args[0], out.Size, out.SHA256}
			return a.emit(cmd, receipt, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "wrote %s (%d bytes) to %q\n", args[0], out.Size, output)
				return err
			})
		},
	}
	c.Flags().StringVar(&output, "output", "", "new file to create")
	_ = c.MarkFlagRequired("output")
	return c
}

// Pin the destination directory and link only a verified, closed file.
// Link fails atomically for an existing name, even a dangling symlink.
func extractArtifact(path string, d *api.Download) error {
	dir, name := filepath.Split(path)
	if name == "" || name == "." || name == ".." {
		return errors.New("--output needs a file name")
	}
	if dir == "" {
		dir = "."
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	tmp := ".slop-bot-" + uuid.NewString()
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = root.Remove(tmp) }()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), d.Body)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if n != d.Size || hex.EncodeToString(h.Sum(nil)) != d.SHA256 {
		return errors.New("artifact transfer failed integrity check")
	}
	return root.Link(tmp, name)
}
