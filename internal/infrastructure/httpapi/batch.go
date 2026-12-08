package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

const (
	batchPath       = "/batch"
	maxBatchBytes   = 4 << 20
	maxBatchCalls   = 100
	contentHTTP     = "application/http"
	contentMixed    = "multipart/mixed"
	responseIDLabel = "response-"

	// DefaultHold is how long a call that waits for something may be held, and how long all
	// such calls of one batch may be held together.
	DefaultHold = 20 * time.Second
)

type holdKey struct{}

// WithHoldUntil bounds how long the calls made in a context may hold their caller waiting.
func WithHoldUntil(ctx context.Context, deadline time.Time) context.Context {
	return context.WithValue(ctx, holdKey{}, deadline)
}

// HoldUntil returns the time after which a call must no longer hold its caller, if the
// context sets one.
func HoldUntil(ctx context.Context) (time.Time, bool) {
	deadline, bounded := ctx.Value(holdKey{}).(time.Time)
	return deadline, bounded
}

// batchCall is one part of a batch: the call it holds, or why it cannot be made.
type batchCall struct {
	contentID string
	request   *http.Request
	refusal   error
}

// partResponse records the response to one call of a batch.
type partResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (p *partResponse) Header() http.Header         { return p.header }
func (p *partResponse) WriteHeader(status int)      { p.status = status }
func (p *partResponse) Write(b []byte) (int, error) { return p.body.Write(b) }

func isBatchPath(path string) bool {
	return path == batchPath || strings.HasPrefix(path, batchPath+"/")
}

// batchScope returns the service a batch path is limited to, empty for the batch endpoint of
// every service, and whether the path is a batch endpoint at all.
func batchScope(path string) (service string, valid bool) {
	segments := strings.Split(strings.Trim(strings.TrimPrefix(path, batchPath), "/"), "/")
	switch {
	case len(segments) == 1 && segments[0] == "":
		return "", true
	case len(segments) == 2 && segments[0] != "" && segments[1] != "":
		return segments[0], true
	}
	return "", false
}

// batch serves Google's HTTP batch format: a multipart/mixed body whose parts each hold one
// API call. Every call goes through the same path as a direct one, authentication included,
// and is answered in a part of the response.
func (rt *Router) batch(w http.ResponseWriter, r *http.Request) {
	service, valid := batchScope(r.URL.Path)
	if !valid || r.Method != http.MethodPost {
		WriteUnmatched(w, r)
		return
	}
	calls, err := readBatch(w, r, service)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	hold := rt.BatchHold
	if hold == 0 {
		hold = DefaultHold
	}
	ctx := WithHoldUntil(r.Context(), time.Now().Add(hold))

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for _, call := range calls {
		response := &partResponse{header: http.Header{}, status: http.StatusOK}
		if call.refusal != nil {
			WriteError(response, r, call.refusal)
		} else {
			rt.serveLogged(response, call.request.WithContext(ctx), rt.service)
		}
		// Writing to a buffer cannot fail.
		_ = writePart(writer, call.contentID, response)
	}
	_ = writer.Close()
	w.Header().Set("Content-Type", contentMixed+"; boundary="+writer.Boundary())
	w.WriteHeader(http.StatusOK)
	// A failed write means the client went away; there is nobody left to tell.
	_, _ = w.Write(body.Bytes())
}

// readBatch reads every call of a batch before any is made, so that a batch that is refused
// as a whole has no effect.
func readBatch(w http.ResponseWriter, r *http.Request, service string) ([]batchCall, error) {
	malformed := apierror.New(apierror.InvalidArgument, "a batch request must be a %s body", contentMixed)
	mediaType, parameters, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != contentMixed || parameters["boundary"] == "" {
		return nil, malformed
	}
	reader := multipart.NewReader(http.MaxBytesReader(w, r.Body, maxBatchBytes), parameters["boundary"])
	var calls []batchCall
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		var tooLarge *http.MaxBytesError
		raw, readErr := []byte(nil), err
		if readErr == nil {
			raw, readErr = io.ReadAll(part)
		}
		switch {
		case errors.As(readErr, &tooLarge):
			return nil, apierror.New(apierror.InvalidArgument, "a batch request holds at most %d bytes", maxBatchBytes)
		case readErr != nil:
			return nil, malformed
		case len(calls) == maxBatchCalls:
			return nil, apierror.New(apierror.InvalidArgument, "a batch request holds at most %d calls", maxBatchCalls)
		}
		calls = append(calls, parseCall(part.Header, raw, r.Header.Get("Authorization"), service))
	}
	if len(calls) == 0 {
		return nil, malformed
	}
	return calls, nil
}

