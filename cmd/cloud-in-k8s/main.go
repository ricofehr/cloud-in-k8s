// Command cloud-in-k8s runs the components of the platform: the API gateway, the controllers and
// the administrator bootstrap.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/controller"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/store"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/sqlproxy"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/sqlroutes"
	"github.com/ricofehr/cloud-in-k8s/internal/wiring"
)

const (
	namespaceEnv      = "POD_NAMESPACE"
	shutdownGrace     = 15 * time.Second
	readHeaderTimeout = 10 * time.Second
	requestTimeout    = 60 * time.Second
)

const usage = `Usage: cloud-in-k8s <command> [flags]

Commands:
  gateway     serve the Google-compatible REST API
  controller  run the reconcilers
  bootstrap   create the platform administrator, once, and keep the declared workforce pools
  sql-proxy   forward TCP connections to the database servers of a Cloud SQL instance
  sql-proxy-routes
              give the pod of such a proxy its public address and the routes its replies take

Run "cloud-in-k8s <command> -h" for the flags of a command.
`

func main() {
	logHandler := slog.NewJSONHandler(os.Stdout, nil)
	slog.SetDefault(slog.New(logHandler))
	ctrl.SetLogger(logr.FromSlogHandler(logHandler))

	commands := map[string]func(context.Context, []string) error{
		"gateway": runGateway, "controller": runController, "bootstrap": runBootstrap, "sql-proxy": runSQLProxy, "sql-proxy-routes": runSQLProxyRoutes,
	}
	if len(os.Args) < 2 || commands[os.Args[1]] == nil {
		fmt.Fprint(os.Stderr, usage)
		if len(os.Args) == 2 && (os.Args[1] == "-h" || os.Args[1] == "--help" || os.Args[1] == "help") {
			return
		}
		os.Exit(2)
	}
	if err := commands[os.Args[1]](ctrl.SetupSignalHandler(), os.Args[2:]); err != nil {
		slog.Error("command failed", "command", os.Args[1], "error", err)
		os.Exit(1)
	}
}

func namespaceFlag(flags *flag.FlagSet) *string {
	return flags.String("namespace", os.Getenv(namespaceEnv), "namespace the platform runs in (default: $"+namespaceEnv+")")
}

func externalURLFlag(flags *flag.FlagSet) *string {
	return flags.String("external-url", "", "public base URL of the gateway, e.g. https://cloud.example.com")
}

func configFlag(flags *flag.FlagSet) *string {
	return flags.String("config", "", "path of the installation's configuration file (regions, zones, network backend, organization, federation)")
}

func requireFlags(values map[string]string) error {
	for name, value := range values {
		if value == "" {
			return fmt.Errorf("flag --%s is required", name)
		}
	}
	return nil
}

func newClient() (client.Client, error) {
	restConfig, err := ctrl.GetConfig()
	if err != nil {
		return nil, err
	}
	return client.New(restConfig, client.Options{Scheme: kube.NewScheme()})
}

