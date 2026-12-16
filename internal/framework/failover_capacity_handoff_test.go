package framework

import (
	"context"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"testing"
	"time"
)

func TestFailoverCapacityWaitsForTransitionDispatch(t *testing.T) {
	for _, retired := range []bool{false, true} {
		t.Run(map[bool]string{false: "empty", true: "retired-initial"}[retired], func(t *testing.T) {
			ctx := context.Background()
			run, rs, cm, risk, now := cloudPolicyFixture()
			_, work := initialObjects("Execute")
			rs.Failover.Enabled = true
			rs.Cloud.MaxWorkers = 4
			run.Object["spec"] = encode(rs)
			_ = unstructured.SetNestedField(work.Object, int64(2), "spec", "replicas")
			run.Object["status"] = map[string]interface{}{"committedCluster": "onpre1", "executionPermit": map[string]interface{}{"pods": map[string]interface{}{"a-0": "pod-0", "a-1": "pod-1"}, "nodes": map[string]interface{}{"a-0": "node-0", "a-1": "node-1"}}}
			cluster := object("cluster.karmada.io/v1alpha1", "Cluster")
			cluster.SetName("onpre1")
			cluster.SetUID("cluster-uid")
			cluster.Object["status"] = map[string]interface{}{"conditions": []interface{}{map[string]interface{}{"type": "Ready", "status": "False", "lastTransitionTime": stamp(now.Add(-time.Hour))}}}
			c := frameworkClient(run, work, cm, risk, cluster)
			r := &RunReconciler{Client: c, Now: func() time.Time { return now }}
			status := map[string]interface{}{}
			cap, err := r.capacityContract(ctx, run, rs, status, true, false)
			if err != nil {
				t.Fatal(err)
			}
			cap.SetUID("cap-uid")
			if err = c.Update(ctx, cap); err != nil {
				t.Fatal(err)
			}
			cr := &CapacityReconciler{Client: c, Now: func() time.Time { return now }, Members: func(string) (client.Reader, error) { t.Fatal("empty contract contacted member"); return nil, nil }}
			for i := 0; i < 2; i++ {
				if _, err = cr.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(cap)}); err != nil {
					t.Fatal(err)
				}
			}
			_ = c.Get(ctx, client.ObjectKeyFromObject(cap), cap)
			if str(cap, "status", "phase") != "AwaitingAllocations" {
				t.Fatal(cap.Object["status"])
			}
			if retired {
				var cs CapacitySpec
				_ = decodeSpec(cap, &cs)
				cs.Allocations = []Allocation{{Name: "old-0", Market: "spot", State: "Retire"}, {Name: "old-1", Market: "on-demand", State: "Retire"}}
				cap.Object["spec"] = encode(cs)
				if err = c.Update(ctx, cap); err != nil {
					t.Fatal(err)
				}
				cap.Object["status"] = map[string]interface{}{"allocations": map[string]interface{}{"old-0": map[string]interface{}{"phase": "Retired"}, "old-1": map[string]interface{}{"phase": "Retired"}}}
				if err = c.Status().Update(ctx, cap); err != nil {
					t.Fatal(err)
				}
			}
			ok, err := r.transitionTrigger(ctx, run, work, cap, rs, WorkloadObservation{}, status)
			if err != nil || !ok {
				t.Fatal(ok, err)
			}
			tr, err := activeTransition(ctx, c, run)
			if err != nil || tr == nil {
				t.Fatal(err)
			}
			var ts TransitionSpec
			_ = decodeSpec(tr, &ts)
			if len(ts.AddedAllocations) != 2 || len(ts.TargetAllocations) != 2 {
				t.Fatal(ts)
			}
			_ = c.Get(ctx, client.ObjectKeyFromObject(cap), cap)
			var before CapacitySpec
			_ = decodeSpec(cap, &before)
			expected := 0
			if retired {
				expected = 2
			}
			if len(before.Allocations) != expected {
				t.Fatal("Run dispatched allocation before handoff", before)
			}
			tr.SetUID("transition-uid")
			if err = c.Update(ctx, tr); err != nil {
				t.Fatal(err)
			}
			_ = unstructured.SetNestedMap(run.Object, map[string]interface{}{"name": tr.GetName(), "uid": string(tr.GetUID())}, "status", "transitionControl")
			transition := &TransitionReconciler{Client: c, Now: func() time.Time { return now }}
			if _, _, err = transition.reconcileTransitionExecution(ctx, run, work, tr, rs, status); err != nil {
				t.Fatal(err)
			}
			_ = c.Get(ctx, client.ObjectKeyFromObject(cap), cap)
			var after CapacitySpec
			_ = decodeSpec(cap, &after)
			if len(after.Allocations) != expected+2 {
				t.Fatal(after)
			}
			if retired && (after.Allocations[0].State != "Retire" || after.Allocations[1].State != "Retire") {
				t.Fatal("retired allocation revived")
			}
		})
	}
}
