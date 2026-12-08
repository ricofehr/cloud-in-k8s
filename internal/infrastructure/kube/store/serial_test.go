package store_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

// cluster stands for the part of the Kubernetes API a serial console is read through: the
// log of a container of a pod.
type cluster struct {
	logs map[string]string
	// logStatus, when set, is what asking for a log answers.
	logStatus int
	requests  int
	lastLimit string
}

func (c *cluster) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const pods = "/api/v1/namespaces/cloud-demo-project/pods/"
	c.requests++
	if !strings.HasPrefix(r.URL.Path, pods) || !strings.HasSuffix(r.URL.Path, "/log") || r.URL.Query().Get("container") != "guest-console-log" {
		http.NotFound(w, r)
		return
	}
	c.lastLimit = r.URL.Query().Get("limitBytes")
	if c.logStatus != 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(c.logStatus)
		_ = json.NewEncoder(w).Encode(metav1.Status{
			TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"}, Status: metav1.StatusFailure, Code: int32(c.logStatus), //nolint:gosec // An HTTP status.
			Reason: map[int]metav1.StatusReason{http.StatusBadRequest: metav1.StatusReasonBadRequest, http.StatusInternalServerError: metav1.StatusReasonInternalError}[c.logStatus],
		})
		return
	}
	limit, _ := strconv.Atoi(c.lastLimit)
	log := c.logs[strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, pods), "/log")]
	_, _ = w.Write([]byte(log[:min(limit, len(log))]))
}

func TestSerialConsole(t *testing.T) {
	api := &cluster{logs: map[string]string{}}
	server := httptest.NewServer(api)
	defer server.Close()
	object := &v1alpha1.ComputeInstance{ObjectMeta: metav1.ObjectMeta{
		Namespace: "cloud-demo-project", Name: "us-central1-a.vm-1", UID: "0123-abcd",
	}}
	instances := fake.NewClientBuilder().WithScheme(kube.NewScheme()).WithObjects(object).WithStatusSubresource(object).Build()
	serial, err := store.NewSerial(&rest.Config{Host: server.URL}, instances)
	if err != nil {
		t.Fatal(err)
	}
	instance := domain.Instance{Meta: domain.Meta{ProjectID: "demo-project", Name: "vm-1", UID: "0123-abcd"}, Zone: "us-central1-a"}
	runIn := func(pod string) {
		t.Helper()
		object.Status.Pod = pod
		if err := instances.Status().Update(ctx, object); err != nil {
			t.Fatal(err)
		}
	}

	api.logs["virt-launcher-new"], api.logs["virt-launcher-old"] = "booting\n", "an earlier run"
	contents, next, err := serial.Output(ctx, instance, 0)
	if err != nil || contents != "" || next != 0 || api.requests != 0 {
		t.Errorf("stopped instance: %q, %d, %v, %d calls to the cluster", contents, next, err, api.requests)
	}

	runIn("virt-launcher-new")
	contents, next, err = serial.Output(ctx, instance, 0)
	if err != nil || contents != "booting\n" || next != 8 {
		t.Errorf("first read: %q, %d, %v", contents, next, err)
	}
	api.logs["virt-launcher-new"] += "login:"
	contents, next, err = serial.Output(ctx, instance, 8)
	if err != nil || contents != "login:" || next != 14 {
		t.Errorf("read from an offset: %q, %d, %v", contents, next, err)
	}
	contents, next, err = serial.Output(ctx, instance, 100)
	if err != nil || contents != "" || next != 14 {
		t.Errorf("read past the end: %q, %d, %v", contents, next, err)
	}

	api.logs["virt-launcher-new"] = strings.Repeat("x", (1<<20)+500)
	contents, next, err = serial.Output(ctx, instance, 0)
	if err != nil || len(contents) != 1<<20 || next != 1<<20 || api.lastLimit != "1048576" {
		t.Errorf("a read is bounded: %d bytes, next %d, %v, asked for %s bytes", len(contents), next, err, api.lastLimit)
	}
	contents, next, err = serial.Output(ctx, instance, next)
	if err != nil || len(contents) != 500 || next != (1<<20)+500 || api.lastLimit != "2097152" {
		t.Errorf("the rest of a long output: %d bytes, next %d, %v, asked for %s bytes", len(contents), next, err, api.lastLimit)
	}

	// The instance of another incarnation of the name reads nothing of this one.
	other := instance
	other.UID = "another-uid"
	if contents, next, err = serial.Output(ctx, other, 0); err != nil || contents != "" || next != 0 {
		t.Errorf("instance created again under the name: %q, %d, %v", contents, next, err)
	}
	missing := instance
	missing.Name = "vm-none"
	if contents, next, err = serial.Output(ctx, missing, 0); err != nil || contents != "" || next != 0 {
		t.Errorf("instance that is gone: %q, %d, %v", contents, next, err)
	}

	api.logStatus = http.StatusBadRequest
	if contents, next, err = serial.Output(ctx, instance, 0); err != nil || contents != "" || next != 0 {
		t.Errorf("console that has not started: %q, %d, %v", contents, next, err)
	}
	api.logStatus = http.StatusInternalServerError
	_, _, err = serial.Output(ctx, instance, 0)
	wantStatus(t, "cluster failing to return the log", err, apierror.Unavailable)

	if contents, next, err = serial.Output(ctx, domain.Instance{Meta: domain.Meta{ProjectID: "Bad_Project"}}, 0); err != nil || contents != "" || next != 0 {
		t.Errorf("instance of a project that cannot exist: %q, %d, %v", contents, next, err)
	}
}
