package rpcdriver

import (
	"bufio"
	"context"
	"errors"
	"io"
)

// maxLine bounds one protocol message. Harnesses put whole tool outputs in a
// line, so the default 64KiB scanner buffer is far too small.
const maxLine = 32 << 20

// oversizedPrefix is how much of an oversized line is kept for the codec
// (Oversizer): enough for a record's type and the small fields JSON
// encoders put before a long one.
const oversizedPrefix = 64 << 10

// stdoutLine is one line of stdout, or, oversized, the start of one.
type stdoutLine struct {
	b         []byte
	oversized bool
}

func (c *Conversation) nextLine(ctx context.Context) ([]byte, error) {
	for {
		select {
		case line, ok := <-c.lines:
			if !ok {
				return nil, errors.New("the harness exited during the handshake")
			}
			if line.oversized {
				c.opts.Logger.Warn("rpcdriver: dropped an oversized line in the handshake", "harness", c.opts.Harness)
				continue
			}
			return line.b, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// read owns stdout, passing each line on, until EOF. A line over MaxLine is
// passed on as its first bytes, for the codec to make what it can of
// (Oversizer), and reading goes on: stopping would leave the harness
// running with nobody reading its turn end or its exit.
func (c *Conversation) read() {
	stdout := c.proc.Stdout()
	defer func() { _ = stdout.Close() }()
	r := bufio.NewReaderSize(stdout, 64<<10)
	limit := c.opts.MaxLine
	if limit <= 0 {
		limit = maxLine
	}
	for {
		line, err := readLine(r, limit, min(oversizedPrefix, limit))
		if errors.Is(err, errLineTooLong) {
			c.lines <- stdoutLine{b: line, oversized: true}
			continue
		}
		if len(line) > 0 {
			c.lines <- stdoutLine{b: line}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				c.opts.Logger.Warn("rpcdriver: reading the harness", "harness", c.opts.Harness, "err", err)
			}
			break
		}
	}
	close(c.lines)
}

var errLineTooLong = errors.New("rpcdriver: line too long")

// readLine returns the next line without its LF, split on LF only (a JSON
// string may hold U+2028, which some line readers split on). A line longer
// than max is consumed, its first keep bytes returned with errLineTooLong,
// so the next call starts at the following line. At the end it returns any
// last unterminated line with io.EOF.
func readLine(r *bufio.Reader, max, keep int) ([]byte, error) {
	var line []byte
	tooLong := false
	for {
		chunk, err := r.ReadSlice('\n')
		if !tooLong {
			line = append(line, chunk...)
			if len(line) > max+1 { // +1: the LF isn't part of the line
				tooLong, line = true, line[:min(keep, len(line))]
			}
		}
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case err != nil:
			if tooLong {
				return line, errLineTooLong
			}
			return line, err
		case tooLong:
			return line, errLineTooLong
		default:
			return line[:len(line)-1], nil
		}
	}
}
