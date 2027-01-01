package core

import (
	"errors"

	"flitkin/internal/diag"
)

func (p device) diagnosticPeer() uint32 {
	platform := p.OS
	if !p.isComputer() {
		platform = "android"
	} else if platform == "" {
		platform = "unknown"
	}
	return diag.PeerWithOS(p.Pin, platform)
}

// Keep the wire/UI error separate from the private cause (often a path or address).
type transferFailure struct {
	public, cause error
	detail        diag.Detail
}

func (e *transferFailure) Error() string                 { return e.public.Error() }
func (e *transferFailure) DiagnosticDetail() diag.Detail { return e.detail }
func (e *transferFailure) Unwrap() []error {
	if e.cause == nil {
		return []error{e.public}
	}
	return []error{e.public, e.cause}
}

func transferProblem(stage, reason string, public, cause error) error {
	return &transferFailure{public, cause, diag.Detail{Stage: stage, Reason: reason}}
}

// New diagnostic causes must not change UI/history classification.
func transferBusiness(err error) error {
	if failure, ok := err.(*transferFailure); ok {
		return failure.public
	}
	return err
}

func atStage(stage string, err error) error {
	var failure *transferFailure
	if err == nil || errors.As(err, &failure) {
		return err
	}
	return transferProblem(stage, "", err, nil)
}

func approvalFailure(code byte, public error) *transferFailure {
	d := diag.Detail{Stage: "approval"}
	switch code {
	case declined:
		d.Reason = "declined"
	case timedOut:
		d.Reason = "approval_timeout"
	case receiverBusy:
		d.Reason = "receiver_busy"
	default:
		d.Reason = "offer_rejected"
		return &transferFailure{public: public, detail: d}
	}
	d.OfferCode = int(code)
	return &transferFailure{public: public, detail: d}
}
