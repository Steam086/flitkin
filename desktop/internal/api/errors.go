package api

import "errors"

const Version = "6.3.0"

type Failure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Failure) Error() string      { return e.Message }
func Fail(code, message string) error { return &Failure{code, message} }
func Code(err error) string {
	var f *Failure
	if errors.As(err, &f) {
		return f.Code
	}
	return "REQUEST_FAILED"
}
