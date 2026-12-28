package kubetest

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"slices"
	"strconv"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
)

const (
	// defaultedParameter is a parameter CloudNativePG's admission always sets.
	defaultedParameter = "archive_mode"
	// CNPGAuthority is the common name of the certificate authority the simulated CloudNativePG
	// gives every cluster.
	CNPGAuthority = "simulated-cnpg-ca"
	// CNPGAuthorityLifetime is how long that certificate is valid.
	CNPGAuthorityLifetime = 10 * 365 * 24 * time.Hour

	// sqlProxyLabel marks the Deployment of the front proxy of an instance, and holds the name
	// of its database cluster.
	sqlProxyLabel = "cloudk8s.dev/sql-proxy"
)

// PauseCNPG stops the simulated CloudNativePG from acting, or lets it act again: the clusters,
// databases and roles then stay as they were last reported.
func (e *Env) PauseCNPG(paused bool) { e.cnpgPaused.Store(paused) }

// PauseProxies stops the simulated front proxies of SQL instances from becoming available, or
// lets them: a proxy that is not ready is one the instance has to wait for.
func (e *Env) PauseProxies(paused bool) { e.proxiesPaused.Store(paused) }

// PauseBackups leaves the backups CloudNativePG is asked for waiting, or lets it run them.
func (e *Env) PauseBackups(paused bool) { e.backupsPaused.Store(paused) }

// FailBackups makes the backups CloudNativePG runs end in failure, or lets them succeed.
func (e *Env) FailBackups(fail bool) { e.backupsFail.Store(fail) }

// StartCNPGSimulator plays the part of CloudNativePG, which the test API server lacks: it
// reports every Cluster healthy once its servers exist, or hibernated when it is told to, with
// the certificate authority Secret, the servers' pods carrying the restart they were started
// under, the managed roles as applied (with the version of their password Secret) and every
// Database as applied. It runs no database. It needs WithSQLBackend.
func (e *Env) StartCNPGSimulator(t testing.TB) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(simulatorInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !e.simulatorPaused.Load() && !e.cnpgPaused.Load() {
					e.simulateCNPG(ctx)
				}
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
}

// simulateCNPG makes one pass over the clusters and the databases. Errors are left for the next
// pass: they come from racing with the reconcilers, or from the test ending.
func (e *Env) simulateCNPG(ctx context.Context) {
	clusters := &cnpg.ClusterList{}
	_ = e.Client.List(ctx, clusters)
	for i := range clusters.Items {
		if cluster := &clusters.Items[i]; cluster.DeletionTimestamp.IsZero() {
			e.simulateCluster(ctx, cluster)
		}
	}
	e.simulateProxies(ctx)
	e.collectClusterOrphans(ctx)
	e.simulateBackups(ctx)
	databases := &cnpg.DatabaseList{}
	_ = e.Client.List(ctx, databases)
	for i := range databases.Items {
		if database := &databases.Items[i]; database.DeletionTimestamp.IsZero() {
			applied := true
			status := cnpg.DatabaseStatus{ObservedGeneration: database.Generation, Applied: &applied}
			if !equality.Semantic.DeepEqual(database.Status, status) {
				database.Status = status
				_ = e.Client.Status().Update(ctx, database)
			}
		}
	}
}

// simulateProxies plays the part of the Deployment controller and the kubelet for the front
// proxies of instances: a proxy is available while the cluster it forwards to has a server
// ready, as its readiness probe reports. It runs no pod.
func (e *Env) simulateProxies(ctx context.Context) {
	deployments := &appsv1.DeploymentList{}
	_ = e.Client.List(ctx, deployments, client.HasLabels{sqlProxyLabel})
	for i := range deployments.Items {
		deployment := &deployments.Items[i]
		if !deployment.DeletionTimestamp.IsZero() {
			continue
		}
		replicas := int32(1)
		if deployment.Spec.Replicas != nil {
			replicas = *deployment.Spec.Replicas
		}
		cluster := &cnpg.Cluster{}
		key := client.ObjectKey{Namespace: deployment.Namespace, Name: deployment.Labels[sqlProxyLabel]}
		available := int32(0)
		if !e.proxiesPaused.Load() && e.Client.Get(ctx, key, cluster) == nil && cluster.Status.ReadyInstances > 0 {
			available = replicas
		}
		status := appsv1.DeploymentStatus{
			ObservedGeneration: deployment.Generation, Replicas: replicas, UpdatedReplicas: replicas,
			ReadyReplicas: available, AvailableReplicas: available,
		}
		if !equality.Semantic.DeepEqual(deployment.Status, status) {
			deployment.Status = status
			_ = e.Client.Status().Update(ctx, deployment)
		}
	}
}

