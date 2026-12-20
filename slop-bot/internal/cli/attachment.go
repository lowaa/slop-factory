package cli

import (
	"encoding/base64"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lowaa/slop-factory/slop-bot/internal/api"
)

func (a *app) attachmentCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "attachment",
		Short: "Upload an image for a ticket comment or message",
	}
	upload := &cobra.Command{
		Use:   "upload <file>",
		Short: "Upload an image and print its markdown/URL",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			raw, err := os.ReadFile(args[0])
			if err != nil {
				return err
			}
			ctype := mime.TypeByExtension(filepath.Ext(args[0]))
			if ctype == "" {
				ctype = http.DetectContentType(raw)
			}
			ctype = strings.TrimSpace(strings.Split(ctype, ";")[0])
			if !strings.HasPrefix(ctype, "image/") {
				return fmt.Errorf("attachment: %s is not an image (%s)", args[0], ctype)
			}
			out, err := call(a, cmd, api.UploadAttachmentRoute, &api.NewImage{
				Filename: filepath.Base(args[0]), ContentType: ctype, Data: base64.StdEncoding.EncodeToString(raw),
			})
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "![%s](%s)\n", out.Name, out.URL); err != nil {
				return err
			}
			return nil
		},
	}
	c.AddCommand(upload)
	return agentCmd(c)
}
