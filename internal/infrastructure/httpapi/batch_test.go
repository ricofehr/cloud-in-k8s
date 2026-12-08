package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/application/auth"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

// tokens authenticates the bearer "token-<name>" as the caller <name>.
type tokens struct{}

func (tokens) Exchange(context.Context, string) (auth.AccessToken, error) {
	return auth.AccessToken{}, nil
}

func (tokens) Authenticate(_ context.Context, bearer, _ string) (auth.Principal, error) {
	name, valid := strings.CutPrefix(bearer, "token-")
	if !valid {
		return auth.Principal{}, apierror.New(apierror.Unauthenticated, "invalid credential")
	}
	return auth.Principal{Email: name}, nil
}

// echo is a service that answers each call with what it saw of it, and counts them.
type echo struct {
	calls atomic.Int32
	// held records whether the last call carried a hold deadline.
	held atomic.Bool
}

func (e *echo) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	e.calls.Add(1)
	_, bounded := HoldUntil(r.Context())
	e.held.Store(bounded)
	if strings.HasSuffix(r.URL.Path, "/missing") {
		WriteError(w, r, apierror.New(apierror.NotFound, "not found"))
		return
	}
	body, _ := io.ReadAll(r.Body)
	WriteJSON(w, http.StatusOK, map[string]string{"method": r.Method, "path": r.URL.Path, "caller": Caller(r).Email, "body": string(body)})
}

type call struct {
	id      string
	request string
}

func batchBody(calls ...call) (contentType string, body *bytes.Buffer) {
	body = &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	for _, c := range calls {
		header := textproto.MIMEHeader{"Content-Type": {"application/http"}}
		if c.id != "" {
			header.Set("Content-ID", c.id)
		}
		part, _ := writer.CreatePart(header)
		_, _ = part.Write([]byte(strings.ReplaceAll(c.request, "\n", "\r\n")))
	}
	_ = writer.Close()
	return "multipart/mixed; boundary=" + writer.Boundary(), body
}

type answer struct {
	id     string
	status int
	body   string
}

func sendBatch(t *testing.T, router *Router, path, bearer, contentType string, body io.Reader) (int, []answer) {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, path, body)
	request.Header.Set("Content-Type", contentType)
	if bearer != "" {
		request.Header.Set("Authorization", "Bearer "+bearer)
	}
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		return recorder.Code, nil
	}
	mediaType, parameters, err := mime.ParseMediaType(recorder.Header().Get("Content-Type"))
	if err != nil || mediaType != "multipart/mixed" {
		t.Fatalf("batch response of type %q", recorder.Header().Get("Content-Type"))
	}
	var answers []answer
	reader := multipart.NewReader(recorder.Body, parameters["boundary"])
	for {
		part, err := reader.NextPart()
		if err != nil {
			break
		}
		if part.Header.Get("Content-Type") != "application/http" {
			t.Errorf("response part of type %q", part.Header.Get("Content-Type"))
		}
		response, err := http.ReadResponse(bufio.NewReader(part), nil)
		if err != nil {
			t.Fatalf("response part is not an HTTP response: %v", err)
		}
		payload, _ := io.ReadAll(response.Body)
		answers = append(answers, answer{id: part.Header.Get("Content-ID"), status: response.StatusCode, body: string(payload)})
	}
	return recorder.Code, answers
}

func newBatchRouter() (*Router, *echo) {
	service := &echo{}
	return &Router{
		Services:      map[string]http.Handler{"compute": service, "iam": service},
		Authenticator: tokens{},
		Ready:         func(context.Context) error { return nil },
		BatchHold:     time.Second,
	}, service
}

