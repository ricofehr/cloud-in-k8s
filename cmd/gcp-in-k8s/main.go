// Command gcp-in-k8s runs the components of the platform: the API gateway, the controllers and
// the administrator bootstrap.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/go-logr/logr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/gcp-in-k8s/internal/infrastructure/kube"
	"github.com/ricofehr/gcp-in-k8s/internal/infrastructure/kube/controller"
	"github.com/ricofehr/gcp-in-k8s/internal/wiring"
)

const (
	namespaceEnv      = "POD_NAMESPACE"
	shutdownGrace     = 15 * time.Second
	readHeaderTimeout = 10 * time.Second
	requestTimeout    = 60 * time.Second
)

const usage = `Usage: gcp-in-k8s <command> [flags]

Commands:
  gateway     serve the Google-compatible REST API
  controller  run the reconcilers
  bootstrap   create the platform administrator, once

Run "gcp-in-k8s <command> -h" for the flags of a command.
`

func main() {
	logHandler := slog.NewJSONHandler(os.Stdout, nil)
	slog.SetDefault(slog.New(logHandler))
	ctrl.SetLogger(logr.FromSlogHandler(logHandler))

	commands := map[string]func(context.Context, []string) error{
		"gateway": runGateway, "controller": runController, "bootstrap": runBootstrap,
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
	return flags.String("config", "", "path of the installation's configuration file (regions, zones, network backend)")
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
	kubeClient, err := newClient()
	if err != nil {
		return err
	}
	handler, err := wiring.NewGateway(ctx, kubeClient, wiring.Config{ExternalURL: *externalURL, Namespace: *namespace, Topology: topology})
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

func runController(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("controller", flag.ExitOnError)
	healthAddress := flags.String("health-address", ":8081", "listen address of the health endpoints")
	leaderElect := flags.Bool("leader-elect", true, "elect a leader among replicas")
	namespace, configPath := namespaceFlag(flags), configFlag(flags)
	_ = flags.Parse(args)
	if err := requireFlags(map[string]string{"namespace": *namespace, "config": *configPath}); err != nil {
		return err
	}
	topology, err := wiring.LoadTopology(*configPath)
	if err != nil {
		return err
	}
	restConfig, err := ctrl.GetConfig()
	if err != nil {
		return err
	}
	manager, err := controller.NewManager(restConfig, controller.Options{
		Scheme: kube.NewScheme(), Namespace: *namespace, HealthAddress: *healthAddress, LeaderElect: *leaderElect,
		Topology: topology,
	})
	if err != nil {
		return err
	}
	return manager.Start(ctx)
}

func runBootstrap(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("bootstrap", flag.ExitOnError)
	timeout := flags.Duration("timeout", 5*time.Minute, "how long to wait for the controller to provision the system project")
	namespace, externalURL := namespaceFlag(flags), externalURLFlag(flags)
	_ = flags.Parse(args)
	if err := requireFlags(map[string]string{"namespace": *namespace, "external-url": *externalURL}); err != nil {
		return err
	}
	kubeClient, err := newClient()
	if err != nil {
		return err
	}
	config := wiring.Config{ExternalURL: *externalURL, Namespace: *namespace}
	if err := wiring.NewBootstrapper(kubeClient, config, *timeout).Run(ctx); err != nil {
		return err
	}
	slog.Info("platform administrator is in place")
	return nil
}
