package controller_test

import (
	"encoding/hex"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/kubetest"
)

const (
	verifier    = "SCRAM-SHA-256$4096:c2FsdHNhbHQ=$c3RvcmVka2V5:c2VydmVya2V5"
	newVerifier = "SCRAM-SHA-256$4096:b3RoZXJzYWx0$b3RoZXJzdG9yZWQ=:b3RoZXJzZXJ2ZXI="
)

// TestSQLReconcilers runs the tests that do not pause the simulated CloudNativePG in parallel, on
// one API server: each works on instances of its own.
func TestSQLReconcilers(t *testing.T) {
	shared := startSQL(t)
	for name, run := range map[string]func(*testing.T, backend){
		"InstanceMakesItsCluster":                  sqlInstanceMakesItsCluster,
		"InstancePgHBA":                            sqlInstancePgHBA,
		"InstanceRegional":                         sqlInstanceRegional,
		"InstanceFlags":                            sqlInstanceFlags,
		"InstanceHibernation":                      sqlInstanceHibernation,
		"InstanceNetworkPolicy":                    sqlInstanceNetworkPolicy,
		"InstanceNeverAdoptsACluster":              sqlInstanceNeverAdoptsACluster,
		"InstanceDeletion":                         sqlInstanceDeletion,
		"UserRole":                                 sqlUserRole,
		"UserWithoutPassword":                      sqlUserWithoutPassword,
		"DeletedUserStaysAbsent":                   sqlDeletedUserStaysAbsent,
		"UserOfAnotherIncarnationIsReleased":       sqlUserOfAnotherIncarnationIsReleased,
		"DatabaseOfAnotherIncarnationIsIgnored":    sqlDatabaseOfAnotherIncarnationIsIgnored,
		"InstanceIgnoresUsersOfAnotherIncarnation": sqlInstanceIgnoresUsersOfAnotherIncarnation,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run(t, backend{t: t, env: shared.env})
		})
	}
}

// startSQL starts a test API server with the CRDs of CloudNativePG, a simulated CloudNativePG
// and the SQL reconcilers running, in a project namespace.
func startSQL(t *testing.T) backend {
	t.Helper()
	env := kubetest.Start(t, kubetest.WithSQLBackend())
	env.StartCNPGSimulator(t)
	env.StartControllersFor(t, kubetest.Topology(false), kubetest.SQLConfig())
	if err := env.Client.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: netNamespace}}); err != nil {
		t.Fatal(err)
	}
	return backend{t: t, env: env}
}

// sqlInstance creates an instance whose backend name is db-<id>, adjusted by mutate.
func (b backend) sqlInstance(name, id string, mutate func(*v1alpha1.SQLInstanceSpec)) *v1alpha1.SQLInstance {
	b.t.Helper()
	instance := &v1alpha1.SQLInstance{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: v1alpha1.SQLInstanceSpec{
			ID: id, Region: kubetest.Region, DatabaseVersion: "POSTGRES_17", BackendName: "db-" + id,
			Settings: v1alpha1.SQLSettings{
				Tier: "db-f1-micro", AvailabilityType: string(sql.Zonal), ActivationPolicy: string(sql.Always),
				DataDiskSizeGB: 10, SettingsVersion: 1,
			},
		},
	}
	if mutate != nil {
		mutate(&instance.Spec)
	}
	b.create(instance)
	return instance
}

func (b backend) cluster(instance *v1alpha1.SQLInstance) *cnpg.Cluster {
	b.t.Helper()
	cluster := &cnpg.Cluster{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: instance.Spec.BackendName}}
	if !b.get(cluster) {
		b.t.Fatalf("cluster %s does not exist", cluster.Name)
	}
	return cluster
}

func (b backend) changeSQL(instance *v1alpha1.SQLInstance, mutate func(*v1alpha1.SQLInstanceSpec)) {
	b.t.Helper()
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		if !b.get(instance) {
			b.t.Fatal("the instance is gone")
		}
		mutate(&instance.Spec)
		return b.env.Client.Update(ctx, instance)
	})
	if err != nil {
		b.t.Fatal(err)
	}
}

// ownerOf makes an object a dependent of the instance, as the store does.
func ownerOf(instance *v1alpha1.SQLInstance) []metav1.OwnerReference {
	return []metav1.OwnerReference{{
		APIVersion: v1alpha1.GroupVersion.String(), Kind: "SQLInstance", Name: instance.Name, UID: instance.UID,
	}}
}

// sqlUser creates a user of an instance, in its namespace. The object is named after the user name
// written in hex, so that names that differ by case stay apart as they do in PostgreSQL.
func (b backend) sqlUser(instance *v1alpha1.SQLInstance, name, passwordVerifier string) *v1alpha1.SQLUser {
	b.t.Helper()
	user := &v1alpha1.SQLUser{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: instance.Namespace, Name: instance.Name + "." + hex.EncodeToString([]byte(name)), OwnerReferences: ownerOf(instance),
		},
		Spec: v1alpha1.SQLUserSpec{Instance: instance.Name, Name: name, Type: sql.UserTypeBuiltIn, PasswordVerifier: passwordVerifier},
	}
	if err := b.env.Client.Create(ctx, user); err != nil {
		b.t.Fatal(err)
	}
	return user
}

