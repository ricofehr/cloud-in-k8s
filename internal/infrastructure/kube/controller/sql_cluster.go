package controller

import (
	"crypto/sha1" //nolint:gosec // Google's API reports the SHA-1 fingerprint of the server CA, which is only an identifier here
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
)

const (
	hostnameTopology = "kubernetes.io/hostname"
	zoneTopology     = "topology.kubernetes.io/zone"
	// zoneSpreadWeight is the weight of the preference to spread the servers of an instance over
	// zones, the same as CloudNativePG gives its own preference for other hosts.
	zoneSpreadWeight = 100
	// noConnectionLimit is what CloudNativePG defaults the connection limit of a role to, and so
	// what a role is written with: a field left out would be put back by the API server and look
	// like a change at every pass.
	noConnectionLimit = -1
	// databaseFlagsAnnotation records on a Cluster the names of the database flags the platform
	// set among its parameters, the only ones it removes when they are no longer asked.
	databaseFlagsAnnotation = "cloudk8s.dev/database-flags"
	// serverLocale is the locale the servers are initialised with, the one Google's databases
	// default to.
	serverLocale = "en_US.UTF-8"
	// ensureHash is how many hexadecimal digits of the digest of a name tell apart the objects
	// made for the databases and the users of a cluster.
	ensureHash = 8
	// caCertKey is the key of the certificate in the Secret CloudNativePG keeps the authority of
	// the server certificates in.
	caCertKey = "ca.crt"
)

// superuserMemberships are the roles cloudsqlsuperuser belongs to. None of them reads or writes
// files of the server or runs programs on it.
var superuserMemberships = []string{"pg_read_all_data", "pg_write_all_data", "pg_monitor", "pg_signal_backend"}

// hashedName names an object made for a database or a user of a cluster.
func hashedName(cluster, kind, name string) string {
	digest := sha256.Sum256([]byte(name))
	return cluster + "-" + kind + "-" + hex.EncodeToString(digest[:])[:ensureHash]
}

// userSecretName names the Secret holding the password verifier of a user.
func userSecretName(cluster, user string) string { return hashedName(cluster, "user", user) }

// databaseObjectName names the CloudNativePG Database of a database.
func databaseObjectName(cluster, database string) string { return hashedName(cluster, "db", database) }

// pgHBA are the lines placed before CloudNativePG's own in pg_hba.conf. The postgres user is
// refused from the network: nobody logs in as it, and the platform's users are not superusers.
func pgHBA(tls bool) []string {
	if tls {
		return []string{
			"host all postgres all reject",
			"hostssl all all all scram-sha-256",
			"hostnossl all all all reject",
		}
	}
	return []string{
		"host all postgres all reject",
		"host all all all scram-sha-256",
	}
}

// serverCount is how many servers an instance runs.
func serverCount(availability sql.Availability) int {
	if availability == sql.Regional {
		return 2
	}
	return 1
}

// tlsRequired tells whether an instance refuses clear-text connections.
func tlsRequired(instance *v1alpha1.SQLInstance) bool {
	return store.SQLInstanceFromObject(instance).Settings.IPConfiguration.RequiresTLS()
}

// resourcesOf are the resources of each server: its tier, requested in full so that a server is
// never starved of what its tier promises.
func resourcesOf(tier sql.Tier) corev1.ResourceRequirements {
	list := func() corev1.ResourceList {
		return corev1.ResourceList{
			corev1.ResourceCPU:    *resource.NewMilliQuantity(tier.MilliCPU, resource.DecimalSI),
			corev1.ResourceMemory: *resource.NewQuantity(tier.RAMBytes, resource.BinarySI),
		}
	}
	return corev1.ResourceRequirements{Requests: list(), Limits: list()}
}

// affinityOf prefers one server per host and per zone, without refusing to run a regional
// instance on a cluster that has a single node.
func affinityOf(cluster string) cnpg.AffinityConfiguration {
	return cnpg.AffinityConfiguration{
		EnablePodAntiAffinity: new(true),
		TopologyKey:           hostnameTopology,
		PodAntiAffinityType:   cnpg.PodAntiAffinityPreferred,
		AdditionalPodAntiAffinity: &corev1.PodAntiAffinity{
			PreferredDuringSchedulingIgnoredDuringExecution: []corev1.WeightedPodAffinityTerm{{
				Weight: zoneSpreadWeight,
				PodAffinityTerm: corev1.PodAffinityTerm{
					LabelSelector: &metav1.LabelSelector{MatchLabels: map[string]string{cnpg.ClusterLabel: cluster}},
					TopologyKey:   zoneTopology,
				},
			}},
		},
	}
}