func (e *Env) simulateCluster(ctx context.Context, cluster *cnpg.Cluster) {
	if e.defaultParameters(ctx, cluster) {
		return
	}
	hibernated := cluster.Annotations[cnpg.HibernationAnnotation] == cnpg.HibernationOn
	authority := cnpg.ServerCASecret(cluster.Name)
	if !e.ensureAuthority(ctx, cluster, authority) {
		return
	}
	ready := cluster.Spec.Instances
	if hibernated {
		ready = 0
	}
	e.simulatePods(ctx, cluster, ready)
	e.simulateDataVolumes(ctx, cluster)
	status := cnpg.ClusterStatus{
		Instances: cluster.Spec.Instances, ReadyInstances: ready, Phase: cnpg.PhaseHealthy,
		CurrentPrimary: cluster.Name + "-1", TargetPrimary: cluster.Name + "-1", WriteService: cnpg.ReadWriteService(cluster.Name),
		Certificates:       cnpg.CertificatesStatus{ServerCASecret: authority},
		ManagedRolesStatus: e.rolesStatus(ctx, cluster),
	}
	if hibernated {
		apimeta.SetStatusCondition(&status.Conditions, metav1.Condition{
			Type: cnpg.HibernationCondition, Status: metav1.ConditionTrue, Reason: "Hibernated",
		})
	}
	if !equality.Semantic.DeepEqual(cluster.Status.ManagedRolesStatus, status.ManagedRolesStatus) ||
		!sameClusterStatus(cluster.Status, status) {
		cluster.Status = status
		_ = e.Client.Status().Update(ctx, cluster)
	}
}

func sameClusterStatus(a, b cnpg.ClusterStatus) bool {
	return a.Instances == b.Instances && a.ReadyInstances == b.ReadyInstances && a.Phase == b.Phase &&
		a.Certificates.ServerCASecret == b.Certificates.ServerCASecret &&
		apimeta.IsStatusConditionTrue(a.Conditions, cnpg.HibernationCondition) == apimeta.IsStatusConditionTrue(b.Conditions, cnpg.HibernationCondition)
}

// rolesStatus reports the managed roles of a cluster as applied, with the version of the
// password Secret each was applied with; a role whose Secret does not exist yet is pending.
func (e *Env) rolesStatus(ctx context.Context, cluster *cnpg.Cluster) cnpg.ManagedRolesStatus {
	status := cnpg.ManagedRolesStatus{ByStatus: map[string][]string{}, PasswordStatus: map[string]cnpg.PasswordState{}}
	if cluster.Spec.Managed == nil {
		return status
	}
	for _, role := range cluster.Spec.Managed.Roles {
		outcome := cnpg.RoleReconciled
		if role.PasswordSecret != nil {
			secret := &corev1.Secret{}
			key := client.ObjectKey{Namespace: cluster.Namespace, Name: role.PasswordSecret.Name}
			if err := e.Client.Get(ctx, key, secret); err != nil {
				outcome = "pending-reconciliation"
			} else {
				status.PasswordStatus[role.Name] = cnpg.PasswordState{ResourceVersion: secret.ResourceVersion}
			}
		}
		status.ByStatus[outcome] = append(status.ByStatus[outcome], role.Name)
	}
	return status
}