func (b backend) sqlDatabase(instance *v1alpha1.SQLInstance, name, collation string) *v1alpha1.SQLDatabase {
	b.t.Helper()
	database := &v1alpha1.SQLDatabase{
		ObjectMeta: metav1.ObjectMeta{Name: instance.Name + "." + name, OwnerReferences: ownerOf(instance)},
		Spec:       v1alpha1.SQLDatabaseSpec{Instance: instance.Name, Name: name, Charset: sql.Charset, Collation: collation},
	}
	b.create(database)
	return database
}

// roleOf finds a managed role of a cluster, as the cluster declares it now.
func (b backend) roleOf(instance *v1alpha1.SQLInstance, name string) (cnpg.RoleConfiguration, bool) {
	b.t.Helper()
	cluster := b.cluster(instance)
	if cluster.Spec.Managed == nil {
		return cnpg.RoleConfiguration{}, false
	}
	index := slices.IndexFunc(cluster.Spec.Managed.Roles, func(role cnpg.RoleConfiguration) bool { return role.Name == name })
	if index < 0 {
		return cnpg.RoleConfiguration{}, false
	}
	return cluster.Spec.Managed.Roles[index], true
}

func sqlInstanceMakesItsCluster(t *testing.T, b backend) {
	instance := b.sqlInstance("main", "10", func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Settings.DataDiskSizeGB = 20
		spec.Settings.DatabaseFlags = []v1alpha1.SQLDatabaseFlag{{Name: "max_connections", Value: "200"}, {Name: "log_connections", Value: "on"}}
	})
	b.ready(instance)

	cluster := b.cluster(instance)
	spec := cluster.Spec
	if cluster.Name != "db-10" || spec.Instances != 1 || spec.ImageName != kubetest.SQLImage17 {
		t.Errorf("cluster %s: %d instances of %q", cluster.Name, spec.Instances, spec.ImageName)
	}
	if spec.StorageConfiguration.Size != "20Gi" || spec.StorageConfiguration.StorageClass == nil || *spec.StorageConfiguration.StorageClass != "fast" {
		t.Errorf("storage = %+v", spec.StorageConfiguration)
	}
	wantMemory := *resource.NewQuantity(645922816, resource.BinarySI)
	wantCPU := *resource.NewMilliQuantity(1000, resource.DecimalSI)
	for kind, list := range map[string]corev1.ResourceList{"requests": spec.Resources.Requests, "limits": spec.Resources.Limits} {
		memory, cpu := list[corev1.ResourceMemory], list[corev1.ResourceCPU]
		if memory.Cmp(wantMemory) != 0 || cpu.Cmp(wantCPU) != 0 {
			t.Errorf("resource %s = memory %s, cpu %s, want the tier's", kind, memory.String(), cpu.String())
		}
	}
	if spec.EnableSuperuserAccess == nil || *spec.EnableSuperuserAccess {
		t.Error("the superuser of the database cluster must be off")
	}
	// The flags, and the parameter CloudNativePG's admission sets beside them.
	wantParameters := map[string]string{"max_connections": "200", "log_connections": "on", "archive_mode": "on"}
	if !maps.Equal(spec.PostgresConfiguration.Parameters, wantParameters) {
		t.Errorf("parameters = %v, want %v", spec.PostgresConfiguration.Parameters, wantParameters)
	}
	if spec.Bootstrap == nil || spec.Bootstrap.InitDB == nil || spec.Bootstrap.InitDB.Encoding != "UTF8" {
		t.Errorf("bootstrap = %+v", spec.Bootstrap)
	}
	// The role and the database CloudNativePG makes of its own are taken back at once: no login
	// is left that the API does not list.
	if init := spec.Bootstrap.InitDB; init.Database != sql.AdminRole || init.Owner != sql.AdminRole || len(init.PostInitSQL) != 0 {
		t.Errorf("initdb = %+v, want database and owner %s", init, sql.AdminRole)
	}
	admin := slices.IndexFunc(spec.Managed.Roles, func(role cnpg.RoleConfiguration) bool { return role.Name == sql.AdminRole })
	if admin < 0 || spec.Managed.Roles[admin].Login || spec.Managed.Roles[admin].Ensure != cnpg.EnsurePresent ||
		spec.Managed.Roles[admin].PasswordSecret != nil {
		t.Errorf("roles = %+v, want %s present and unable to log in", spec.Managed.Roles, sql.AdminRole)
	}
	if spec.Affinity.PodAntiAffinityType != cnpg.PodAntiAffinityPreferred || spec.Affinity.TopologyKey != "kubernetes.io/hostname" ||
		spec.Affinity.AdditionalPodAntiAffinity == nil ||
		spec.Affinity.AdditionalPodAntiAffinity.PreferredDuringSchedulingIgnoredDuringExecution[0].PodAffinityTerm.TopologyKey != "topology.kubernetes.io/zone" {
		t.Errorf("affinity = %+v", spec.Affinity)
	}

	superuser, found := b.roleOf(instance, sql.SuperuserRole)
	wantMemberships := []string{"pg_read_all_data", "pg_write_all_data", "pg_monitor", "pg_signal_backend"}
	if !found || superuser.Login || !superuser.CreateDB || !superuser.CreateRole || superuser.Superuser || !slices.Equal(superuser.InRoles, wantMemberships) {
		t.Errorf("cloudsqlsuperuser = %+v", superuser)
	}

	if cluster.Labels[ownerUID] != string(instance.UID) || cluster.Labels[v1alpha1.ProjectIDLabel] != netProject ||
		cluster.Spec.InheritedMetadata == nil || cluster.Spec.InheritedMetadata.Labels[v1alpha1.ProjectIDLabel] != netProject {
		t.Errorf("labels = %v, inherited = %+v", cluster.Labels, cluster.Spec.InheritedMetadata)
	}
	if len(cluster.OwnerReferences) != 1 || cluster.OwnerReferences[0].UID != instance.UID || cluster.OwnerReferences[0].Controller == nil || !*cluster.OwnerReferences[0].Controller {
		t.Errorf("owner references = %+v", cluster.OwnerReferences)
	}

	b.get(instance)
	status := instance.Status
	if status.State != sql.StateRunnable || status.GCEZone != kubetest.Zone {
		t.Errorf("state = %q, zone = %q", status.State, status.GCEZone)
	}
	authority := status.ServerCACert
	if authority == nil || authority.CommonName != kubetest.CNPGAuthority || !strings.HasPrefix(authority.Cert, "-----BEGIN CERTIFICATE-----") ||
		len(authority.SHA1Fingerprint) != 40 || authority.CertSerialNumber == "" || authority.ExpirationTime == nil || authority.ExpirationTime.IsZero() {
		t.Errorf("server CA = %+v", authority)
	}
}

