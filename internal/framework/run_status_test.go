package framework

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/GProjectdev/HybridSpotVM_ManagementSystem/internal/resource"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func statusFixture(t *testing.T) (client.Client, *unstructured.Unstructured, map[string]interface{}) {
	t.Helper()
	run, _ := initialObjects("Execute")
	run.Object["status"] = map[string]interface{}{"phase": "AwaitingTrainingProgress", "checkpoint": map[string]interface{}{"observedAt": "old"}}
	c := frameworkClient(run)
	o := run.DeepCopy()
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(run), o); err != nil {
		t.Fatal(err)
	}
	desired, _, _ := unstructured.NestedMap(o.Object, "status")
	desired["phase"] = "Running"
	return c, o, desired
}
func TestRunStatusPreservesConcurrentCheckpointHeartbeat(t *testing.T) {
	c, observed, desired := statusFixture(t)
	ctx := context.Background()
	current := observed.DeepCopy()
	_ = unstructured.SetNestedField(current.Object, "new", "status", "checkpoint", "observedAt")
	if err := c.Status().Update(ctx, current); err != nil {
		t.Fatal(err)
	}
	// Fake clients do not enforce merge-patch resourceVersion preconditions;
	// model the API server conflict explicitly rather than accept a stale write.
	api := interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{SubResourcePatch: func(ctx context.Context, under client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
		raw, e := patch.Data(obj)
		if e != nil {
			return e
		}
		var body map[string]interface{}
		if e = json.Unmarshal(raw, &body); e != nil {
			return e
		}
		live := observed.DeepCopy()
		if e = under.Get(ctx, client.ObjectKeyFromObject(obj), live); e != nil {
			return e
		}
		expected := body["metadata"].(map[string]interface{})["resourceVersion"]
		if expected != live.GetResourceVersion() {
			return apierrors.NewConflict(schema.GroupResource{Group: "training.dcnlab.com", Resource: "trainingruns"}, obj.GetName(), errors.New("resourceVersion changed"))
		}
		return under.SubResource(sub).Patch(ctx, obj, patch, opts...)
	}})
	if err := resource.SetStatus(ctx, api, observed.DeepCopy(), desired); !apierrors.IsConflict(err) {
		t.Fatalf("expected old-path conflict: %v", err)
	}
	if err := setRunStatus(ctx, api, observed, desired); err != nil {
		t.Fatal(err)
	}
	_ = c.Get(ctx, client.ObjectKeyFromObject(current), current)
	if str(current, "status", "phase") != "Running" || str(current, "status", "checkpoint", "observedAt") != "new" {
		t.Fatal(current.Object["status"])
	}
}
func TestRunStatusRejectsChangedSpecIdentityOrOwnedState(t *testing.T) {
	for _, scenario := range []string{"spec", "generation", "uid", "owned-status", "deleting"} {
		t.Run(scenario, func(t *testing.T) {
			c, observed, desired := statusFixture(t)
			ctx := context.Background()
			current := observed.DeepCopy()
			switch scenario {
			case "spec":
				_ = unstructured.SetNestedField(current.Object, true, "spec", "suspend")
			case "generation":
				current.SetGeneration(2)
			case "uid":
				current.SetUID("recreated")
			case "owned-status":
				_ = unstructured.SetNestedField(current.Object, "Suspended", "status", "phase")
			case "deleting":
				current.SetFinalizers([]string{"protect"})
			}
			if scenario == "owned-status" {
				_ = c.Status().Update(ctx, current)
			} else {
				_ = c.Update(ctx, current)
			}
			if scenario == "deleting" {
				if err := c.Delete(ctx, current); err != nil {
					t.Fatal(err)
				}
			}
			if err := setRunStatus(ctx, c, observed, desired); err == nil {
				t.Fatal("stale decision accepted")
			}
		})
	}
}
func TestRunStatusRetriesRaceAndPreservesLatestCheckpoint(t *testing.T) {
	c, observed, desired := statusFixture(t)
	attempts := 0
	wrapped := interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{SubResourcePatch: func(ctx context.Context, under client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
		attempts++
		if attempts == 1 {
			cur := observed.DeepCopy()
			_ = under.Get(ctx, client.ObjectKeyFromObject(cur), cur)
			_ = unstructured.SetNestedField(cur.Object, "raced", "status", "checkpoint", "observedAt")
			if err := under.Status().Update(ctx, cur); err != nil {
				return err
			}
			return apierrors.NewConflict(schema.GroupResource{Group: "training.dcnlab.com", Resource: "trainingruns"}, cur.GetName(), errors.New("injected checkpoint race"))
		}
		return under.SubResource(sub).Patch(ctx, obj, patch, opts...)
	}})
	if err := setRunStatus(context.Background(), wrapped, observed, desired); err != nil {
		t.Fatal(err)
	}
	cur := observed.DeepCopy()
	_ = c.Get(context.Background(), client.ObjectKeyFromObject(cur), cur)
	if attempts != 2 || str(cur, "status", "checkpoint", "observedAt") != "raced" || str(cur, "status", "phase") != "Running" {
		t.Fatal(attempts, cur.Object["status"])
	}
}