// ensureAuthority gives a cluster the Secret holding its certificate authority, and reports
// whether it exists.
func (e *Env) ensureAuthority(ctx context.Context, cluster *cnpg.Cluster, name string) bool {
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: cluster.Namespace, Name: name}}
	err := e.Client.Get(ctx, client.ObjectKeyFromObject(secret), secret)
	if err == nil {
		return true
	}
	if !apierrors.IsNotFound(err) {
		return false
	}
	pemBytes, err := selfSignedAuthority()
	if err != nil {
		return false
	}
	secret.Data = map[string][]byte{"ca.crt": pemBytes}
	if controllerutil.SetControllerReference(cluster, secret, e.Scheme) != nil {
		return false
	}
	return e.Client.Create(ctx, secret) == nil
}

func selfSignedAuthority() ([]byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(now.UnixNano()), Subject: pkix.Name{CommonName: CNPGAuthority},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(CNPGAuthorityLifetime),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), nil
}

// simulatePods keeps one pod per ready server of a cluster, each running with the resources of
// the cluster and carrying the restart annotation of the cluster as it started: a pod that
// carries an older restart is replaced in place, as a rolling restart leaves it, and one that
// runs with other resources is deleted and made again, as a rolling update does.
func (e *Env) simulatePods(ctx context.Context, cluster *cnpg.Cluster, ready int) {
	pods := &corev1.PodList{}
	selector := client.MatchingLabels{cnpg.ClusterLabel: cluster.Name, cnpg.PodRoleLabel: cnpg.PodRoleInstance}
	if e.Client.List(ctx, pods, client.InNamespace(cluster.Namespace), selector) != nil {
		return
	}
	for i := range pods.Items {
		pod := &pods.Items[i]
		if index, _ := strconv.Atoi(pod.Name[len(cluster.Name)+1:]); index > ready || !runsWithResources(pod, cluster) {
			_ = e.Client.Delete(ctx, pod)
			continue
		}
		if want := cluster.Annotations[cnpg.RestartAnnotation]; pod.Annotations[cnpg.RestartAnnotation] != want {
			if pod.Annotations == nil {
				pod.Annotations = map[string]string{}
			}
			pod.Annotations[cnpg.RestartAnnotation] = want
			_ = e.Client.Update(ctx, pod)
		}
	}
	for number := 1; number <= ready; number++ {
		name := cluster.Name + "-" + strconv.Itoa(number)
		if slices.ContainsFunc(pods.Items, func(pod corev1.Pod) bool { return pod.Name == name }) {
			continue
		}
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: cluster.Namespace, Name: name, Labels: map[string]string{cnpg.ClusterLabel: cluster.Name, cnpg.PodRoleLabel: cnpg.PodRoleInstance},
			},
			Spec: corev1.PodSpec{Containers: []corev1.Container{{
				Name: cnpg.PostgresContainer, Image: "simulated.test/postgresql", Resources: cluster.Spec.Resources,
			}}},
		}
		if want := cluster.Annotations[cnpg.RestartAnnotation]; want != "" {
			pod.Annotations = map[string]string{cnpg.RestartAnnotation: want}
		}
		if controllerutil.SetControllerReference(cluster, pod, e.Scheme) == nil && e.Client.Create(ctx, pod) == nil {
			pod.Status.Phase = corev1.PodRunning
			_ = e.Client.Status().Update(ctx, pod)
		}
	}
}

func runsWithResources(pod *corev1.Pod, cluster *cnpg.Cluster) bool {
	return len(pod.Spec.Containers) == 1 && equality.Semantic.DeepEqual(pod.Spec.Containers[0].Resources, cluster.Spec.Resources)
}