func sqlInstancePgHBA(t *testing.T, b backend) {
	cases := map[string]struct {
		ipConfiguration v1alpha1.SQLIPConfiguration
		want            []string
	}{
		"clear text allowed": {v1alpha1.SQLIPConfiguration{}, []string{"host all postgres all reject", "host all all all scram-sha-256"}},
		"encrypted only": {
			v1alpha1.SQLIPConfiguration{SSLMode: sql.SSLEncryptedOnly},
			[]string{"host all postgres all reject", "hostssl all all all scram-sha-256", "hostnossl all all all reject"},
		},
		"require ssl": {
			v1alpha1.SQLIPConfiguration{RequireSSL: true},
			[]string{"host all postgres all reject", "hostssl all all all scram-sha-256", "hostnossl all all all reject"},
		},
	}
	index := 20
	for name, tc := range cases {
		index++
		t.Run(name, func(t *testing.T) {
			b := backend{t: t, env: b.env}
			instance := b.sqlInstance("pghba-"+strconv.Itoa(index), strconv.Itoa(index), func(spec *v1alpha1.SQLInstanceSpec) {
				spec.Settings.IPConfiguration = tc.ipConfiguration
			})
			b.ready(instance)
			if got := b.cluster(instance).Spec.PostgresConfiguration.PgHBA; !slices.Equal(got, tc.want) {
				t.Errorf("pg_hba = %q, want %q", got, tc.want)
			}
		})
	}
}

func sqlInstanceRegional(t *testing.T, b backend) {
	instance := b.sqlInstance("ha", "11", func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Settings.AvailabilityType = string(sql.Regional)
	})
	b.ready(instance)
	cluster := b.cluster(instance)
	if cluster.Spec.Instances != 2 || cluster.Status.ReadyInstances != 2 {
		t.Errorf("servers = %d, ready = %d, want 2", cluster.Spec.Instances, cluster.Status.ReadyInstances)
	}
	if affinity := cluster.Spec.Affinity; affinity.PodAntiAffinityType != cnpg.PodAntiAffinityPreferred || affinity.TopologyKey != "kubernetes.io/hostname" {
		t.Errorf("affinity = %+v, want a preference for other hosts, which a single node can still satisfy", affinity)
	}
	if b.get(instance); instance.Status.GCEZone != kubetest.Zone || instance.Status.SecondaryGCEZone != kubetest.Zone {
		t.Errorf("zones = %q, %q, want the only zone of the region twice", instance.Status.GCEZone, instance.Status.SecondaryGCEZone)
	}
}

