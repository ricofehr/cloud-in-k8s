package store

import (
	"context"
	"crypto/rand"
	"log/slog"
	"math/big"
	"strconv"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

const (
	// Folder ids are drawn among the 12-digit numbers, as Google's are.
	lowestFolderID = 100_000_000_000
	folderIDSpan   = 900_000_000_000
	// folderIDDraws bounds the draws of a free id; a collision is already unlikely once.
	folderIDDraws = 5
)

// Folders stores folders as cluster-scoped Folder resources, each with its IAM policy in the
// platform namespace.
type Folders struct {
	Client   client.Client
	Policies *Policies
}

// Create stores a new folder under a random id, drawn again while it is taken, then its empty
// policy, which the folder owns.
func (s *Folders) Create(ctx context.Context, folder domain.Folder) (domain.Folder, error) {
	for range folderIDDraws {
		id, err := rand.Int(rand.Reader, big.NewInt(folderIDSpan))
		if err != nil {
			return domain.Folder{}, err
		}
		object := &v1alpha1.Folder{
			ObjectMeta: metav1.ObjectMeta{Name: strconv.FormatInt(lowestFolderID+id.Int64(), 10)},
			Spec:       v1alpha1.FolderSpec{DisplayName: folder.DisplayName, Parent: folder.Parent.String()},
		}
		err = s.Client.Create(ctx, object)
		if apierrors.IsAlreadyExists(err) {
			continue
		}
		if err != nil {
			return domain.Folder{}, mapError(err, "the folder")
		}
		if err := s.Client.Create(ctx, s.Policies.folderPolicy(object)); err != nil {
			s.removeUnmanageable(ctx, object)
			return domain.Folder{}, mapError(err, "the policy of "+folderLabel(object.Name))
		}
		return toFolder(object), nil
	}
	return domain.Folder{}, apierror.New(apierror.Unavailable, "no free folder id was found, retry")
}

// removeUnmanageable deletes a folder whose policy could not be created, which no IAM method
// could manage, even when the request that created it was cancelled.
func (s *Folders) removeUnmanageable(ctx context.Context, object *v1alpha1.Folder) {
	if err := s.Client.Delete(context.WithoutCancel(ctx), object); err != nil && !apierrors.IsNotFound(err) {
		slog.WarnContext(ctx, "a folder without a policy was left behind", "folder", object.Name, "error", err.Error())
	}
}

func (s *Folders) Get(ctx context.Context, folderID string) (domain.Folder, error) {
	object, err := s.get(ctx, folderID)
	if err != nil {
		return domain.Folder{}, err
	}
	return toFolder(object), nil
}

func (s *Folders) List(ctx context.Context) ([]domain.Folder, error) {
	list := &v1alpha1.FolderList{}
	if err := s.Client.List(ctx, list); err != nil {
		return nil, mapError(err, "folders")
	}
	folders := make([]domain.Folder, 0, len(list.Items))
	for i := range list.Items {
		folders = append(folders, toFolder(&list.Items[i]))
	}
	return folders, nil
}

// Update writes the display name and the parent of a folder. A non-empty etag must be the
// folder's current one; the write itself is refused when the folder changed since it was read.
func (s *Folders) Update(ctx context.Context, folder domain.Folder) (domain.Folder, error) {
	object, err := s.get(ctx, folder.ID)
	if err != nil {
		return domain.Folder{}, err
	}
	if folder.Etag != "" && folder.Etag != resourceEtag(object) {
		return domain.Folder{}, apierror.New(apierror.Aborted, "%s changed since it was read, read it again and retry", folderLabel(folder.ID))
	}
	object.Spec = v1alpha1.FolderSpec{DisplayName: folder.DisplayName, Parent: folder.Parent.String()}
	if err := s.Client.Update(ctx, object); err != nil {
		return domain.Folder{}, mapError(err, folderLabel(folder.ID))
	}
	return toFolder(object), nil
}

// Delete deletes a folder, then its policy. Should the second step not happen, the cluster
// deletes the policy with the folder that owns it.
func (s *Folders) Delete(ctx context.Context, folderID string) error {
	object, err := s.get(ctx, folderID)
	if err != nil {
		return err
	}
	if err := s.Client.Delete(ctx, object, client.Preconditions{UID: &object.UID}); err != nil {
		return mapError(err, folderLabel(folderID))
	}
	policy := s.Policies.folderPolicy(object)
	if err := s.Client.Delete(ctx, policy); err != nil && !apierrors.IsNotFound(err) {
		return mapError(err, "the policy of "+folderLabel(folderID))
	}
	return nil
}

func (s *Folders) get(ctx context.Context, folderID string) (*v1alpha1.Folder, error) {
	if !domain.ValidNumericID(folderID) {
		return nil, notFound(folderLabel(folderID))
	}
	object := &v1alpha1.Folder{}
	if err := s.Client.Get(ctx, client.ObjectKey{Name: folderID}, object); err != nil {
		return nil, mapError(err, folderLabel(folderID))
	}
	return object, nil
}

func toFolder(object *v1alpha1.Folder) domain.Folder {
	parent, _ := domain.ParseParent(object.Spec.Parent)
	return domain.Folder{
		ID: object.Name, DisplayName: object.Spec.DisplayName, Parent: parent, State: domain.FolderActive,
		CreateTime: object.CreationTimestamp.Time, Etag: resourceEtag(object),
	}
}
