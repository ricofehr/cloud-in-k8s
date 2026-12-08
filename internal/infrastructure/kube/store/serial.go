package store

import (
	"context"
	"errors"
	"io"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/kubevirt"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

// maxSerialBytes bounds what one read of a serial console returns.
const maxSerialBytes = 1 << 20

// Serial reads the serial console of instances from the pods that run them: KubeVirt copies
// what a guest writes to its first serial port to the log of a container of its pod. Which pod
// that is, the controller publishes on the instance: the gateway looks for no pod, and reads
// the log of that one only.
type Serial struct {
	Client client.Client
	Pods   typedcorev1.PodsGetter
}

// NewSerial returns a reader of serial consoles on a cluster.
func NewSerial(config *rest.Config, kubeClient client.Client) (*Serial, error) {
	clientset, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, err
	}
	return &Serial{Client: kubeClient, Pods: clientset.CoreV1()}, nil
}

// Output returns at most maxSerialBytes of what the guest of an instance wrote to its serial
// port since it booted, from the byte offset start, and the offset to read on from. An
// instance without a running machine has no output.
func (s *Serial) Output(ctx context.Context, instance domain.Instance, start int64) (string, int64, error) {
	label := "the serial port of instance " + instance.Name
	if !validNames(instance.ProjectID) {
		return "", 0, nil
	}
	namespace := v1alpha1.ProjectNamespace(instance.ProjectID)
	object := &v1alpha1.ComputeInstance{}
	key := client.ObjectKey{Namespace: namespace, Name: domain.ObjectKey(instance.Zone, instance.Name)}
	if err := s.Client.Get(ctx, key, object); err != nil {
		if apierrors.IsNotFound(err) {
			return "", 0, nil
		}
		return "", 0, mapError(err, label)
	}
	if string(object.UID) != instance.UID || object.Status.Pod == "" {
		return "", 0, nil
	}
	// The log cannot be read from an offset: what precedes it is read and dropped, and the
	// cluster is asked for no more than what is returned.
	limit := start + maxSerialBytes
	options := &corev1.PodLogOptions{Container: kubevirt.ConsoleLogContainer, LimitBytes: &limit}
	stream, err := s.Pods.Pods(namespace).GetLogs(object.Status.Pod, options).Stream(ctx)
	if apierrors.IsNotFound(err) || apierrors.IsBadRequest(err) {
		// The pod went away, or its console container has not started: nothing was written yet.
		return "", 0, nil
	}
	if err != nil {
		return "", 0, mapError(err, label)
	}
	defer func() { _ = stream.Close() }()
	skipped, err := io.CopyN(io.Discard, stream, start)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", 0, mapError(err, label)
	}
	contents, err := io.ReadAll(io.LimitReader(stream, maxSerialBytes))
	if err != nil {
		return "", 0, mapError(err, label)
	}
	return string(contents), skipped + int64(len(contents)), nil
}
