package setup

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v3"

	"github.com/lowaa/slop-factory/slop-bot/internal/config"
)

const WebSection = "\n# No login. Anyone who can reach this port has developer access.\nweb:\n  enabled: true\n  listen: " + config.DefaultWebListen + "\n"

// EnableWeb only appends to a pre-web config. In particular an explicit
// disabled listener may have a non-loopback address the user wants kept off.
func EnableWeb(path, home string) (*config.Config, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- user-selected config
	if err != nil {
		return nil, err
	}
	var keys map[string]yaml.Node
	if err := yaml.Unmarshal(raw, &keys); err != nil {
		return nil, err
	}
	if _, ok := keys["web"]; ok {
		return nil, nil
	}
	cfg, err := config.Parse(append(raw, WebSection...), filepath.Dir(path), home)
	if err != nil || !cfg.Web.Enabled || cfg.Web.Listen != config.DefaultWebListen {
		return nil, fmt.Errorf("cannot append a web section safely; edit %s to enable web", path)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0) // #nosec G304 -- same config, never truncate
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	current, err := io.ReadAll(f)
	if err != nil || !bytes.Equal(current, raw) {
		return nil, errors.New("config changed during install")
	}
	if _, err = f.WriteString(WebSection); err != nil {
		return nil, err
	}
	return cfg, nil
}
