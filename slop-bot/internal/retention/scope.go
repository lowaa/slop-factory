package retention

import (
	"errors"
	"strconv"
	"time"
)

const (
	Expired = "expired"
	Ticket  = "ticket"
	Chat    = "conversation"
	Age     = "age"
)

var (
	ErrInvalid = errors.New("invalid retention selection")
	ErrStale   = errors.New("retention preview changed")
	ErrEarly   = errors.New("explicit confirmation required before expiry")
)

type Scope struct {
	Kind, ID string
	Days     uint32
}

func (s Scope) valid() bool {
	switch s.Kind {
	case Expired:
		return s.ID == "" && s.Days == 0
	case Age:
		return s.ID == "" && s.Days > 0 && s.Days <= uint32((1<<63-1)/(24*time.Hour))
	case Ticket, Chat:
		id, err := strconv.ParseInt(s.ID, 10, 64)
		return err == nil && id > 0 && strconv.FormatInt(id, 10) == s.ID && s.Days == 0
	default:
		return false
	}
}

func (s Scope) key() string {
	if s.Kind == Chat {
		return "conversation/" + s.ID
	}
	return s.ID
}