// simulateDataVolumes keeps one data volume per server of a cluster, as large as the cluster asks:
// a volume that was smaller is expanded, and the volumes of servers the cluster no longer has
// are deleted. A hibernated cluster keeps its volumes.
func (e *Env) simulateDataVolumes(ctx context.Context, cluster *cnpg.Cluster) {
	size, err := resource.ParseQuantity(cluster.Spec.StorageConfiguration.Size)
	if err != nil {
		return
	}
	if !e.ensureExpandableClass(ctx, cluster.Spec.StorageConfiguration.StorageClass) {
		return
	}
	claims := &corev1.PersistentVolumeClaimList{}
	selector := client.MatchingLabels{cnpg.ClusterLabel: cluster.Name, cnpg.PVCRoleLabel: cnpg.PVCRoleData}
	if e.Client.List(ctx, claims, client.InNamespace(cluster.Namespace), selector) != nil {
		return
	}
	for i := range claims.Items {
		claim := &claims.Items[i]
		if index, _ := strconv.Atoi(claim.Name[len(cluster.Name)+1:]); index > cluster.Spec.Instances {
			e.removeClaim(ctx, claim)
			continue
		}
		e.growVolume(ctx, claim, size)
	}
	for number := 1; number <= cluster.Spec.Instances; number++ {
		name := cluster.Name + "-" + strconv.Itoa(number)
		if slices.ContainsFunc(claims.Items, func(claim corev1.PersistentVolumeClaim) bool { return claim.Name == name }) {
			continue
		}
		claim := &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: cluster.Namespace, Name: name,
				Labels: map[string]string{cnpg.ClusterLabel: cluster.Name, cnpg.PVCRoleLabel: cnpg.PVCRoleData},
			},
			Spec: corev1.PersistentVolumeClaimSpec{
				AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				StorageClassName: cluster.Spec.StorageConfiguration.StorageClass,
				Resources:        corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: size}},
			},
		}
		if controllerutil.SetControllerReference(cluster, claim, e.Scheme) == nil && e.Client.Create(ctx, claim) == nil {
			claim.Status.Phase = corev1.ClaimBound
			claim.Status.Capacity = corev1.ResourceList{corev1.ResourceStorage: size}
			_ = e.Client.Status().Update(ctx, claim)
		}
	}
}

// growVolume expands a volume to a size that is larger than the one it has, in two steps as a
// real expansion goes: the request grows, then the capacity follows.
func (e *Env) growVolume(ctx context.Context, claim *corev1.PersistentVolumeClaim, size resource.Quantity) {
	if requested := claim.Spec.Resources.Requests[corev1.ResourceStorage]; requested.Cmp(size) < 0 {
		claim.Spec.Resources.Requests[corev1.ResourceStorage] = size
		_ = e.Client.Update(ctx, claim)
		return
	}
	if capacity := claim.Status.Capacity[corev1.ResourceStorage]; capacity.Cmp(size) < 0 {
		claim.Status.Capacity = corev1.ResourceList{corev1.ResourceStorage: size}
		_ = e.Client.Status().Update(ctx, claim)
	}
}

// ensureExpandableClass makes the storage class a cluster asks for, as one that allows its
// volumes to grow, which the API server requires of a claim that grows. It reports whether the
// class exists.
func (e *Env) ensureExpandableClass(ctx context.Context, name *string) bool {
	if name == nil {
		return true
	}
	expansion := true
	class := &storagev1.StorageClass{
		ObjectMeta: metav1.ObjectMeta{Name: *name}, Provisioner: "test.cloudk8s.dev/simulated", AllowVolumeExpansion: &expansion,
	}
	err := e.Client.Create(ctx, class)
	return err == nil || apierrors.IsAlreadyExists(err)
}

// removeClaim deletes a claim, and lets it go at once: the protection finalizer the API server
// adds is removed by a controller of the cluster that does not exist here.
func (e *Env) removeClaim(ctx context.Context, claim *corev1.PersistentVolumeClaim) {
	if len(claim.Finalizers) > 0 {
		claim.Finalizers = nil
		if e.Client.Update(ctx, claim) != nil {
			return
		}
	}
	_ = e.Client.Delete(ctx, claim)
}

// defaultParameters fills in a parameter of its own, as CloudNativePG's admission does on every
// write of a Cluster, and reports whether it had to. A controller that took the map of parameters
// for its own would remove it at every pass and never see the Cluster settle.
func (e *Env) defaultParameters(ctx context.Context, cluster *cnpg.Cluster) bool {
	if _, set := cluster.Spec.PostgresConfiguration.Parameters[defaultedParameter]; set {
		return false
	}
	if cluster.Spec.PostgresConfiguration.Parameters == nil {
		cluster.Spec.PostgresConfiguration.Parameters = map[string]string{}
	}
	cluster.Spec.PostgresConfiguration.Parameters[defaultedParameter] = "on"
	_ = e.Client.Update(ctx, cluster)
	return true
}
