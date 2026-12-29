package wiring_test

import (
	"bytes"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rmdomain "github.com/ricofehr/cloud-in-k8s/internal/domain/resourcemanager"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

const (
	chartRelease     = "check"
	workloadRoleName = chartRelease + "-instance-workloads"
	consoleRoleName  = chartRelease + "-instance-console"
	sqlRoleName      = chartRelease + "-sql-workloads"
	controllerUser   = "system:serviceaccount:" + kubetest.PlatformNamespace + ":" + chartRelease + "-controller"
	gatewayUser      = "system:serviceaccount:" + kubetest.PlatformNamespace + ":" + chartRelease + "-gateway"
)

// applyChartRights installs, on the test API server, the access rules and the admission policy
// the chart renders for an installation that serves instances.
func applyChartRights(t *testing.T, env *kubetest.Env) {
	t.Helper()
	applyChartRightsFrom(t, env, "instances-values.yaml")
}

// applyChartRightsFrom is applyChartRights for the installation a CI values file describes.
func applyChartRightsFrom(t *testing.T, env *kubetest.Env, values string) {
	t.Helper()
	chart := filepath.Join("..", "..", "deploy", "chart", "cloud-in-k8s")
	rendered, err := exec.Command("helm", "template", chartRelease, chart, "--namespace", kubetest.PlatformNamespace,
		"--values", filepath.Join(chart, "ci", values), "--show-only", "templates/rbac.yaml").Output()
	if err != nil {
		t.Fatalf("render the chart: %v", err)
	}
	decoder := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(rendered), 4096)
	for {
		object := &unstructured.Unstructured{}
		if err := decoder.Decode(object); errors.Is(err, io.EOF) {
			return
		} else if err != nil {
			t.Fatal(err)
		}
		if object.GetKind() == "" {
			continue
		}
		if err := env.Client.Create(ctx, object); err != nil {
			t.Fatalf("apply %s %s: %v", object.GetKind(), object.GetName(), err)
		}
	}
}

func workloadBinding(namespace, role, account string) *rbacv1.RoleBinding {
	return &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, GenerateName: "probe-"},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: role},
		Subjects:   []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: account, Namespace: kubetest.PlatformNamespace}},
	}
}