func TestSQLInstanceWaitsForItsCluster(t *testing.T) {
	t.Parallel()
	b := startSQL(t)
	b.env.PauseCNPG(true)
	instance := b.sqlInstance("slow", "12", nil)
	eventually(t, "the instance to wait for its database cluster", func() bool {
		condition := b.condition(instance)
		return condition != nil && condition.Status == metav1.ConditionFalse && strings.Contains(condition.Message, "the database cluster")
	})
	if b.get(instance); instance.Status.State != "" {
		t.Errorf("state = %q while the cluster is not healthy", instance.Status.State)
	}
	b.env.PauseCNPG(false)
	b.ready(instance)
}

func sqlInstanceHibernation(t *testing.T, b backend) {
	instance := b.sqlInstance("nap", "13", nil)
	b.ready(instance)
	if _, set := b.cluster(instance).Annotations[cnpg.HibernationAnnotation]; set {
		t.Error("a running instance must not carry the hibernation annotation")
	}

	b.changeSQL(instance, func(spec *v1alpha1.SQLInstanceSpec) { spec.Settings.ActivationPolicy = string(sql.Never) })
	eventually(t, "the cluster to hibernate", func() bool {
		cluster := b.cluster(instance)
		return cluster.Annotations[cnpg.HibernationAnnotation] == cnpg.HibernationOn && cluster.Status.ReadyInstances == 0
	})
	b.ready(instance)
	if b.get(instance); instance.Status.State != sql.StateRunnable {
		t.Errorf("a stopped instance reports %q", instance.Status.State)
	}

	b.changeSQL(instance, func(spec *v1alpha1.SQLInstanceSpec) { spec.Settings.ActivationPolicy = string(sql.Always) })
	eventually(t, "the cluster to wake", func() bool {
		cluster := b.cluster(instance)
		return cluster.Annotations[cnpg.HibernationAnnotation] == cnpg.HibernationOff && cluster.Status.ReadyInstances == 1
	})
	b.ready(instance)
}

func TestSQLInstanceRestart(t *testing.T) {
	t.Parallel()
	b := startSQL(t)
	instance := b.sqlInstance("again", "14", nil)
	b.ready(instance)
	if _, set := b.cluster(instance).Annotations[cnpg.RestartAnnotation]; set {
		t.Error("an instance never restarted must not carry the restart annotation")
	}

	b.env.PauseCNPG(true)
	b.changeSQL(instance, func(spec *v1alpha1.SQLInstanceSpec) { spec.RestartSequence = 1 })
	eventually(t, "the instance to wait for the servers to restart", func() bool {
		condition := b.condition(instance)
		return condition != nil && condition.Status == metav1.ConditionFalse && strings.Contains(condition.Message, "restart")
	})
	if got := b.cluster(instance).Annotations[cnpg.RestartAnnotation]; got != "1" {
		t.Errorf("restart annotation = %q, want 1", got)
	}

	b.env.PauseCNPG(false)
	b.ready(instance)
	pods := &corev1.PodList{}
	if err := b.env.Client.List(ctx, pods, client.InNamespace(netNamespace), client.MatchingLabels{cnpg.ClusterLabel: "db-14"}); err != nil {
		t.Fatal(err)
	}
	if len(pods.Items) != 1 || pods.Items[0].Annotations[cnpg.RestartAnnotation] != "1" {
		t.Errorf("pods = %d, the first one restarted under %q", len(pods.Items), pods.Items[0].Annotations[cnpg.RestartAnnotation])
	}
}

