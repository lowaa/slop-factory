package models

import (
	_ "embed"

	"github.com/lowaa/slop-factory/slop-voice/internal/config"
)

//go:embed catalogue.yaml
var builtin []byte

// Builtin is the catalogue this build comes with.
func Builtin() (*config.Catalogue, error) { return config.ParseCatalogue(builtin) }