// onceGranted makes an attempt until the binding that allows it is in force: the API server
// learns of a binding a moment after it stored it.
func onceGranted(attempt func() error) error {
	deadline := time.Now().Add(30 * time.Second)
	for {
		err := attempt()
		if !apierrors.IsForbidden(err) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// TestControllerRightsStayInProjectNamespaces runs the chart's own access rules: as the
// controller, Secrets and pods can be written in a project namespace once the controller bound
// its role there, and nowhere else, and the right to bind gives it nothing more.
func TestControllerRightsStayInProjectNamespaces(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm is not installed")
	}
	env := kubetest.Start(t)
	applyChartRights(t, env)
	const projectNamespace, otherNamespace = "cloud-rights-project", "rights-other"
	for name, labels := range map[string]map[string]string{projectNamespace: {v1alpha1.ProjectIDLabel: "rights-project"}, otherNamespace: nil} {
		if err := env.Client.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}}); err != nil {
			t.Fatal(err)
		}
	}
	config := rest.CopyConfig(env.Config)
	config.Impersonate = rest.ImpersonationConfig{UserName: controllerUser}
	controller, err := client.New(config, client.Options{Scheme: env.Scheme})
	if err != nil {
		t.Fatal(err)
	}
	secret := func(namespace string) *corev1.Secret {
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, GenerateName: "probe-"}}
	}

	if err := controller.Create(ctx, secret(projectNamespace)); !apierrors.IsForbidden(err) {
		t.Errorf("a Secret in a project namespace before the role is bound there: %v", err)
	}
	// An admission policy takes a moment to be in force: until it is, the binding it must
	// refuse is not attempted, by waiting for it to refuse a binding that is harmless.
	refused := func(binding *rbacv1.RoleBinding) bool { return apierrors.IsInvalid(controller.Create(ctx, binding)) }
	deadline := time.Now().Add(30 * time.Second)
	for !refused(workloadBinding(otherNamespace, workloadRoleName, "nobody")) {
		if time.Now().After(deadline) {
			t.Fatal("the admission policy never refused a binding outside a project namespace")
		}
		time.Sleep(200 * time.Millisecond)
	}
	for name, binding := range map[string]*rbacv1.RoleBinding{
		"its own role outside a project namespace": workloadBinding(otherNamespace, workloadRoleName, chartRelease+"-controller"),
		"its own role in the platform namespace":   workloadBinding(kubetest.PlatformNamespace, workloadRoleName, chartRelease+"-controller"),
		"its own role to another account":          workloadBinding(projectNamespace, workloadRoleName, chartRelease+"-gateway"),
		"another role in a project namespace":      workloadBinding(projectNamespace, chartRelease+"-controller", chartRelease+"-controller"),
		"cluster-admin in a project namespace":     workloadBinding(projectNamespace, "cluster-admin", chartRelease+"-controller"),
	} {
		if err := controller.Create(ctx, binding); !apierrors.IsInvalid(err) && !apierrors.IsForbidden(err) {
			t.Errorf("the controller bound %s: %v", name, err)
		}
	}

	if err := controller.Create(ctx, workloadBinding(projectNamespace, workloadRoleName, chartRelease+"-controller")); err != nil {
		t.Fatalf("the controller cannot bind its role in a project namespace: %v", err)
	}
	created := secret(projectNamespace)
	if err := onceGranted(func() error { return controller.Create(ctx, created) }); err != nil {
		t.Errorf("a Secret in a project namespace once the role is bound there: %v", err)
	}
	if err := controller.Get(ctx, client.ObjectKeyFromObject(created), &corev1.Secret{}); err != nil {
		t.Errorf("reading that Secret by name: %v", err)
	}
	for name, attempt := range map[string]error{
		"create a Secret in another namespace":      controller.Create(ctx, secret(otherNamespace)),
		"create a Secret in the platform namespace": controller.Create(ctx, secret(kubetest.PlatformNamespace)),
		"create a Secret in kube-system":            controller.Create(ctx, secret("kube-system")),
		"read the signing key":                      controller.Get(ctx, client.ObjectKey{Namespace: kubetest.PlatformNamespace, Name: "cloud-in-k8s-signing-key"}, &corev1.Secret{}),
		"list the Secrets of a project namespace":   controller.List(ctx, &corev1.SecretList{}, client.InNamespace(projectNamespace)),
		"patch a pod outside a project namespace": controller.Patch(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "none"}},
			client.RawPatch("application/merge-patch+json", []byte(`{"metadata":{"annotations":{"a":"b"}}}`))),
		"create a pod in a project namespace": controller.Create(ctx, &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Namespace: projectNamespace, Name: "intruder"},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "example.test/c"}}},
		}),
	} {
		if !apierrors.IsForbidden(attempt) {
			t.Errorf("the controller could %s: %v", name, attempt)
		}
	}
	// In a project namespace, a pod that does not exist is looked for, which the right to patch allows.
	err = controller.Patch(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: projectNamespace, Name: "none"}},
		client.RawPatch("application/merge-patch+json", []byte(`{"metadata":{"annotations":{"a":"b"}}}`)))
	if !apierrors.IsNotFound(err) {
		t.Errorf("patching a pod of a project namespace: %v", err)
	}

	// The gateway reads the log of pods, where the serial port of instances is, in project
	// namespaces only and once the controller bound that right there.
	gatewayConfig := rest.CopyConfig(env.Config)
	gatewayConfig.Impersonate = rest.ImpersonationConfig{UserName: gatewayUser}
	gateway, err := kubernetes.NewForConfig(gatewayConfig)
	if err != nil {
		t.Fatal(err)
	}
	readLog := func(namespace string) error {
		_, err := gateway.CoreV1().Pods(namespace).GetLogs("none", &corev1.PodLogOptions{}).DoRaw(ctx)
		return err
	}
	if err := readLog(projectNamespace); !apierrors.IsForbidden(err) {
		t.Errorf("the gateway reading a pod log of a project namespace before the right is bound there: %v", err)
	}
	if err := controller.Create(ctx, workloadBinding(projectNamespace, consoleRoleName, chartRelease+"-gateway")); err != nil {
		t.Fatalf("the controller cannot bind the gateway's role in a project namespace: %v", err)
	}
	if err := onceGranted(func() error { return readLog(projectNamespace) }); !apierrors.IsNotFound(err) {
		t.Errorf("the gateway reading the log of a pod of a project namespace: %v", err)
	}
	_, listErr := gateway.CoreV1().Pods(projectNamespace).List(ctx, metav1.ListOptions{})
	_, secretErr := gateway.CoreV1().Secrets(projectNamespace).Get(ctx, created.Name, metav1.GetOptions{})
	for name, attempt := range map[string]error{
		"read a pod log outside a project namespace": readLog("kube-system"),
		"read a pod log of the platform namespace":   readLog(kubetest.PlatformNamespace),
		"list the pods of a project namespace":       listErr,
		"read a Secret of a project namespace":       secretErr,
	} {
		if !apierrors.IsForbidden(attempt) {
			t.Errorf("the gateway could %s: %v", name, attempt)
		}
	}
}