func TestSQLInstanceRestartsForAFlagOnlyARestartApplies(t *testing.T) {
	t.Parallel()
	b := startSQL(t)
	reloaded := b.sqlInstance("reloaded", "17", func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Settings.DatabaseFlags = []v1alpha1.SQLDatabaseFlag{{Name: "log_connections", Value: "on"}}
	})
	b.ready(reloaded)
	if _, set := b.cluster(reloaded).Annotations[cnpg.RestartAnnotation]; set {
		t.Error("a flag that is reloaded must not ask for a restart")
	}

	instance := b.sqlInstance("restarted", "18", nil)
	b.ready(instance)
	b.env.PauseCNPG(true)
	b.changeSQL(instance, func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Settings.DatabaseFlags = []v1alpha1.SQLDatabaseFlag{{Name: "max_connections", Value: "200"}}
	})
	// CloudNativePG shows no sign of the restart it has yet to make: the change is not in force
	// until the servers carry the restart that was asked for.
	b.waitsFor(instance, "restart")
	first := b.cluster(instance).Annotations[cnpg.RestartAnnotation]
	if first == "" {
		t.Fatal("a flag that only a restart applies did not ask for one")
	}

	b.env.PauseCNPG(false)
	b.ready(instance)
	b.changeSQL(instance, func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Settings.DatabaseFlags = []v1alpha1.SQLDatabaseFlag{{Name: "max_connections", Value: "300"}}
	})
	b.ready(instance)
	second := b.cluster(instance).Annotations[cnpg.RestartAnnotation]
	if second == "" || second == first {
		t.Errorf("restart annotation = %q after the value changed, was %q", second, first)
	}

	// Removing the last flag a restart applies is a restart too: the servers still run with it.
	b.env.PauseCNPG(true)
	b.changeSQL(instance, func(spec *v1alpha1.SQLInstanceSpec) { spec.Settings.DatabaseFlags = nil })
	b.waitsFor(instance, "restart")
	removed := b.cluster(instance).Annotations[cnpg.RestartAnnotation]
	if removed == "" || removed == first || removed == second {
		t.Errorf("restart annotation = %q after the flags were removed, was %q", removed, second)
	}
	b.env.PauseCNPG(false)
	b.ready(instance)

	// A flag set again is not a restart that was made: the servers run without it.
	b.env.PauseCNPG(true)
	b.changeSQL(instance, func(spec *v1alpha1.SQLInstanceSpec) {
		spec.Settings.DatabaseFlags = []v1alpha1.SQLDatabaseFlag{{Name: "max_connections", Value: "200"}}
	})
	b.waitsFor(instance, "restart")
	if again := b.cluster(instance).Annotations[cnpg.RestartAnnotation]; again == removed {
		t.Errorf("restart annotation = %q after the flag was set again, as after its removal", again)
	}
	b.env.PauseCNPG(false)
	b.ready(instance)
}

func sqlInstanceNetworkPolicy(t *testing.T, b backend) {
	instance := b.sqlInstance("fenced", "15", nil)
	b.ready(instance)

	policy := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: "sql-db-15"}}
	if !b.get(policy) {
		t.Fatal("the policy of the instance does not exist")
	}
	spec := policy.Spec
	if spec.PodSelector.MatchLabels[cnpg.ClusterLabel] != "db-15" || len(spec.PodSelector.MatchExpressions) != 0 {
		t.Errorf("pod selector = %+v", spec.PodSelector)
	}
	if !slices.Equal(spec.PolicyTypes, []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress}) {
		t.Errorf("policy types = %v", spec.PolicyTypes)
	}
	if policy.Labels[ownerUID] != string(instance.UID) || policy.Labels[v1alpha1.ProjectIDLabel] != netProject {
		t.Errorf("labels = %v", policy.Labels)
	}

	if len(spec.Ingress) != 3 {
		t.Fatalf("ingress rules = %+v", spec.Ingress)
	}
	sameCluster, proxy, operator := spec.Ingress[0], spec.Ingress[1], spec.Ingress[2]
	if len(sameCluster.Ports) != 0 || len(sameCluster.From) != 1 || sameCluster.From[0].PodSelector.MatchLabels[cnpg.ClusterLabel] != "db-15" ||
		sameCluster.From[0].NamespaceSelector != nil {
		t.Errorf("from the servers: %+v", sameCluster)
	}
	if len(proxy.From) != 1 || proxy.From[0].PodSelector.MatchLabels["cloudk8s.dev/sql-proxy"] != "db-15" ||
		proxy.From[0].NamespaceSelector != nil || !slices.Equal(portNumbers(proxy.Ports), []string{"TCP/5432"}) {
		t.Errorf("from the proxy: %+v", proxy)
	}
	if len(operator.From) != 1 || operator.From[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "cnpg-system" ||
		!slices.Equal(portNumbers(operator.Ports), []string{"TCP/8000", "TCP/5432"}) {
		t.Errorf("from the operator: %+v", operator)
	}

	if len(spec.Egress) != 3 {
		t.Fatalf("egress rules = %+v", spec.Egress)
	}
	toServers, toDNS, toAPI := spec.Egress[0], spec.Egress[1], spec.Egress[2]
	if len(toServers.Ports) != 0 || len(toServers.To) != 1 || toServers.To[0].PodSelector.MatchLabels[cnpg.ClusterLabel] != "db-15" {
		t.Errorf("to the servers: %+v", toServers)
	}
	if len(toDNS.To) != 1 || toDNS.To[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "kube-system" ||
		toDNS.To[0].PodSelector.MatchLabels["k8s-app"] != "kube-dns" || !slices.Equal(portNumbers(toDNS.Ports), []string{"UDP/53", "TCP/53"}) {
		t.Errorf("to the DNS: %+v", toDNS)
	}
	if len(toAPI.To) != 1 || toAPI.To[0].IPBlock == nil || toAPI.To[0].IPBlock.CIDR != "0.0.0.0/0" ||
		!slices.Equal(portNumbers(toAPI.Ports), []string{"TCP/443", "TCP/6443"}) {
		t.Errorf("to the API: %+v", toAPI)
	}
}

func portNumbers(ports []networkingv1.NetworkPolicyPort) []string {
	var numbers []string
	for _, port := range ports {
		numbers = append(numbers, string(*port.Protocol)+"/"+port.Port.String())
	}
	return numbers
}

func sqlInstanceNeverAdoptsACluster(t *testing.T, b backend) {
	stranger := &cnpg.Cluster{
		ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: "db-16"},
		Spec:       cnpg.ClusterSpec{Instances: 1},
	}
	if err := b.env.Client.Create(ctx, stranger); err != nil {
		t.Fatal(err)
	}
	instance := b.sqlInstance("taken", "16", nil)
	message := b.failed(instance, v1alpha1.ReasonBackendConflict)
	if !strings.Contains(message, "db-16") {
		t.Errorf("message = %q", message)
	}
	if b.get(stranger); stranger.Spec.ImageName != "" {
		t.Errorf("the cluster of another was changed: %+v", stranger.Spec)
	}
}