// parametersOf are the PostgreSQL parameters of a Cluster once the database flags of an instance
// are set on them. CloudNativePG's admission fills the parameters it needs into the same map, so
// the map is not the platform's alone: the flags are set over it, the flags set last time and no
// longer asked are removed, and every other parameter is left as it is.
func parametersOf(current map[string]string, previous []string, flags []v1alpha1.SQLDatabaseFlag) map[string]string {
	parameters := maps.Clone(current)
	if parameters == nil {
		parameters = map[string]string{}
	}
	for _, name := range previous {
		delete(parameters, name)
	}
	for _, flag := range flags {
		parameters[flag.Name] = flag.Value
	}
	if len(parameters) == 0 {
		return nil
	}
	return parameters
}

// flagNames are the names of the database flags of an instance, as the Cluster records them.
func flagNames(flags []v1alpha1.SQLDatabaseFlag) string {
	names := make([]string, 0, len(flags))
	for _, flag := range flags {
		names = append(names, flag.Name)
	}
	slices.Sort(names)
	return strings.Join(names, ",")
}

// previousFlags are the names of the database flags the platform last set on a Cluster.
func previousFlags(cluster *cnpg.Cluster) []string {
	recorded := cluster.Annotations[databaseFlagsAnnotation]
	if recorded == "" {
		return nil
	}
	return strings.Split(recorded, ",")
}

// shapeCluster sets on a Cluster what an instance asks of it. It leaves alone the fields the
// platform does not mirror, and the bootstrap of a Cluster that exists: the data of a database
// cluster is initialised once.
func (r *SQLInstanceReconciler) shapeCluster(cluster *cnpg.Cluster, instance *v1alpha1.SQLInstance, tier sql.Tier, image string, roles []cnpg.RoleConfiguration, start clusterStart) {
	settings := instance.Spec.Settings
	labels, _ := ownerMarks(instance)
	spec := &cluster.Spec
	spec.InheritedMetadata = &cnpg.EmbeddedObjectMetadata{Labels: labels}
	spec.ImageName = image
	spec.Instances = serverCount(sql.Availability(settings.AvailabilityType))
	spec.EnableSuperuserAccess = new(false)
	spec.PostgresConfiguration = cnpg.PostgresConfiguration{
		Parameters: parametersOf(spec.PostgresConfiguration.Parameters, previousFlags(cluster), settings.DatabaseFlags),
		PgHBA:      pgHBA(tlsRequired(instance)),
	}
	spec.StorageConfiguration = cnpg.StorageConfiguration{
		Size: fmt.Sprintf("%dGi", settings.DataDiskSizeGB), ResizeInUseVolumes: new(true),
	}
	if r.SQL.StorageClass != "" {
		spec.StorageConfiguration.StorageClass = &r.SQL.StorageClass
	}
	spec.Affinity = affinityOf(cluster.Name)
	spec.Resources = resourcesOf(tier)
	spec.Managed = &cnpg.ManagedConfiguration{Roles: roles}
	annotateCluster(cluster, instance, r.restartValue(instance, cluster))
	if cluster.ResourceVersion == "" {
		r.bootstrap(cluster, start)
	}
	spec.Plugins = withPlugin(spec.Plugins, r.archiverFor(instance, cluster))
}

// bootstrap says how a Cluster that is being made starts: from nothing, or by recovering the data
// of the backup store. The bootstrap of a Cluster that exists is never touched.
func (r *SQLInstanceReconciler) bootstrap(cluster *cnpg.Cluster, start clusterStart) {
	if start.bootstrap == nil {
		cluster.Spec.Bootstrap = &cnpg.BootstrapConfiguration{InitDB: &cnpg.BootstrapInitDB{
			Database: sql.AdminRole, Owner: sql.AdminRole,
			Encoding: sql.Charset, LocaleCollate: serverLocale, LocaleCType: serverLocale,
		}}
		return
	}
	cluster.Spec.Bootstrap = start.bootstrap
	cluster.Spec.ExternalClusters = start.external
	cluster.Annotations[restoreSequenceAnnotation] = strconv.FormatInt(start.restores, 10)
}