// TestControllerSQLRightsStayInProjectNamespaces runs the chart's own access rules of an
// installation that serves Cloud SQL only: as the controller, the objects of a database cluster
// can be written in a project namespace once it bound its role there, and nowhere else, and the
// platform's own kinds are the only ones it may watch across the cluster.
func TestControllerSQLRightsStayInProjectNamespaces(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm is not installed")
	}
	env := kubetest.Start(t, kubetest.WithSQLBackend())
	applyChartRightsFrom(t, env, "sql-values.yaml")
	const projectNamespace, otherNamespace = "cloud-sql-rights", "sql-rights-other"
	for name, labels := range map[string]map[string]string{projectNamespace: {v1alpha1.ProjectIDLabel: "sql-rights"}, otherNamespace: nil} {
		if err := env.Client.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}}); err != nil {
			t.Fatal(err)
		}
	}
	config := rest.CopyConfig(env.Config)
	config.Impersonate = rest.ImpersonationConfig{UserName: controllerUser}
	controller, err := client.New(config, client.Options{Scheme: env.Scheme})
	if err != nil {
		t.Fatal(err)
	}
	writes := func(namespace string) map[string]client.Object {
		meta := func() metav1.ObjectMeta { return metav1.ObjectMeta{Namespace: namespace, GenerateName: "probe-"} }
		return map[string]client.Object{
			"a Secret":        &corev1.Secret{ObjectMeta: meta()},
			"a Cluster":       &cnpg.Cluster{ObjectMeta: meta(), Spec: cnpg.ClusterSpec{Instances: 1}},
			"a Database":      &cnpg.Database{ObjectMeta: meta(), Spec: cnpg.DatabaseSpec{ClusterRef: cnpg.LocalObjectReference{Name: "c"}, Name: "d", Owner: "o"}},
			"a NetworkPolicy": &networkingv1.NetworkPolicy{ObjectMeta: meta()},
			"a Deployment": &appsv1.Deployment{ObjectMeta: meta(), Spec: appsv1.DeploymentSpec{
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"a": "b"}},
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"a": "b"}},
					Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "example.test/c"}}},
				},
			}},
		}
	}

	for name, object := range writes(projectNamespace) {
		if err := controller.Create(ctx, object); !apierrors.IsForbidden(err) {
			t.Errorf("%s in a project namespace before the role is bound there: %v", name, err)
		}
	}
	refused := func(binding *rbacv1.RoleBinding) bool { return apierrors.IsInvalid(controller.Create(ctx, binding)) }
	deadline := time.Now().Add(30 * time.Second)
	for !refused(workloadBinding(otherNamespace, sqlRoleName, "nobody")) {
		if time.Now().After(deadline) {
			t.Fatal("the admission policy never refused a binding outside a project namespace")
		}
		time.Sleep(200 * time.Millisecond)
	}
	for name, binding := range map[string]*rbacv1.RoleBinding{
		"its own role outside a project namespace": workloadBinding(otherNamespace, sqlRoleName, chartRelease+"-controller"),
		"its own role to another account":          workloadBinding(projectNamespace, sqlRoleName, chartRelease+"-gateway"),
		"the role of instances":                    workloadBinding(projectNamespace, workloadRoleName, chartRelease+"-controller"),
		"the console role":                         workloadBinding(projectNamespace, consoleRoleName, chartRelease+"-gateway"),
		"cluster-admin in a project namespace":     workloadBinding(projectNamespace, "cluster-admin", chartRelease+"-controller"),
	} {
		// The roles of instances do not exist on this installation: the refusal is then that of
		// the API server, which finds no role to bind.
		if err := controller.Create(ctx, binding); err == nil {
			t.Errorf("the controller bound %s", name)
		}
	}

	if err := controller.Create(ctx, workloadBinding(projectNamespace, sqlRoleName, chartRelease+"-controller")); err != nil {
		t.Fatalf("the controller cannot bind its role in a project namespace: %v", err)
	}
	for name, object := range writes(projectNamespace) {
		if err := onceGranted(func() error { return controller.Create(ctx, object) }); err != nil {
			t.Errorf("%s in a project namespace once the role is bound there: %v", name, err)
		}
	}
	if err := controller.List(ctx, &corev1.PodList{}, client.InNamespace(projectNamespace)); err != nil {
		t.Errorf("listing the pods of a project namespace: %v", err)
	}
	if err := controller.List(ctx, &cnpg.ClusterList{}, client.InNamespace(projectNamespace)); err != nil {
		t.Errorf("listing the clusters of a project namespace: %v", err)
	}
	for _, namespace := range []string{otherNamespace, kubetest.PlatformNamespace, "kube-system"} {
		for name, object := range writes(namespace) {
			if err := controller.Create(ctx, object); !apierrors.IsForbidden(err) {
				t.Errorf("the controller could create %s in %s: %v", name, namespace, err)
			}
		}
	}
	for name, attempt := range map[string]error{
		"list the clusters of the whole cluster": controller.List(ctx, &cnpg.ClusterList{}),
		"list every Secret":                      controller.List(ctx, &corev1.SecretList{}),
		"list the Secrets of another namespace":  controller.List(ctx, &corev1.SecretList{}, client.InNamespace(otherNamespace)),
		"read the signing key":                   controller.Get(ctx, client.ObjectKey{Namespace: kubetest.PlatformNamespace, Name: "cloud-in-k8s-signing-key"}, &corev1.Secret{}),
	} {
		if !apierrors.IsForbidden(attempt) {
			t.Errorf("the controller could %s: %v", name, attempt)
		}
	}
	for name, list := range map[string]client.ObjectList{
		"instances": &v1alpha1.SQLInstanceList{}, "databases": &v1alpha1.SQLDatabaseList{}, "users": &v1alpha1.SQLUserList{},
	} {
		if err := controller.List(ctx, list); err != nil {
			t.Errorf("listing the SQL %s of the whole cluster, which the controller watches: %v", name, err)
		}
	}
}

