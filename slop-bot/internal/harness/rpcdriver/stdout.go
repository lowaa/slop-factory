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

// stdoutLine is one line of stdout, or, oversized, the start of one. end
// is the offset in stdout just past it: what has been dealt with once the
// line has (consumer).
type stdoutLine struct {
	b         []byte
	oversized bool
	end       int64
}

// consumer is a Process whose output is kept until the driver says it is
// done with it (rpchost's, in files).
type consumer interface {
	Consumed(off int64)
}

// releaser is a Process with something to clean up once the driver is done
// with it: what rpchost keeps of a session.
type releaser interface {
	Release()
}

func (c *Conversation) nextLine(ctx context.Context) ([]byte, error) {
	for {
		select {
		case line, ok := <-c.lines:
			if !ok {
				return nil, errors.New("the harness exited during the handshake")
			}
			c.pos = line.end // dispatch isn't running yet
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
	pos := c.start
	for {
		line, n, err := readLine(r, limit, min(oversizedPrefix, limit))
		pos += int64(n)
		if errors.Is(err, errLineTooLong) {
			c.lines <- stdoutLine{b: line, oversized: true, end: pos}
			continue
		}
		if len(line) > 0 {
			c.lines <- stdoutLine{b: line, end: pos}
		}
		if err != nil {
			// A session let go of ends its reading by closing stdout.
			if !errors.Is(err, io.EOF) && !c.letGo() {
				c.opts.Logger.Warn("rpcdriver: reading the harness", "harness", c.opts.Harness, "err", err)
			}
			break
		}
	}
	close(c.lines)
}

var errLineTooLong = errors.New("rpcdriver: line too long")

// readLine returns the next line without its LF, split on LF only (a JSON
// string may hold U+2028, which some line readers split on), and how many
// bytes it consumed. A line longer than max is consumed, its first keep
// bytes returned with errLineTooLong, so the next call starts at the
// following line. At the end it returns any last unterminated line with
// io.EOF.
func readLine(r *bufio.Reader, max, keep int) (line []byte, n int, err error) {
	tooLong := false
	for {
		chunk, err := r.ReadSlice('\n')
		n += len(chunk)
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
				return line, n, errLineTooLong
			}
			return line, n, err
		case tooLong:
			return line, n, errLineTooLong
		default:
			return line[:len(line)-1], n, nil
		}
	}
}
