// Package cdi mirrors the DataVolume kind of the Containerized Data Importer, which the
// platform creates for every catalogue image and every disk, with only the fields it uses. The
// CRD itself belongs to CDI.
// +kubebuilder:object:generate=true
package cdi

import (
	"crypto/sha256"
	"encoding/hex"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	// GroupVersion identifies the DataVolume API.
	GroupVersion = schema.GroupVersion{Group: "cdi.kubevirt.io", Version: "v1beta1"}

	schemeBuilder = runtime.NewSchemeBuilder(addKnownTypes)

	// AddToScheme registers the mirrored kind in a scheme.
	AddToScheme = schemeBuilder.AddToScheme
)

func addKnownTypes(scheme *runtime.Scheme) error {
	scheme.AddKnownTypes(GroupVersion, &DataVolume{}, &DataVolumeList{})
	metav1.AddToGroupVersion(scheme, GroupVersion)
	return nil
}

const (
	// ImmediateBindingAnnotation asks CDI to populate a volume at once, even on a storage class
	// that would wait for the first pod using it.
	ImmediateBindingAnnotation = "cdi.kubevirt.io/storage.bind.immediate.requested"

	// PhaseSucceeded is the phase of a DataVolume whose content is in place, and PhaseFailed
	// the one of a DataVolume CDI gave up on.
	PhaseSucceeded = "Succeeded"
	PhaseFailed    = "Failed"

	// ConditionRunning reports on the pod populating the volume: while it keeps failing, the
	// condition is false and its message says why.
	ConditionRunning = "Running"
)

// SourceHTTP downloads the content from a URL and checks it against a checksum.
type SourceHTTP struct {
	URL string `json:"url"`
	// Checksum is written "<algorithm>:<hex>".
	// +optional
	Checksum string `json:"checksum,omitempty"`
}

// SourcePVC copies the content of an existing claim.
type SourcePVC struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// SourceBlank creates an empty disk.
type SourceBlank struct{}

// Source says where the content of a DataVolume comes from; exactly one field is set.
type Source struct {
	// +optional
	HTTP *SourceHTTP `json:"http,omitempty"`
	// +optional
	PVC *SourcePVC `json:"pvc,omitempty"`
	// +optional
	Blank *SourceBlank `json:"blank,omitempty"`
}

// Storage is the volume a DataVolume asks for; CDI fills in the access and volume modes that
// suit the storage class.
type Storage struct {
	// +optional
	StorageClassName *string `json:"storageClassName,omitempty"`
	// +optional
	Resources corev1.VolumeResourceRequirements `json:"resources,omitempty"`
}

// DataVolumeSpec is the desired state of a DataVolume.
type DataVolumeSpec struct {
	// +optional
	Source *Source `json:"source,omitempty"`
	// +optional
	Storage *Storage `json:"storage,omitempty"`
}

// Condition is one condition of a DataVolume.
type Condition struct {
	Type   string                 `json:"type"`
	Status corev1.ConditionStatus `json:"status"`
	// +optional
	Reason string `json:"reason,omitempty"`
	// +optional
	Message string `json:"message,omitempty"`
}

// DataVolumeStatus is the observed state of a DataVolume.
type DataVolumeStatus struct {
	// +optional
	Phase string `json:"phase,omitempty"`
	// ClaimName names the claim that holds the content.
	// +optional
	ClaimName string `json:"claimName,omitempty"`
	// RestartCount counts the restarts of the pod populating the volume.
	// +optional
	RestartCount int32 `json:"restartCount,omitempty"`
	// +optional
	Conditions []Condition `json:"conditions,omitempty"`
}

// DataVolume is a volume and the way to fill it.
// +kubebuilder:object:root=true
type DataVolume struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   DataVolumeSpec   `json:"spec,omitempty"`
	Status DataVolumeStatus `json:"status,omitempty"`
}

// DataVolumeList is a list of DataVolumes.
// +kubebuilder:object:root=true
type DataVolumeList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []DataVolume `json:"items"`
}

// failingRestarts is how many times the pod populating a volume must have failed before the
// volume is reported as failed rather than as still being worked on.
const failingRestarts = 3

// Failure returns why a DataVolume cannot be populated, and whether it has failed: CDI gave
// up on it, or the pod populating it keeps failing. A volume that ended up populated has not
// failed, however many attempts it took: CDI keeps the count of restarts after a success.
func (d *DataVolume) Failure() (string, bool) {
	if d.Status.Phase == PhaseSucceeded {
		return "", false
	}
	message := "the volume could not be populated"
	for _, condition := range d.Status.Conditions {
		if condition.Type == ConditionRunning && condition.Status == corev1.ConditionFalse && condition.Message != "" {
			message = condition.Message
		}
	}
	return message, d.Status.Phase == PhaseFailed || d.Status.RestartCount >= failingRestarts
}

const (
	// PlatformImageLabel marks the DataVolumes the platform made for the images of its
	// catalogue, and the two annotations name the image.
	PlatformImageLabel     = "cloudk8s.dev/platform-image"
	ImageProjectAnnotation = "cloudk8s.dev/image-project"
	ImageNameAnnotation    = "cloudk8s.dev/image-name"

	imageVolumePrefix = "cloud-image-"
	imageVolumeDigits = 12
)

// ImageVolumeName names the DataVolume, and so the claim, holding a catalogue image. It
// follows the content: another checksum under the same image name is another volume.
func ImageVolumeName(project, name, checksum string) string {
	digest := sha256.Sum256([]byte(project + "/" + name + "/" + checksum))
	return imageVolumePrefix + hex.EncodeToString(digest[:])[:imageVolumeDigits]
}
