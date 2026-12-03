package framework

import (
	"context"
	"fmt"
	"reflect"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// CheckpointCoordinator owns status.checkpoint. A checkpoint heartbeat must not
// starve a long Run reconcile. Refresh only that foreign field before a bounded
// optimistic retry; changed identity, spec or Run-owned status requires a fresh
// reconcile, never publishing a decision computed for a different state.
func setRunStatus(ctx context.Context, c client.Client, observed *unstructured.Unstructured, desired map[string]interface{}) error {
	before, _, _ := unstructured.NestedMap(observed.Object, "status")
	delete(before, "checkpoint")
	wanted := runtime.DeepCopyJSON(desired)
	delete(wanted, "checkpoint")
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		current := named("TrainingRun", observed.GetNamespace(), observed.GetName())
		if err := c.Get(ctx, client.ObjectKeyFromObject(current), current); err != nil {
			return err
		}
		if current.GetUID() != observed.GetUID() || current.GetGeneration() != observed.GetGeneration() || !current.GetDeletionTimestamp().IsZero() || !reflect.DeepEqual(current.Object["spec"], observed.Object["spec"]) {
			return fmt.Errorf("TrainingRun identity/spec changed during reconcile; recompute before status publication")
		}
		actual, _, _ := unstructured.NestedMap(current.Object, "status")
		checkpoint, hasCheckpoint := actual["checkpoint"]
		delete(actual, "checkpoint")
		if !reflect.DeepEqual(actual, before) {
			return apierrors.NewConflict(schema.GroupResource{Group: "training.dcnlab.com", Resource: "trainingruns"}, current.GetName(), fmt.Errorf("Run-owned status changed; fresh reconcile required"))
		}
		base := current.DeepCopy()
		status := runtime.DeepCopyJSON(wanted)
		if hasCheckpoint {
			status["checkpoint"] = checkpoint
		}
		current.Object["status"] = status
		return c.Status().Patch(ctx, current, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{}))
	})
}