func runGateway(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("gateway", flag.ExitOnError)
	listen := flags.String("listen", ":8080", "listen address")
	namespace, externalURL, configPath := namespaceFlag(flags), externalURLFlag(flags), configFlag(flags)
	_ = flags.Parse(args)
	if err := requireFlags(map[string]string{"namespace": *namespace, "external-url": *externalURL, "config": *configPath}); err != nil {
		return err
	}
	topology, err := wiring.LoadTopology(*configPath)
	if err != nil {
		return err
	}
	federation, err := wiring.LoadFederation(*configPath)
	if err != nil {
		return err
	}
	sqlConfig, err := wiring.LoadSQL(*configPath)
	if err != nil {
		return err
	}
	restConfig, err := ctrl.GetConfig()
	if err != nil {
		return err
	}
	kubeClient, err := client.New(restConfig, client.Options{Scheme: kube.NewScheme()})
	if err != nil {
		return err
	}
	config := wiring.Config{ExternalURL: *externalURL, Namespace: *namespace, Topology: topology, Federation: federation, SQL: sqlConfig}
	if topology.InstancesServed() {
		// The serial port of an instance is read from the log of its pod, which only an
		// installation serving instances holds the right to read.
		if config.Console, err = store.NewSerial(restConfig, kubeClient); err != nil {
			return err
		}
	}
	handler, err := wiring.NewGateway(ctx, kubeClient, config)
	if err != nil {
		return err
	}
	server := &http.Server{
		Addr: *listen, Handler: handler,
		ReadHeaderTimeout: readHeaderTimeout, ReadTimeout: requestTimeout, WriteTimeout: requestTimeout,
	}
	go func() { //nolint:gosec // G118: ctx is already cancelled here, the grace period needs a fresh one.
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	slog.Info("gateway listening", "address", *listen, "externalURL", *externalURL)
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// projectGrants collects the --project-grant flags of the controller.
type projectGrants []controller.RoleGrant

func (g *projectGrants) String() string { return fmt.Sprint(*g) }

// Set reads one "<ClusterRole>=<service account>" pair.
func (g *projectGrants) Set(value string) error {
	role, account, found := strings.Cut(value, "=")
	if !found || role == "" || account == "" {
		return fmt.Errorf("%q is not written <ClusterRole>=<service account>", value)
	}
	*g = append(*g, controller.RoleGrant{Role: role, ServiceAccount: account})
	return nil
}

// in returns the grants for service accounts of the platform namespace.
func (g projectGrants) in(namespace string) []controller.RoleGrant {
	grants := make([]controller.RoleGrant, 0, len(g))
	for _, grant := range g {
		grant.Namespace = namespace
		grants = append(grants, grant)
	}
	return grants
}

func runController(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("controller", flag.ExitOnError)
	healthAddress := flags.String("health-address", ":8081", "listen address of the health endpoints")
	leaderElect := flags.Bool("leader-elect", true, "elect a leader among replicas")
	var grants projectGrants
	flags.Var(&grants, "project-grant", "<ClusterRole>=<service account of the platform namespace>: a role to bind in each project namespace; repeat for each one")
	selfImage := flags.String("self-image", "", "image the platform's own workloads of a project run, such as the front proxy of a SQL instance; required with the SQL backend")
	selfImagePullPolicy := flags.String("self-image-pull-policy", "", "pull policy of that image; the cluster's default when empty")
	namespace, configPath := namespaceFlag(flags), configFlag(flags)
	_ = flags.Parse(args)
	if err := requireFlags(map[string]string{"namespace": *namespace, "config": *configPath}); err != nil {
		return err
	}
	topology, err := wiring.LoadTopology(*configPath)
	if err != nil {
		return err
	}
	sqlConfig, err := wiring.LoadSQL(*configPath)
	if err != nil {
		return err
	}
	if (topology.InstancesServed() || sqlConfig.Enabled) && len(grants) == 0 {
		// Without them the platform would hold no right on what instances and databases are made of.
		return errors.New("this installation serves instances or SQL: flag --project-grant is required")
	}
	if sqlConfig.Enabled && *selfImage == "" {
		return errors.New("this installation serves SQL: flag --self-image is required")
	}
	restConfig, err := ctrl.GetConfig()
	if err != nil {
		return err
	}
	manager, err := controller.NewManager(restConfig, controller.Options{
		Scheme: kube.NewScheme(), Namespace: *namespace, HealthAddress: *healthAddress, LeaderElect: *leaderElect,
		Topology: topology, SQL: sqlConfig, ProjectGrants: grants.in(*namespace),
		SelfImage: *selfImage, SelfImagePullPolicy: corev1.PullPolicy(*selfImagePullPolicy),
	})
	if err != nil {
		return err
	}
	return manager.Start(ctx)
}

// listeners collects the --listen flags of the SQL proxy.
type listeners []sqlproxy.Listener

func (l *listeners) String() string { return fmt.Sprint(*l) }

// Set reads one "<address>[=<cidr>,...]" listener.
func (l *listeners) Set(value string) error {
	listener, err := sqlproxy.ParseListener(value)
	if err != nil {
		return err
	}
	*l = append(*l, listener)
	return nil
}

func runSQLProxy(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("sql-proxy", flag.ExitOnError)
	var listen listeners
	flags.Var(&listen, "listen", "<address>[=<cidr>,...]: an address to accept connections on, with the source ranges allowed to use it (every source when none); repeat for each one")
	target := flags.String("target", "", "host:port every connection is forwarded to, resolved for each connection")
	health := flags.String("health", ":8081", "listen address of the readiness endpoint, which tells whether the target accepts connections")
	drain := flags.Duration("drain-timeout", sqlproxy.DefaultDrainTimeout, "how long open connections may go on after the proxy was told to stop")
	_ = flags.Parse(args)
	if err := requireFlags(map[string]string{"target": *target}); err != nil {
		return err
	}
	proxy, err := sqlproxy.Listen(sqlproxy.Config{Listeners: listen, Target: *target, Health: *health, DrainTimeout: *drain})
	if err != nil {
		return err
	}
	slog.Info("sql proxy forwarding", "target", *target, "listeners", len(listen))
	return proxy.Serve(ctx)
}

func runSQLProxyRoutes(_ context.Context, args []string) error {
	flags := flag.NewFlagSet("sql-proxy-routes", flag.ExitOnError)
	iface := flags.String("interface", "", "the pod's interface on the external network")
	address := flags.String("address", "", "the public address of the instance, with the prefix length of the external network")
	gateway := flags.String("gateway", "", "the router of the external network")
	_ = flags.Parse(args)
	if err := requireFlags(map[string]string{"interface": *iface, "address": *address, "gateway": *gateway}); err != nil {
		return err
	}
	plan := sqlroutes.Plan{Interface: *iface}
	var err error
	if plan.Address, err = netip.ParsePrefix(*address); err != nil {
		return fmt.Errorf("--address: %w", err)
	}
	if plan.Gateway, err = netip.ParseAddr(*gateway); err != nil {
		return fmt.Errorf("--gateway: %w", err)
	}
	if err := sqlroutes.Apply(sqlroutes.Kernel{}, plan); err != nil {
		return err
	}
	slog.Info("public address in place", "interface", *iface, "address", *address)
	return nil
}

// bootstrapConfig reads the configuration the bootstrap reconciles, with the loader that refuses
// a configuration without the federation section: the gateway's loader would read such a file
// as declaring no pool and no administrator, and the bootstrap would delete them all.
func bootstrapConfig(namespace, externalURL, configPath string) (wiring.Config, error) {
	federation, err := wiring.LoadDeclaredFederation(configPath)
	if err != nil {
		return wiring.Config{}, err
	}
	return wiring.Config{ExternalURL: externalURL, Namespace: namespace, Federation: federation}, nil
}

func runBootstrap(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("bootstrap", flag.ExitOnError)
	timeout := flags.Duration("timeout", 5*time.Minute, "how long to wait for the controller to provision the system project")
	namespace, externalURL, configPath := namespaceFlag(flags), externalURLFlag(flags), configFlag(flags)
	_ = flags.Parse(args)
	// The configuration, with its federation section, is required: without it, the bootstrap
	// would take the declared pools and administrators for none and remove them.
	if err := requireFlags(map[string]string{"namespace": *namespace, "external-url": *externalURL, "config": *configPath}); err != nil {
		return err
	}
	config, err := bootstrapConfig(*namespace, *externalURL, *configPath)
	if err != nil {
		return err
	}
	kubeClient, err := newClient()
	if err != nil {
		return err
	}
	if err := wiring.NewBootstrapper(kubeClient, config, *timeout).Run(ctx); err != nil {
		return err
	}
	slog.Info("platform administrator is in place")
	return nil
}