func sqlInstanceDeletion(t *testing.T, b backend) {
	instance := b.sqlInstance("gone", "17", nil)
	database := b.sqlDatabase(instance, "app", "en_US.UTF8")
	b.ready(instance)
	b.ready(database)

	if err := b.env.Client.Delete(ctx, instance); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the instance and what was made for it to be gone", func() bool {
		return b.gone(instance) &&
			b.gone(&cnpg.Cluster{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: "db-17"}}) &&
			b.gone(&networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: "sql-db-17"}})
	})

	// Nothing garbage-collects the dependents of an instance in the test API server, and the
	// database cluster is gone: the database is released without anything to drop it from.
	if err := b.env.Client.Delete(ctx, database); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the database to be gone", func() bool { return b.gone(database) })
	databases := &cnpg.DatabaseList{}
	if err := b.env.Client.List(ctx, databases, client.InNamespace(netNamespace), client.MatchingLabels{ownerUID: string(database.UID)}); err != nil {
		t.Fatal(err)
	}
	if len(databases.Items) != 0 {
		t.Errorf("databases left: %d", len(databases.Items))
	}
}

func sqlUserRole(t *testing.T, b backend) {
	instance := b.sqlInstance("people", "18", nil)
	b.ready(instance)
	user := b.sqlUser(instance, "Alice", verifier)
	b.ready(user)

	role, found := b.roleOf(instance, "Alice")
	secretName := role.PasswordSecret.Name
	if !found || !role.Login || role.Ensure != cnpg.EnsurePresent || !slices.Equal(role.InRoles, []string{sql.SuperuserRole}) ||
		role.Superuser || !role.CreateDB || !role.CreateRole || !strings.HasPrefix(secretName, "db-18-user-") {
		t.Fatalf("role = %+v", role)
	}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: secretName}}
	if !b.get(secret) {
		t.Fatal("the password Secret does not exist")
	}
	if secret.Type != corev1.SecretTypeBasicAuth || secret.Labels[cnpg.ReloadLabel] != "true" || secret.Labels[ownerUID] != string(user.UID) ||
		string(secret.Data["username"]) != "Alice" || string(secret.Data["password"]) != verifier || len(secret.Data) != 2 {
		t.Errorf("secret = type %s, labels %v, data keys %d", secret.Type, secret.Labels, len(secret.Data))
	}

	// A new verifier reaches the Secret, and the user is in force again once it is applied.
	before := secret.ResourceVersion
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		b.get(user)
		user.Spec.PasswordVerifier = newVerifier
		return b.env.Client.Update(ctx, user)
	})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the new verifier to reach the Secret", func() bool {
		return b.get(secret) && string(secret.Data["password"]) == newVerifier && secret.ResourceVersion != before
	})
	b.ready(user)
}

func sqlUserWithoutPassword(t *testing.T, b backend) {
	instance := b.sqlInstance("nopass", "19", nil)
	b.ready(instance)
	user := b.sqlUser(instance, "bob", "")
	b.ready(user)
	if role, found := b.roleOf(instance, "bob"); !found || role.PasswordSecret != nil || !role.Login {
		t.Errorf("role = %+v", role)
	}
	secrets := &corev1.SecretList{}
	if err := b.env.Client.List(ctx, secrets, client.InNamespace(netNamespace), client.MatchingLabels{ownerUID: string(user.UID)}); err != nil {
		t.Fatal(err)
	}
	if len(secrets.Items) != 0 {
		t.Errorf("a user without a password has %d Secrets", len(secrets.Items))
	}
}