// parseCall reads the API call a part holds. A call the batch cannot make is answered in its
// own part, and does not stop the others.
func parseCall(header textproto.MIMEHeader, raw []byte, authorization, service string) batchCall {
	call := batchCall{contentID: header.Get("Content-ID")}
	mediaType, _, err := mime.ParseMediaType(header.Get("Content-Type"))
	if err != nil || mediaType != contentHTTP {
		call.refusal = apierror.New(apierror.InvalidArgument, "a part of a batch request must be of type %s", contentHTTP)
		return call
	}
	request, err := readCall(raw)
	switch {
	case err != nil:
		call.refusal = err
	case isBatchPath(request.URL.Path):
		call.refusal = apierror.New(apierror.InvalidArgument, "a batch request cannot hold another batch request")
	case service != "" && !strings.HasPrefix(request.URL.Path, "/"+service+"/"):
		call.refusal = apierror.New(apierror.InvalidArgument, "this batch endpoint only takes calls to the %s API", service)
	}
	if call.refusal != nil {
		return call
	}
	if request.Header.Get("Authorization") == "" && authorization != "" {
		request.Header.Set("Authorization", authorization)
	}
	call.request = request
	return call
}

// readCall parses the HTTP request a part holds. Its body is everything after its headers: a
// part is already delimited by the batch, so a call needs no Content-Length. One that states
// a length must state the right one, or part of its body would silently be lost.
func readCall(raw []byte) (*http.Request, error) {
	invalid := apierror.New(apierror.InvalidArgument, "a part of the batch request does not hold a valid HTTP request")
	head, body, found := bytes.Cut(raw, []byte("\r\n\r\n"))
	if !found {
		head, body, _ = bytes.Cut(raw, []byte("\n\n"))
	}
	request, err := http.ReadRequest(bufio.NewReader(io.MultiReader(bytes.NewReader(head), strings.NewReader("\r\n\r\n"))))
	if err != nil || len(request.TransferEncoding) > 0 {
		return nil, invalid
	}
	if declared := request.Header.Get("Content-Length"); declared != "" && declared != strconv.Itoa(len(body)) {
		return nil, apierror.New(apierror.InvalidArgument,
			"a part of the batch request states a Content-Length of %s and holds a body of %d bytes", declared, len(body))
	}
	request.Body, request.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	return request, nil
}

// responseID derives the Content-ID of a response part from that of its call, as Google does:
// "<id>" becomes "<response-id>".
func responseID(contentID string) string {
	if inner, bracketed := strings.CutPrefix(contentID, "<"); bracketed {
		return "<" + responseIDLabel + inner
	}
	return responseIDLabel + contentID
}

func writePart(writer *multipart.Writer, contentID string, response *partResponse) error {
	header := textproto.MIMEHeader{"Content-Type": {contentHTTP}}
	if contentID != "" {
		header.Set("Content-ID", responseID(contentID))
	}
	part, err := writer.CreatePart(header)
	if err != nil {
		return err
	}
	response.header.Set("Content-Length", fmt.Sprint(response.body.Len()))
	if _, err := fmt.Fprintf(part, "HTTP/1.1 %d %s\r\n", response.status, http.StatusText(response.status)); err != nil {
		return err
	}
	if err := response.header.Write(part); err != nil {
		return err
	}
	_, err = fmt.Fprintf(part, "\r\n%s", response.body.Bytes())
	return err
}
