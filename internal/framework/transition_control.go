package framework

import (
	"context"
	"fmt"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// reconcileTransitionControl is the durable single-writer handoff. Run remains
// the policy owner but performs no execution/capacity/placement writes while a
// transition owns control. CheckpointCoordinator retains its separate subtree.
// A failed or missing transition does not silently return execution ownership.
func (r *RunReconciler) reconcileTransitionControl(ctx context.Context, run *unstructured.Unstructured, status map[string]interface{}) (bool, error) {
	current, err := activeTransition(ctx, r.Client, run)
	if err != nil {
		return true, err
	}
	uid := str(run, "status", "transitionControl", "uid")
	name := str(run, "status", "transitionControl", "name")
	if current != nil {
		if uid != "" {
			if uid != string(current.GetUID()) || name != current.GetName() {
				return true, fmt.Errorf("transition control identity conflict; retain existing ownership")
			}
			return true, nil
		}
		if boolAt(run, "spec", "suspend") {
			return false, nil
		}
		if current.GetUID() == "" || !current.GetDeletionTimestamp().IsZero() {
			return true, fmt.Errorf("live transition UID required for control handoff")
		}
		status["transitionControl"] = map[string]interface{}{"name": current.GetName(), "uid": string(current.GetUID()), "handedOffAt": stamp(r.now())}
		status["phase"], status["message"] = "TransitionDelegated", "Transition Controller owns execution until terminal acknowledgement"
		return true, setRunStatus(ctx, r.Client, run, status)
	}
	if uid == "" {
		return false, nil
	}
	t := named("TrainingTransition", run.GetNamespace(), name)
	if err := r.Get(ctx, client.ObjectKeyFromObject(t), t); err != nil {
		return true, fmt.Errorf("cannot reclaim transition control without terminal receipt: %w", err)
	}
	if string(t.GetUID()) != uid || !owned(t, run) || !t.GetDeletionTimestamp().IsZero() || integer(t, "status", "observedGeneration") != t.GetGeneration() || (str(t, "status", "phase") != "Completed" && str(t, "status", "phase") != "Cancelled") {
		return true, fmt.Errorf("exact terminal transition receipt required before Run resumes")
	}
	delete(status, "transitionControl")
	status["phase"], status["message"] = "TransitionReconciled", "terminal transition acknowledged; Run resumes policy evaluation on the next reconcile"
	return true, setRunStatus(ctx, r.Client, run, status)
}
