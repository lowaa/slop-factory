// Command slop-voice-onnx is the engine process that package onnx starts. It
// is a program of its own because ONNX Runtime needs cgo and can crash.
package main

import (
	"os"
	"path/filepath"
	"syscall"

	"github.com/lowaa/slop-factory/slop-voice/internal/onnxhost"
)

// library is ONNX Runtime's file, beside the program.
const library = "libonnxruntime.so"

func main() { os.Exit(run()) }

func run() int {
	out, err := claimStdout()
	if err != nil {
		return 1
	}
	self, err := os.Executable()
	if err != nil {
		return 1
	}
	r, err := newRuntime(filepath.Join(filepath.Dir(self), library))
	if err != nil {
		return 1
	}
	if err := onnxhost.Serve(os.Stdin, out, r); err != nil {
		return 1
	}
	return 0
}

// claimStdout keeps stdout for the answers alone: anything a library prints
// would break them, so it goes to stderr.
func claimStdout() (*os.File, error) {
	fd, err := syscall.Dup(syscall.Stdout)
	if err != nil {
		return nil, err
	}
	syscall.CloseOnExec(fd)
	if err := syscall.Dup3(syscall.Stderr, syscall.Stdout, 0); err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), "answers"), nil
}
