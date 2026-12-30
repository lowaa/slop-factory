package transcribecpp

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"math"

	"github.com/lowaa/slop-factory/slop-voice/internal/content"
	"github.com/lowaa/slop-factory/slop-voice/internal/provider"
)

// What goes between Slop Voice and engines/transcribe_host.c. Numbers are 4 bytes,
// little-endian, and a text is its length in bytes and then those.
//
// A request is opTranscribe, how many terms of vocabulary there are, each as a text, how
// many samples there are, and those as they are in a content.Buffer. The host takes one
// at a time. Until it has answered, opCancel is all that may follow.
//
// A message from the host is its length, and then a status and what goes with it. The
// first says that the model is loaded: the names of its architecture and its variant.
// Each other answers a request: the text, how many words it has, each as a text, and how
// many tokens, each as the word it is in, how sure it is and its text. A model that
// doesn't tell how sure it is has no words or tokens there.
const (
	opTranscribe = 1
	opCancel     = 2

	statusDone   = 0
	statusNoCard = 2

	maxMessage = 4 << 20
	sampleRate = 16000
)

var errRate = errors.New("transcribecpp: not the sample rate it takes")

// ask writes r, with no more than l of what came before a short sound. If its audio is
// discarded meanwhile the rest is silence, as the host was told how much comes, and the
// error is content.ErrDiscarded.
func ask(to io.Writer, r *provider.Recording, l lead) error {
	size := r.Audio.Len()
	from := l.skipped(r.Before, size)
	size -= from
	head := []byte{opTranscribe}
	var terms []string
	for _, term := range r.Vocabulary {
		terms = append(terms, term.Reveal())
	}
	// To Parakeet they are as names are: it favours a term that it has begun to hear, and
	// never makes one of nothing.
	terms = append(terms, r.Orders...)
	head = appendNumber(head, len(terms))
	for _, text := range terms {
		head = append(appendNumber(head, len(text)), text...)
	}
	head = appendNumber(head, size/content.BytesPerSample)
	if _, err := to.Write(head); err != nil {
		return err
	}
	written, err := io.CopyN(to, r.Audio.ReaderFrom(from), int64(size))
	if errors.Is(err, content.ErrDiscarded) {
		if _, broken := to.Write(make([]byte, int64(size)-written)); broken != nil {
			return broken
		}
	}
	return err
}

func appendNumber(to []byte, n int) []byte {
	return binary.LittleEndian.AppendUint32(to, uint32(n)) // #nosec G115 -- far below 4 GiB: utterances are bounded
}

// message is one from the host. Once it is found to be short, all that is read of it is
// zero, and broken says so.
type message struct {
	rest   []byte
	broken bool
}

func receive(from *bufio.Reader) (*message, error) {
	var head [4]byte
	if _, err := io.ReadFull(from, head[:]); err != nil {
		return nil, err
	}
	size := binary.LittleEndian.Uint32(head[:])
	if size > maxMessage {
		return nil, errFailed
	}
	raw := make([]byte, size)
	if _, err := io.ReadFull(from, raw); err != nil {
		return nil, err
	}
	return &message{rest: raw}, nil
}

func (m *message) take(n int) []byte {
	if n < 0 || n > len(m.rest) {
		m.rest, m.broken = nil, true
		return nil
	}
	taken := m.rest[:n]
	m.rest = m.rest[n:]
	return taken
}

func (m *message) status() byte {
	if b := m.take(1); b != nil {
		return b[0]
	}
	return 0
}

func (m *message) number() uint32 {
	if b := m.take(4); b != nil {
		return binary.LittleEndian.Uint32(b)
	}
	return 0
}

func (m *message) text() string { return string(m.take(int(m.number()))) }

// answer is a transcript as the host has it.
type answer struct {
	text   string
	words  []string
	tokens []token
}

type token struct {
	word int
	// p is what the model makes of it: see sureness. NaN if it doesn't tell.
	p    float64
	text string
}

func (m *message) answer() (*answer, error) {
	a := &answer{text: m.text()}
	for n := m.number(); n > 0 && !m.broken; n-- {
		a.words = append(a.words, m.text())
	}
	for n := m.number(); n > 0 && !m.broken; n-- {
		a.tokens = append(a.tokens, token{word: int(m.number()), p: float64(math.Float32frombits(m.number())), text: m.text()})
	}
	if m.broken || len(m.rest) > 0 {
		return nil, errFailed
	}
	return a, nil
}
