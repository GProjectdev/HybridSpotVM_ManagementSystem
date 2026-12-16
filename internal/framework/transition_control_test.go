package framework

import (
	"context"
	"reflect"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestTransitionWaitsForPersistedRunHandoff(t *testing.T) {
	run, work, cap, tr, _, _, now := transitionFixture()
	unstructured.RemoveNestedField(run.Object, "status", "transitionControl")
	c := frameworkClient(run, work, cap, tr)
	before := cap.DeepCopy()
	transition := &TransitionReconciler{Client: c, Now: func() time.Time { return now }}
	if _, err := transition.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(tr)}); err != nil {
		t.Fatal(err)
	}
	_ = c.Get(context.Background(), client.ObjectKeyFromObject(tr), tr)
	_ = c.Get(context.Background(), client.ObjectKeyFromObject(cap), cap)
	if str(tr, "status", "phase") != "AwaitingControlHandoff" || !reflect.DeepEqual(before.Object["spec"], cap.Object["spec"]) {
		t.Fatal("Transition acted before durable handoff", tr.Object["status"])
	}
	r := &RunReconciler{Client: c, Now: func() time.Time { return now }}
	q := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(run)}
	if _, err := r.Reconcile(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	_ = c.Get(context.Background(), q.NamespacedName, run)
	if str(run, "status", "transitionControl", "uid") != string(tr.GetUID()) {
		t.Fatal("Run did not hand off exact UID")
	}
	_ = c.Get(context.Background(), client.ObjectKeyFromObject(cap), cap)
	if !reflect.DeepEqual(before.Object["spec"], cap.Object["spec"]) {
		t.Fatal("Run changed capacity while handing off")
	}
	if _, err := transition.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(tr)}); err != nil {
		t.Fatal(err)
	}
	_ = c.Get(context.Background(), client.ObjectKeyFromObject(cap), cap)
	var spec CapacitySpec
	_ = decodeSpec(cap, &spec)
	if len(spec.Allocations) != 2 || spec.Allocations[0].State != "Retain" {
		t.Fatal("Transition did not prepare additively", spec)
	}
}

func TestRunDoesNotActuateOrOverwriteWhileTransitionOwnsControl(t *testing.T) {
	for _, phase := range []string{"PreparingTransitionCapacity", "RestoreExecutionReleased", "RestoreFailed", "Suspended"} {
		t.Run(phase, func(t *testing.T) {
			run, work, cap, tr, _, _, now := transitionFixture()
			_ = unstructured.SetNestedField(run.Object, phase, "status", "phase")
			if phase == "Suspended" {
				_ = unstructured.SetNestedField(run.Object, true, "spec", "suspend")
			}
			tr.Object["status"] = map[string]interface{}{"phase": phase}
			c := frameworkClient(run, work, cap, tr)
			before := run.DeepCopy()
			r := &RunReconciler{Client: c, Now: func() time.Time { return now }, Members: func(string) (client.Reader, error) { t.Fatal("Run observed member during handoff"); return nil, nil }}
			for i := 0; i < 3; i++ {
				if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(run)}); err != nil {
					t.Fatal(err)
				}
			}
			_ = c.Get(context.Background(), client.ObjectKeyFromObject(run), run)
			if !reflect.DeepEqual(before.Object["status"], run.Object["status"]) {
				t.Fatal("Run overwrote Transition-owned execution status")
			}
			items, _ := listItems(context.Background(), c, "policy.karmada.io/v1alpha1", "PropagationPolicy", "ns")
			if len(items) != 0 {
				t.Fatal("Run wrote placement during handoff")
			}
		})
	}
}

func TestControlReturnRequiresExactTerminalReceipt(t *testing.T) {
	for _, state := range []string{"completed", "failed", "missing", "recreated", "stale-terminal", "multiple"} {
		t.Run(state, func(t *testing.T) {
			run, work, cap, tr, _, _, now := transitionFixture()
			tr.Object["status"] = map[string]interface{}{"phase": "Completed", "observedGeneration": tr.GetGeneration()}
			objs := []client.Object{run, work, cap, tr}
			switch state {
			case "failed":
				_ = unstructured.SetNestedField(tr.Object, "RestoreFailed", "status", "phase")
			case "missing":
				objs = objs[:3]
			case "recreated":
				tr.SetUID("other-incarnation")
			case "stale-terminal":
				_ = unstructured.SetNestedField(tr.Object, int64(0), "status", "observedGeneration")
			case "multiple":
				_ = unstructured.SetNestedField(tr.Object, "Preparing", "status", "phase")
				other := tr.DeepCopy()
				other.SetName("other")
				other.SetUID("other")
				objs = append(objs, other)
			}
			c := frameworkClient(objs...)
			r := &RunReconciler{Client: c, Now: func() time.Time { return now }}
			_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(run)})
			_ = c.Get(context.Background(), client.ObjectKeyFromObject(run), run)
			if state == "completed" {
				if err != nil || str(run, "status", "transitionControl", "uid") != "" {
					t.Fatal("terminal receipt not reclaimed", err)
				}
			} else if str(run, "status", "transitionControl", "uid") != "transition" {
				t.Fatal("unsafe ownership release", state, err)
			}
		})
	}
}

func TestStaleRunStatusCannotOverwriteHandoff(t *testing.T) {
	c, observed, desired := statusFixture(t)
	current := observed.DeepCopy()
	_ = unstructured.SetNestedMap(current.Object, map[string]interface{}{"name": "t", "uid": "transition"}, "status", "transitionControl")
	if err := c.Status().Update(context.Background(), current); err != nil {
		t.Fatal(err)
	}
	if err := setRunStatus(context.Background(), c, observed, desired); err == nil {
		t.Fatal("stale pre-handoff write accepted")
	}
}