func TestSQLUserDeletion(t *testing.T) {
	t.Parallel()
	b := startSQL(t)
	instance := b.sqlInstance("leaving", "30", nil)
	b.ready(instance)
	user := b.sqlUser(instance, "carol", verifier)
	b.ready(user)
	secretName := userSecretNameOf(t, b, instance, "carol")

	// While the cluster is slow, the role is declared absent and the user stays.
	b.env.PauseCNPG(true)
	if err := b.env.Client.Delete(ctx, user); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the role to be declared absent", func() bool {
		role, found := b.roleOf(instance, "carol")
		return found && role.Ensure == cnpg.EnsureAbsent
	})
	if b.gone(user) {
		t.Fatal("the user is gone before its role was dropped")
	}

	b.env.PauseCNPG(false)
	eventually(t, "the user and its Secret to be gone", func() bool {
		return b.gone(user) && b.gone(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: netNamespace, Name: secretName}})
	})
	// The role stays declared absent, so that a restore of data that holds it drops it again.
	eventually(t, "the name to be remembered as deleted", func() bool {
		b.get(instance)
		role, found := b.roleOf(instance, "carol")
		return slices.Equal(instance.Status.DeletedUsers, []string{"carol"}) && found && role.Ensure == cnpg.EnsureAbsent
	})
}

func sqlDeletedUserStaysAbsent(t *testing.T, b backend) {
	instance := b.sqlInstance("forgetful", "34", nil)
	b.ready(instance)
	upper, lower := b.sqlUser(instance, "Frank", verifier), b.sqlUser(instance, "frank", verifier)
	b.ready(upper)
	b.ready(lower)

	// Names are matched as PostgreSQL does, exactly: deleting Frank leaves frank alone.
	if err := b.env.Client.Delete(ctx, upper); err != nil {
		t.Fatal(err)
	}
	eventually(t, "Frank to be remembered as deleted and declared absent", func() bool {
		b.get(instance)
		role, found := b.roleOf(instance, "Frank")
		return b.gone(upper) && slices.Equal(instance.Status.DeletedUsers, []string{"Frank"}) && found && role.Ensure == cnpg.EnsureAbsent
	})
	if role, found := b.roleOf(instance, "frank"); !found || role.Ensure != cnpg.EnsurePresent {
		t.Errorf("frank = %+v, found %v", role, found)
	}

	// A user created again under the name takes it off the list of the deleted.
	again := b.sqlUser(instance, "Frank", verifier)
	b.ready(again)
	eventually(t, "Frank to be forgotten as deleted and declared again", func() bool {
		b.get(instance)
		role, found := b.roleOf(instance, "Frank")
		return len(instance.Status.DeletedUsers) == 0 && found && role.Ensure == cnpg.EnsurePresent && role.Login
	})
}

func sqlUserOfAnotherIncarnationIsReleased(t *testing.T, b backend) {
	instance := b.sqlInstance("reborn", "35", nil)
	b.ready(instance)
	stale := &v1alpha1.SQLUser{
		ObjectMeta: metav1.ObjectMeta{
			Name: "reborn.gina", OwnerReferences: []metav1.OwnerReference{{
				APIVersion: v1alpha1.GroupVersion.String(), Kind: "SQLInstance", Name: "reborn", UID: types.UID("00000000-0000-4000-8000-000000000001"),
			}},
		},
		Spec: v1alpha1.SQLUserSpec{Instance: "reborn", Name: "gina", Type: sql.UserTypeBuiltIn, PasswordVerifier: verifier},
	}
	b.create(stale)
	eventually(t, "the user to hold its finalizer", func() bool { return b.get(stale) && len(stale.Finalizers) > 0 })

	if err := b.env.Client.Delete(ctx, stale); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the user of the former instance to be released", func() bool { return b.gone(stale) })
	secrets := &corev1.SecretList{}
	if err := b.env.Client.List(ctx, secrets, client.InNamespace(netNamespace), client.MatchingLabels{ownerUID: string(stale.UID)}); err != nil {
		t.Fatal(err)
	}
	if len(secrets.Items) != 0 {
		t.Errorf("the user of the former instance got %d Secrets in the cluster of the new one", len(secrets.Items))
	}
	if b.get(instance); len(instance.Status.DeletedUsers) != 0 {
		t.Errorf("the new instance remembers %v as deleted", instance.Status.DeletedUsers)
	}
}

func sqlDatabaseOfAnotherIncarnationIsIgnored(t *testing.T, b backend) {
	instance := b.sqlInstance("renewed", "36", nil)
	b.ready(instance)
	stale := &v1alpha1.SQLDatabase{
		ObjectMeta: metav1.ObjectMeta{
			Name: "renewed.old", OwnerReferences: []metav1.OwnerReference{{
				APIVersion: v1alpha1.GroupVersion.String(), Kind: "SQLInstance", Name: "renewed", UID: types.UID("00000000-0000-4000-8000-000000000002"),
			}},
		},
		Spec: v1alpha1.SQLDatabaseSpec{Instance: "renewed", Name: "old", Charset: sql.Charset, Collation: "en_US.UTF8"},
	}
	b.create(stale)
	eventually(t, "the database to hold its finalizer", func() bool { return b.get(stale) && len(stale.Finalizers) > 0 })
	// The database of the instance that is ready afterwards proves the instance's databases were
	// looked at, the stale one first.
	b.ready(b.sqlDatabase(instance, "current", "C.UTF-8"))

	objects := &cnpg.DatabaseList{}
	if err := b.env.Client.List(ctx, objects, client.InNamespace(netNamespace), client.MatchingLabels{ownerUID: string(stale.UID)}); err != nil {
		t.Fatal(err)
	}
	if len(objects.Items) != 0 {
		t.Errorf("a database of the former instance was made in the cluster of the new one: %+v", objects.Items)
	}
	if err := b.env.Client.Delete(ctx, stale); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the database of the former instance to be released", func() bool { return b.gone(stale) })
}

