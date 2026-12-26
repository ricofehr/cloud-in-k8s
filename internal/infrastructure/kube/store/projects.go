package store

import (
	"context"
	"fmt"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

// Projects stores projects as cluster-scoped Project resources.
type Projects struct {
	Client client.Client
}

func projectLabel(projectID string) string { return fmt.Sprintf("project %q", projectID) }

func (s *Projects) Create(ctx context.Context, project domain.Project) (domain.Project, error) {
	object := &v1alpha1.Project{
		ObjectMeta: metav1.ObjectMeta{Name: project.ID},
		Spec: v1alpha1.ProjectSpec{
			DisplayName: project.DisplayName, Labels: project.Labels,
			Creator: project.Creator, CreatorUniqueID: project.CreatorUniqueID,
			Parent: project.Parent.String(),
		},
	}
	if err := s.Client.Create(ctx, object); err != nil {
		return domain.Project{}, mapError(err, projectLabel(project.ID))
	}
	return toProject(object), nil
}

func (s *Projects) Get(ctx context.Context, projectID string) (domain.Project, error) {
	if !validNames(projectID) {
		return domain.Project{}, notFound(projectLabel(projectID))
	}
	object := &v1alpha1.Project{}
	if err := s.Client.Get(ctx, client.ObjectKey{Name: projectID}, object); err != nil {
		return domain.Project{}, mapError(err, projectLabel(projectID))
	}
	return toProject(object), nil
}

func (s *Projects) List(ctx context.Context) ([]domain.Project, error) {
	list := &v1alpha1.ProjectList{}
	if err := s.Client.List(ctx, list); err != nil {
		return nil, mapError(err, "projects")
	}
	projects := make([]domain.Project, 0, len(list.Items))
	for i := range list.Items {
		projects = append(projects, toProject(&list.Items[i]))
	}
	return projects, nil
}

// ByNumber returns the project holding a number, deleted projects included while they exist.
func (s *Projects) ByNumber(ctx context.Context, number int64) (domain.Project, error) {
	projects, err := s.List(ctx)
	if err != nil {
		return domain.Project{}, err
	}
	for _, project := range projects {
		if project.Number == number {
			return project, nil
		}
	}
	return domain.Project{}, notFound(fmt.Sprintf("project number %d", number))
}

func (s *Projects) Update(ctx context.Context, project domain.Project) (domain.Project, error) {
	if !validNames(project.ID) {
		return domain.Project{}, notFound(projectLabel(project.ID))
	}
	object := &v1alpha1.Project{}
	if err := s.Client.Get(ctx, client.ObjectKey{Name: project.ID}, object); err != nil {
		return domain.Project{}, mapError(err, projectLabel(project.ID))
	}
	object.Spec.DisplayName = project.DisplayName
	object.Spec.Labels = project.Labels
	object.Spec.Parent = project.Parent.String()
	if err := s.Client.Update(ctx, object); err != nil {
		return domain.Project{}, mapError(err, projectLabel(project.ID))
	}
	return toProject(object), nil
}

func (s *Projects) Delete(ctx context.Context, projectID string) error {
	if !validNames(projectID) {
		return notFound(projectLabel(projectID))
	}
	object := &v1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: projectID}}
	return mapError(s.Client.Delete(ctx, object), projectLabel(projectID))
}

func toProject(object *v1alpha1.Project) domain.Project {
	state := domain.StateUnspecified
	switch {
	case !object.DeletionTimestamp.IsZero():
		state = domain.StateDeleteRequested
	case apimeta.IsStatusConditionTrue(object.Status.Conditions, v1alpha1.ConditionReady):
		state = domain.StateActive
	}
	failure := ""
	if ready := apimeta.FindStatusCondition(object.Status.Conditions, v1alpha1.ConditionReady); ready != nil &&
		ready.Reason == v1alpha1.ReasonNamespaceConflict {
		failure = ready.Message
	}
	// A project stored without a parent, as every project was before folders existed, sits
	// directly under the organization: its parent stays the zero value.
	parent, _ := domain.ParseParent(object.Spec.Parent)
	return domain.Project{
		Parent:          parent,
		Failure:         failure,
		CreatorUniqueID: object.Spec.CreatorUniqueID,
		ID:              object.Name,
		Number:          object.Status.ProjectNumber,
		DisplayName:     object.Spec.DisplayName,
		Labels:          object.Spec.Labels,
		State:           state,
		CreateTime:      object.CreationTimestamp.Time,
		Creator:         object.Spec.Creator,
		UID:             string(object.UID),
	}
}