func TestBatch(t *testing.T) {
	router, service := newBatchRouter()
	contentType, body := batchBody(
		call{"<item1@example.test>", "DELETE /compute/v1/projects/p/global/firewalls/a HTTP/1.1\n\n"},
		call{"<item2@example.test>", "GET https://cloud.example.test/compute/v1/projects/p/global/firewalls/missing HTTP/1.1\n\n"},
		call{"<item3@example.test>", "POST /iam/v1/projects/p/serviceAccounts HTTP/1.1\nContent-Type: application/json\nContent-Length: 15\nAuthorization: Bearer token-inner\n\n{\"accountId\":1}"},
	)
	status, answers := sendBatch(t, router, "/batch", "token-outer", contentType, body)
	if status != http.StatusOK || len(answers) != 3 {
		t.Fatalf("HTTP %d with %d parts", status, len(answers))
	}
	if answers[0].status != http.StatusOK || answers[0].id != "<response-item1@example.test>" ||
		!strings.Contains(answers[0].body, `"method":"DELETE"`) || !strings.Contains(answers[0].body, `"path":"/v1/projects/p/global/firewalls/a"`) ||
		!strings.Contains(answers[0].body, `"caller":"outer"`) {
		t.Errorf("first call: %+v", answers[0])
	}
	if answers[1].status != http.StatusNotFound || !strings.Contains(answers[1].body, "NOT_FOUND") || answers[1].id != "<response-item2@example.test>" {
		t.Errorf("a failing call is answered in its own part: %+v", answers[1])
	}
	if answers[2].status != http.StatusOK || !strings.Contains(answers[2].body, `"caller":"inner"`) || !strings.Contains(answers[2].body, `accountId`) {
		t.Errorf("a call with its own credential and a body: %+v", answers[2])
	}
	if service.calls.Load() != 3 || !service.held.Load() {
		t.Errorf("%d calls made; hold deadline set: %v", service.calls.Load(), service.held.Load())
	}
}

func TestBatchCallBodies(t *testing.T) {
	router, service := newBatchRouter()
	contentType, body := batchBody(
		// A part is delimited by the batch: its call needs no Content-Length to carry a body.
		call{"<no-length>", "PATCH /compute/v1/projects/p/global/firewalls/r HTTP/1.1\nContent-Type: application/json\n\n{\"priority\":7}"},
		call{"<too-long>", "PATCH /compute/v1/projects/p/global/firewalls/r HTTP/1.1\nContent-Length: 100\n\n{\"priority\":7}"},
		call{"<too-short>", "PATCH /compute/v1/projects/p/global/firewalls/r HTTP/1.1\nContent-Length: 5\n\n{\"priority\":7}"},
		call{"<chunked>", "PATCH /compute/v1/projects/p/global/firewalls/r HTTP/1.1\nTransfer-Encoding: chunked\n\n0\n\n"},
		call{"<bare-newlines>", "DELETE /compute/v1/projects/p/global/firewalls/r HTTP/1.1\n\n"},
	)
	// The last call is sent with bare line feeds, as some clients write them.
	raw := strings.Replace(body.String(), "DELETE /compute/v1/projects/p/global/firewalls/r HTTP/1.1\r\n\r\n", "DELETE /compute/v1/projects/p/global/firewalls/r HTTP/1.1\n\n", 1)
	status, answers := sendBatch(t, router, "/batch", "token-a", contentType, strings.NewReader(raw))
	if status != http.StatusOK || len(answers) != 5 {
		t.Fatalf("HTTP %d with %d parts", status, len(answers))
	}
	if answers[0].status != http.StatusOK || !strings.Contains(answers[0].body, `priority`) {
		t.Errorf("a body without Content-Length must reach the service whole: %+v", answers[0])
	}
	for i, name := range []string{"a declared length larger than the body", "a declared length smaller than the body"} {
		if answers[i+1].status != http.StatusBadRequest || !strings.Contains(answers[i+1].body, "Content-Length") {
			t.Errorf("%s must be refused, not passed on cut short: %+v", name, answers[i+1])
		}
	}
	if answers[3].status != http.StatusBadRequest {
		t.Errorf("a call with a transfer encoding of its own: %+v", answers[3])
	}
	if answers[4].status != http.StatusOK || !strings.Contains(answers[4].body, `"method":"DELETE"`) {
		t.Errorf("a call written with bare line feeds: %+v", answers[4])
	}
	if service.calls.Load() != 2 {
		t.Errorf("%d calls reached the service, want the two valid ones", service.calls.Load())
	}
}