func userSecretNameOf(t *testing.T, b backend, instance *v1alpha1.SQLInstance, user string) string {
	t.Helper()
	role, found := b.roleOf(instance, user)
	if !found || role.PasswordSecret == nil {
		t.Fatalf("role %s = %+v", user, role)
	}
	return role.PasswordSecret.Name
}

func TestSQLDatabase(t *testing.T) {
	t.Parallel()
	b := startSQL(t)
	instance := b.sqlInstance("data", "31", nil)
	b.ready(instance)
	database := b.sqlDatabase(instance, "orders", "en_US.UTF8")
	b.ready(database)

	databases := &cnpg.DatabaseList{}
	if err := b.env.Client.List(ctx, databases, client.InNamespace(netNamespace)); err != nil {
		t.Fatal(err)
	}
	if len(databases.Items) != 1 {
		t.Fatalf("databases = %d", len(databases.Items))
	}
	object := databases.Items[0]
	want := cnpg.DatabaseSpec{
		ClusterRef: cnpg.LocalObjectReference{Name: "db-31"}, Ensure: cnpg.EnsurePresent, Name: "orders", Owner: sql.SuperuserRole, Template: "template0",
		Encoding: "UTF8", LocaleCollate: "en_US.UTF8", LocaleCType: "en_US.UTF8", ReclaimPolicy: cnpg.ReclaimRetain,
	}
	if object.Spec != want {
		t.Errorf("spec = %+v, want %+v", object.Spec, want)
	}
	if object.Labels[ownerUID] != string(database.UID) || object.Labels[v1alpha1.ProjectIDLabel] != netProject ||
		len(object.OwnerReferences) != 1 || object.OwnerReferences[0].UID != database.UID {
		t.Errorf("labels = %v, owners = %+v", object.Labels, object.OwnerReferences)
	}

	// While the cluster is slow, the database is declared absent and stays.
	b.env.PauseCNPG(true)
	if err := b.env.Client.Delete(ctx, database); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the database to be declared absent", func() bool {
		return b.get(&object) && object.Spec.Ensure == cnpg.EnsureAbsent
	})
	if b.gone(database) {
		t.Fatal("the database is gone before it was dropped")
	}
	b.env.PauseCNPG(false)
	eventually(t, "the database and its object to be gone", func() bool { return b.gone(database) && b.gone(&object) })
}

func TestSQLDatabaseWaitsForItsCluster(t *testing.T) {
	t.Parallel()
	b := startSQL(t)
	b.env.PauseCNPG(true)
	instance := b.sqlInstance("early", "32", nil)
	database := b.sqlDatabase(instance, "early", "en_US.UTF8")
	eventually(t, "the database to wait for the cluster", func() bool {
		condition := b.condition(database)
		return condition != nil && condition.Status == metav1.ConditionFalse && strings.Contains(condition.Message, "database cluster")
	})
	objects := &cnpg.DatabaseList{}
	if err := b.env.Client.List(ctx, objects, client.InNamespace(netNamespace)); err != nil {
		t.Fatal(err)
	}
	if len(objects.Items) != 0 {
		t.Errorf("a database was asked of a cluster that does not run: %+v", objects.Items)
	}
	b.env.PauseCNPG(false)
	b.ready(database)
}

func sqlInstanceIgnoresUsersOfAnotherIncarnation(t *testing.T, b backend) {
	instance := b.sqlInstance("mine", "33", nil)
	b.ready(instance)
	// A user whose owner is another incarnation of an instance of the same name is not a role of
	// this one. It is created first, so that the user that is ready afterwards proves the
	// instance looked at both.
	stale := &v1alpha1.SQLUser{
		ObjectMeta: metav1.ObjectMeta{
			Name: "mine.dave", OwnerReferences: []metav1.OwnerReference{{
				APIVersion: v1alpha1.GroupVersion.String(), Kind: "SQLInstance", Name: "mine", UID: types.UID("00000000-0000-4000-8000-000000000000"),
			}},
		},
		Spec: v1alpha1.SQLUserSpec{Instance: "mine", Name: "dave", Type: sql.UserTypeBuiltIn},
	}
	b.create(stale)
	b.ready(b.sqlUser(instance, "erin", ""))
	if _, found := b.roleOf(instance, "dave"); found {
		t.Error("the user of another incarnation became a role")
	}
}