// TestGatewayRightsCoverTheHierarchy runs the folder store, the folder policies, the organization
// policy and the hierarchy lock as the gateway, under the chart's own access rules.
func TestGatewayRightsCoverTheHierarchy(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm is not installed")
	}
	env := kubetest.Start(t)
	applyChartRights(t, env)
	config := rest.CopyConfig(env.Config)
	config.Impersonate = rest.ImpersonationConfig{UserName: gatewayUser}
	gateway, err := client.New(config, client.Options{Scheme: env.Scheme})
	if err != nil {
		t.Fatal(err)
	}
	policies := &store.Policies{Client: gateway, PlatformNamespace: kubetest.PlatformNamespace}
	folders := &store.Folders{Client: gateway, Policies: policies}
	lock := &store.HierarchyLock{Client: gateway, Namespace: kubetest.PlatformNamespace, Holder: "gateway",
		Duration: store.DefaultLeaseDuration, Wait: store.DefaultLockWait, Now: time.Now}

	var folder rmdomain.Folder
	if err := onceGranted(func() (err error) {
		folder, err = folders.Create(ctx, rmdomain.Folder{DisplayName: "Team", Parent: rmdomain.OrganizationRef("0")})
		return err
	}); err != nil {
		t.Fatalf("the gateway cannot create a folder: %v", err)
	}
	if _, err := folders.List(ctx); err != nil {
		t.Errorf("the gateway cannot list folders: %v", err)
	}
	folder.DisplayName = "Renamed"
	if _, err := folders.Update(ctx, folder); err != nil {
		t.Errorf("the gateway cannot rename a folder: %v", err)
	}
	policy, err := policies.GetFolder(ctx, folder.ID)
	if err != nil {
		t.Fatalf("the gateway cannot read a folder policy: %v", err)
	}
	if _, err := policies.SetFolder(ctx, folder.ID, policy); err != nil {
		t.Errorf("the gateway cannot write a folder policy: %v", err)
	}
	if _, err := policies.ListFolders(ctx); err != nil {
		t.Errorf("the gateway cannot list the folder policies: %v", err)
	}
	if _, err := policies.GetDeclared(ctx); err != nil {
		t.Errorf("the gateway cannot read the organization policy: %v", err)
	}

	release, err := lock.Lock(ctx)
	if err != nil {
		t.Fatalf("the gateway cannot take the hierarchy lock: %v", err)
	}
	release()
	lease := &coordinationv1.Lease{}
	if err := env.Client.Get(ctx, client.ObjectKey{Namespace: kubetest.PlatformNamespace, Name: "hierarchy"}, lease); !apierrors.IsNotFound(err) {
		t.Errorf("the gateway left the hierarchy lock behind: %v", err)
	}

	if err := folders.Delete(ctx, folder.ID); err != nil {
		t.Errorf("the gateway cannot delete a folder: %v", err)
	}
	if err := env.Client.Get(ctx, client.ObjectKey{Namespace: kubetest.PlatformNamespace, Name: v1alpha1.FolderPolicyPrefix + folder.ID},
		&v1alpha1.IAMPolicy{}); !apierrors.IsNotFound(err) {
		t.Errorf("the gateway left the policy of a deleted folder behind: %v", err)
	}
}