// annotateCluster sets the annotations through which an instance stops, starts and restarts its
// Cluster. A Cluster that was hibernated is woken by turning the annotation off, not by
// removing it.
func annotateCluster(cluster *cnpg.Cluster, instance *v1alpha1.SQLInstance, restart string) {
	annotations := cluster.Annotations
	if annotations == nil {
		annotations = map[string]string{}
	}
	_, hibernated := annotations[cnpg.HibernationAnnotation]
	if names := flagNames(instance.Spec.Settings.DatabaseFlags); names != "" {
		annotations[databaseFlagsAnnotation] = names
	} else {
		delete(annotations, databaseFlagsAnnotation)
	}
	switch {
	case sql.ActivationPolicy(instance.Spec.Settings.ActivationPolicy) == sql.Never:
		annotations[cnpg.HibernationAnnotation] = cnpg.HibernationOn
	case hibernated:
		annotations[cnpg.HibernationAnnotation] = cnpg.HibernationOff
	}
	if restart != "" {
		annotations[cnpg.RestartAnnotation] = restart
	}
	cluster.Annotations = annotations
}

// restartValue is what the servers of an instance carry once they were restarted as asked, empty
// when nothing asks for a restart: the restarts the caller made, and the flags that only a restart
// applies. CloudNativePG reports no generation and shows no sign of a restart it has yet to make
// for a flag, so the restart is asked for, and the servers show that they took it by carrying it.
// A Cluster that was once restarted for flags keeps asking, with the digest of the flags it has
// left, so that removing the last of them restarts the servers too, and setting one again later
// does not look like a restart that was already made.
func (r *SQLInstanceReconciler) restartValue(instance *v1alpha1.SQLInstance, cluster *cnpg.Cluster) string {
	var parts []string
	if instance.Spec.RestartSequence > 0 {
		parts = append(parts, strconv.FormatInt(instance.Spec.RestartSequence, 10))
	}
	if digest := r.restartFlagsDigest(instance, hasFlagsPart(cluster.Annotations[cnpg.RestartAnnotation])); digest != "" {
		parts = append(parts, digest)
	}
	return strings.Join(parts, "-")
}

// flagsPrefix starts the part of a restart value that stands for the flags a restart applies.
const flagsPrefix = "flags"

// hasFlagsPart tells whether a restart value carries the part of the flags.
func hasFlagsPart(restart string) bool {
	return slices.ContainsFunc(strings.Split(restart, "-"), func(part string) bool { return strings.HasPrefix(part, flagsPrefix) })
}

// restartFlagsDigest identifies the flags of an instance that the servers apply when they restart,
// with their values. It is empty when it has none, unless the servers were restarted for flags
// before: then it is the digest of no flags at all.
func (r *SQLInstanceReconciler) restartFlagsDigest(instance *v1alpha1.SQLInstance, restartedForFlags bool) string {
	known := r.SQL.Catalog.FlagsFor(instance.Spec.DatabaseVersion)
	var restarting []string
	for _, flag := range instance.Spec.Settings.DatabaseFlags {
		if slices.ContainsFunc(known, func(candidate sql.Flag) bool { return candidate.Name == flag.Name && candidate.RequiresRestart }) {
			restarting = append(restarting, flag.Name+"="+flag.Value)
		}
	}
	if len(restarting) == 0 && !restartedForFlags {
		return ""
	}
	slices.Sort(restarting)
	sum := sha256.Sum256([]byte(strings.Join(restarting, "\n")))
	return flagsPrefix + hex.EncodeToString(sum[:8])
}

// superuserRole is the role every user of an instance belongs to.
func superuserRole() cnpg.RoleConfiguration {
	return cnpg.RoleConfiguration{
		Name: sql.SuperuserRole, Ensure: cnpg.EnsurePresent, ConnectionLimit: noConnectionLimit,
		CreateDB: true, CreateRole: true, InRoles: slices.Clone(superuserMemberships),
	}
}

// adminRole is the role CloudNativePG makes to own the database the servers are initialised with.
// CloudNativePG keeps its password in a Secret of the project's namespace, so the role is declared
// unable to log in: no login exists that the API does not list. Its password is left to
// CloudNativePG, which keeps it aligned with that Secret.
func adminRole() cnpg.RoleConfiguration {
	return cnpg.RoleConfiguration{Name: sql.AdminRole, Ensure: cnpg.EnsurePresent, ConnectionLimit: noConnectionLimit}
}

