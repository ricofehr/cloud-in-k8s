package controller

import (
	"context"

	networkingv1 "k8s.io/api/networking/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

// GiveBackHeldIP exposes giveBackHeldIP to the tests of the package: the window it closes, an
// IP taken while its address moves, cannot be produced on demand.
var GiveBackHeldIP = giveBackHeldIP

// ZonesOf exposes zonesOf: the tests' topology has one zone, and the choice among several is
// only visible on a region of their own.
var ZonesOf = zonesOf

// AttachmentOf exposes attachmentOf: the providers a Kube-OVN subnet can carry are not all
// produced by the simulated external network.
var AttachmentOf = attachmentOf

// OutsideWindow exposes outsideWindow: its edge, a backup that ended at the oldest point the
// store recovers to, takes a clock the tests of the reconcilers do not have.
var OutsideWindow = outsideWindow

// StoreEgress exposes storeEgress for a backup store: the endpoints a table of the rule asks for
// would each take an installation of their own.
func StoreEgress(store sql.BackupStore) (networkingv1.NetworkPolicyEgressRule, bool) {
	return (&SQLInstanceReconciler{SQL: sql.Config{BackupStore: store}}).storeEgress()
}

// SQLResync is how often a ready instance is looked at again, the longest the tests wait for what
// its reconciler sees only then.
const SQLResync = sqlResync

// InheritUsers exposes inheritUsers: a source user that is being deleted, before its finalizer
// has recorded the deletion, is a state the reconcilers pass through too fast to be caught.
func InheritUsers(ctx context.Context, kubeClient client.Client, clone, source *v1alpha1.SQLInstance) error {
	return (&SQLInstanceReconciler{Client: kubeClient}).inheritUsers(ctx, clone, source)
}
