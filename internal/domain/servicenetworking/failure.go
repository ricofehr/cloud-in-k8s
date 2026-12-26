package servicenetworking

import (
	"strings"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
)

// Failure codes: what a connection operation can end with, decided when it was requested.
const (
	failureModifyRanges = "modify-ranges"
	failureUnknownRange = "unknown-range"
	failureNeedsForce   = "needs-force"
	failureRangeUsed    = "range-used"
	failureInUse        = "in-use"
)

// Failure is a refusal that Service Networking reports as the outcome of an operation rather
// than as the answer to the request. It is small enough to travel in the operation's name:
// a code, and the name of the range it is about, if any.
type Failure struct {
	Code  string
	Range string
}

func (f *Failure) Error() string { return f.apiError().Error() }

// Unwrap lets the failure be read as the API error it ends the operation with.
func (f *Failure) Unwrap() error { return f.apiError() }

// Err returns the API error the operation ends with.
func (f *Failure) Err() *apierror.Error { return f.apiError() }

func (f *Failure) apiError() *apierror.Error {
	switch f.Code {
	case failureModifyRanges:
		return apierror.New(apierror.FailedPrecondition, "Cannot modify allocated ranges in CreateConnection. Please use UpdateConnection.")
	case failureUnknownRange:
		return apierror.New(apierror.FailedPrecondition, "range %q is no global address with purpose VPC_PEERING of the network", f.Range)
	case failureNeedsForce:
		return apierror.New(apierror.FailedPrecondition, "removing range %q from the connection needs force: producers may hold addresses in it", f.Range)
	case failureRangeUsed:
		return apierror.New(apierror.FailedPrecondition, "range %q holds a producer subnetwork and cannot be removed", f.Range)
	}
	return apierror.New(apierror.FailedPrecondition, "Failed to delete connection; Producer services (e.g. CloudSQL, Cloud Memstore, etc.) are still using this connection.")
}

// Token writes the failure the way it travels in an operation name.
func (f *Failure) Token() string {
	if f.Range == "" {
		return f.Code
	}
	return f.Code + "~" + f.Range
}

// ParseFailure reads a failure written by Token.
func ParseFailure(token string) (*Failure, bool) {
	code, subject, _ := strings.Cut(token, "~")
	switch code {
	case failureModifyRanges, failureInUse:
		return &Failure{Code: code}, subject == ""
	case failureUnknownRange, failureNeedsForce, failureRangeUsed:
		return &Failure{Code: code, Range: subject}, compute.ValidName(subject)
	}
	return nil, false
}

// UnknownRange is the failure of a connection naming something that is no range of its network.
func UnknownRange(name string) *Failure { return &Failure{Code: failureUnknownRange, Range: name} }
