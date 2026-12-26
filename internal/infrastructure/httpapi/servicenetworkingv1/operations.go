package servicenetworkingv1

import (
	"strings"

	"github.com/ricofehr/cloud-in-k8s/internal/application/servicenetworking"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/operation"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/servicenetworking"
)

const (
	// operationPrefix starts the id of a Service Networking operation, so that no other API's
	// operation is ever read as one.
	operationPrefix = "sn."
	// failedUID stands for the target of an operation that failed when it was requested: no
	// object was written, so there is no uid to pin.
	failedUID = "-"
)

// operationBody is a long-running operation of Service Networking.
type operationBody struct {
	Name     string          `json:"name"`
	Done     bool            `json:"done"`
	Error    *operationError `json:"error,omitempty"`
	Response any             `json:"response,omitempty"`
}

type operationError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type typedConnection struct {
	Type string `json:"@type"`
	connection
}

type empty struct {
	Type string `json:"@type"`
}

// operationName writes the change an operation tracks and, when it failed on request, its
// failure: the platform keeps no operation records.
func operationName(op servicenetworking.Operation) string {
	ref := op.Ref
	if op.Failure == nil {
		return operationPrefix + ref.Encode()
	}
	ref.UID = failedUID
	return operationPrefix + ref.Encode() + "." + op.Failure.Token()
}

// parseOperation reads an operation id written by operationName. Anything else is NOT_FOUND.
func parseOperation(id string) (servicenetworking.Operation, error) {
	notFound := apierror.New(apierror.NotFound, "operation not found")
	rest, found := strings.CutPrefix(id, operationPrefix)
	if !found {
		return servicenetworking.Operation{}, notFound
	}
	encoded, token, failed := strings.Cut(rest, ".")
	ref, err := operation.Decode(encoded)
	if err != nil {
		return servicenetworking.Operation{}, notFound
	}
	if !failed {
		if ref.UID == failedUID {
			return servicenetworking.Operation{}, notFound
		}
		return servicenetworking.Operation{Ref: ref}, nil
	}
	failure, valid := domain.ParseFailure(token)
	if !valid || ref.UID != failedUID {
		return servicenetworking.Operation{}, notFound
	}
	return servicenetworking.Operation{Ref: ref, Failure: failure}, nil
}

// pending renders the operation a mutating call returns. A failure decided on request is
// already done.
func pending(op servicenetworking.Operation) operationBody {
	if op.Failure != nil {
		return renderOperation(op, servicenetworking.Polled{State: operation.State{Done: true, Err: op.Failure.Err()}})
	}
	return operationBody{Name: "operations/" + operationName(op)}
}

func renderOperation(op servicenetworking.Operation, polled servicenetworking.Polled) operationBody {
	body := operationBody{Name: "operations/" + operationName(op), Done: polled.State.Done}
	switch {
	case !polled.State.Done:
	case polled.State.Err != nil:
		body.Error = &operationError{Code: polled.State.Err.Status.RPCCode(), Message: polled.State.Err.Message}
	case polled.Connection != nil:
		body.Response = typedConnection{Type: connectionType, connection: render(*polled.Connection)}
	default:
		body.Response = empty{Type: emptyType}
	}
	return body
}
