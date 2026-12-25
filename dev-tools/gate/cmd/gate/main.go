package main

import (
	"os"
	"runtime"
	"time"

	"github.com/lowaa/slop-factory/dev-tools/gate/internal/memcap"
	"github.com/lowaa/slop-factory/dev-tools/gate/internal/proc"
	"github.com/lowaa/slop-factory/dev-tools/gate/internal/settings"
)

func main() {
	home, _ := os.UserHomeDir()
	app := &App{
		Limits: memcap.System(),
		Poll:   500 * time.Millisecond,
		In:     os.Stdin, Out: os.Stdout, Err: os.Stderr,
		Machine: &settings.Machine{Getenv: os.Getenv, Home: home, CPUs: runtime.NumCPU(), MemGB: proc.MachineGB()},
	}
	os.Exit(app.Run(os.Args[1:]))
}
