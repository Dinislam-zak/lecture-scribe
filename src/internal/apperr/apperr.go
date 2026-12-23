package apperr

import (
	"errors"
	"fmt"
)

type Permanent struct{ Msg string }

func (e Permanent) Error() string { return e.Msg }

func IsPermanent(err error) bool {
	var p Permanent
	return errors.As(err, &p)
}

func FromStatus(status int, msg string) error {
	if status >= 400 && status < 500 && status != 429 {
		return Permanent{Msg: msg}
	}
	return fmt.Errorf("%s (HTTP %d)", msg, status)
}