func TestBatchCallsAreAuthenticatedLikeDirectCalls(t *testing.T) {
	router, service := newBatchRouter()
	contentType, body := batchBody(
		call{"<a>", "GET /compute/v1/projects/p/zones HTTP/1.1\n\n"},
		call{"<b>", "GET /compute/v1/projects/p/regions HTTP/1.1\nAuthorization: Bearer forged\n\n"},
	)
	status, answers := sendBatch(t, router, "/batch/compute/v1", "", contentType, body)
	if status != http.StatusOK || len(answers) != 2 || answers[0].status != http.StatusUnauthorized || answers[1].status != http.StatusUnauthorized {
		t.Errorf("a batch without a valid credential: HTTP %d %+v", status, answers)
	}
	if service.calls.Load() != 0 {
		t.Error("an unauthenticated call reached the service")
	}
}

func TestBatchLimits(t *testing.T) {
	get := "GET /compute/v1/projects/p/zones HTTP/1.1\n\n"

	t.Run("refused as a whole", func(t *testing.T) {
		router, service := newBatchRouter()
		many := make([]call, 101)
		for i := range many {
			many[i] = call{fmt.Sprintf("<%d>", i), get}
		}
		contentType, body := batchBody(many...)
		if status, _ := sendBatch(t, router, "/batch", "token-a", contentType, body); status != http.StatusBadRequest {
			t.Errorf("101 calls: HTTP %d", status)
		}
		large := call{"<big>", "POST /compute/v1/x HTTP/1.1\nContent-Length: 5000000\n\n" + strings.Repeat("x", 5_000_000)}
		contentType, body = batchBody(call{"<a>", get}, large)
		if status, _ := sendBatch(t, router, "/batch", "token-a", contentType, body); status != http.StatusBadRequest {
			t.Errorf("oversized batch: HTTP %d", status)
		}
		if status, _ := sendBatch(t, router, "/batch", "token-a", "application/json", strings.NewReader("{}")); status != http.StatusBadRequest {
			t.Errorf("not multipart: HTTP %d", status)
		}
		if status, _ := sendBatch(t, router, "/batch", "token-a", "multipart/mixed; boundary=x", strings.NewReader("--x--\r\n")); status != http.StatusBadRequest {
			t.Errorf("no call: HTTP %d", status)
		}
		if service.calls.Load() != 0 {
			t.Errorf("a batch refused as a whole made %d calls", service.calls.Load())
		}
	})

	t.Run("refused in their part", func(t *testing.T) {
		router, service := newBatchRouter()
		contentType, body := batchBody(
			call{"<nested>", "POST /batch/compute/v1 HTTP/1.1\n\n"},
			call{"<other>", "GET /iam/v1/roles HTTP/1.1\n\n"},
			call{"<garbage>", "this is not a request\n\n"},
			call{"<fine>", get},
		)
		status, answers := sendBatch(t, router, "/batch/compute/v1", "token-a", contentType, body)
		if status != http.StatusOK || len(answers) != 4 {
			t.Fatalf("HTTP %d with %d parts", status, len(answers))
		}
		for i, reason := range []string{"another batch", "only takes calls to the compute API", "valid HTTP request"} {
			if answers[i].status != http.StatusBadRequest || !strings.Contains(answers[i].body, reason) {
				t.Errorf("part %d: %+v", i, answers[i])
			}
		}
		if answers[3].status != http.StatusOK || service.calls.Load() != 1 {
			t.Errorf("the valid call must still be made: %+v, %d calls", answers[3], service.calls.Load())
		}
		wrongType := &bytes.Buffer{}
		writer := multipart.NewWriter(wrongType)
		part, _ := writer.CreatePart(textproto.MIMEHeader{"Content-Type": {"text/plain"}})
		_, _ = part.Write([]byte("hello"))
		_ = writer.Close()
		_, answers = sendBatch(t, router, "/batch", "token-a", "multipart/mixed; boundary="+writer.Boundary(), wrongType)
		if len(answers) != 1 || answers[0].status != http.StatusBadRequest {
			t.Errorf("a part that is not an HTTP request: %+v", answers)
		}
	})

	t.Run("paths that are not batch endpoints", func(t *testing.T) {
		router, _ := newBatchRouter()
		for _, target := range []struct{ method, path string }{
			{http.MethodGet, "/batch"}, {http.MethodPost, "/batch/compute"}, {http.MethodPost, "/batch/compute/v1/extra"},
		} {
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, httptest.NewRequest(target.method, target.path, nil))
			if recorder.Code != http.StatusNotFound {
				t.Errorf("%s %s: HTTP %d", target.method, target.path, recorder.Code)
			}
		}
	})
}
