package models

import "github.com/lowaa/slop-factory/slop-voice/internal/config"

// Place is place, whose second step nothing outside can make fail.
func (s *Store) Place(m *config.Model, dir string) error { return s.place(m, dir) }