// userRole is the managed role of a user: one that logs in, with the password verifier of the
// Secret, and, while the user is deleted, one that CloudNativePG drops. It can create databases
// and roles itself: PostgreSQL does not pass those attributes on through membership of
// cloudsqlsuperuser. It is never a superuser, and cannot replicate or bypass row security.
func userRole(cluster string, user *v1alpha1.SQLUser) cnpg.RoleConfiguration {
	role := cnpg.RoleConfiguration{
		Name: user.Spec.Name, Ensure: cnpg.EnsurePresent, ConnectionLimit: noConnectionLimit,
		Login: true, CreateDB: true, CreateRole: true, InRoles: []string{sql.SuperuserRole},
	}
	if !user.DeletionTimestamp.IsZero() {
		role.Ensure = cnpg.EnsureAbsent
	}
	if user.Spec.PasswordVerifier != "" {
		role.PasswordSecret = &cnpg.LocalObjectReference{Name: userSecretName(cluster, user.Spec.Name)}
	}
	return role
}

// clusterWait says what a Cluster still has to do before it serves as an instance asks, empty
// once it does. A Cluster that is told to hibernate serves when it reports it is stopped.
func clusterWait(cluster *cnpg.Cluster, hibernating bool) string {
	hibernated := apimeta.IsStatusConditionTrue(cluster.Status.Conditions, cnpg.HibernationCondition)
	switch {
	case hibernating && !hibernated:
		return "the database cluster to stop"
	case hibernating:
		return ""
	case hibernated:
		return "the database cluster to start"
	case cluster.Status.Phase != cnpg.PhaseHealthy:
		return "the database cluster to be healthy (" + phaseOf(cluster) + ")"
	case cluster.Status.ReadyInstances < cluster.Spec.Instances:
		return fmt.Sprintf("the database servers (%d of %d ready)", cluster.Status.ReadyInstances, cluster.Spec.Instances)
	}
	return ""
}

func phaseOf(cluster *cnpg.Cluster) string {
	if cluster.Status.Phase == "" {
		return "no phase yet"
	}
	return cluster.Status.Phase
}

// roleDeclared finds a managed role in the spec of a Cluster.
func roleDeclared(cluster *cnpg.Cluster, name string) (cnpg.RoleConfiguration, bool) {
	if cluster.Spec.Managed == nil {
		return cnpg.RoleConfiguration{}, false
	}
	index := slices.IndexFunc(cluster.Spec.Managed.Roles, func(role cnpg.RoleConfiguration) bool { return role.Name == name })
	if index < 0 {
		return cnpg.RoleConfiguration{}, false
	}
	return cluster.Spec.Managed.Roles[index], true
}

// roleFailure is the reason CloudNativePG gives when it cannot put a role in place, if it does.
func roleFailure(cluster *cnpg.Cluster, name string) error {
	if reasons := cluster.Status.ManagedRolesStatus.CannotReconcile[name]; len(reasons) > 0 {
		return failf("the database cluster cannot apply the role: %s", strings.Join(reasons, "; "))
	}
	return nil
}

// roleWait says what the database cluster still has to do before a role is as declared, empty
// once it is. A role the spec of the Cluster does not hold with the wanted ensure yet is
// waited for whatever the status says: the status then describes an earlier spec. A password
// counts as applied once CloudNativePG reports the version of its Secret.
func roleWait(cluster *cnpg.Cluster, name, ensure string, password *corev1.Secret) string {
	declared, found := roleDeclared(cluster, name)
	if !found || declared.Ensure != ensure {
		return "the instance to declare the role"
	}
	status := cluster.Status.ManagedRolesStatus
	if !slices.Contains(status.ByStatus[cnpg.RoleReconciled], name) {
		return "the database cluster to apply the role"
	}
	if password != nil && status.PasswordStatus[name].ResourceVersion != password.ResourceVersion {
		return "the database cluster to apply the password of the role"
	}
	return ""
}

// errNoCA reports that the certificate authority of a Cluster cannot be read as a certificate.
var errNoCA = errors.New("the certificate authority of the database cluster holds no certificate")

// serverCAOf describes the certificate in the CA Secret of a Cluster, as Google's API does.
func serverCAOf(secret *corev1.Secret) (*v1alpha1.SQLServerCACert, error) {
	pemBytes := secret.Data[caCertKey]
	block, _ := pem.Decode(pemBytes)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, errNoCA
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errNoCA, err)
	}
	fingerprint := sha1.Sum(certificate.Raw) //nolint:gosec // see the import: an identifier Google's API reports, not a security measure
	expires := metav1.NewTime(certificate.NotAfter.UTC())
	return &v1alpha1.SQLServerCACert{
		Cert: string(pemBytes), CommonName: certificate.Subject.CommonName,
		SHA1Fingerprint: hex.EncodeToString(fingerprint[:]), CertSerialNumber: certificate.SerialNumber.String(),
		ExpirationTime: &expires,
	}, nil
}
