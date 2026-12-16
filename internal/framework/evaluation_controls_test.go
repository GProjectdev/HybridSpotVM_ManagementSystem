package framework

import (
	"context"
	p "github.com/GProjectdev/HybridSpotVM_ManagementSystem/internal/policy"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"testing"
	"time"
)

func TestFixedCompositionInitialAndOperatingRiskSweep(t *testing.T) {
	for _, od := range []int64{0, 1, 4} {
		run, s, cm, risk, now := cloudPolicyFixture()
		_, work := initialObjects("Execute")
		s.WorldSize = 4
		s.Cloud.MaxWorkers = 7
		s.ResourcePolicy.MinOnDemand = 0
		s.ResourcePolicy.FixedOnDemand = &od
		run.Object["spec"] = encode(s)
		cap := named("TrainingCapacity", "ns", initialCapacityName(run))
		cap.Object["status"] = map[string]interface{}{"templateJSON": cm.Data["nodeProvisionSpec.json"]}
		c := frameworkClient(run, work, cm, risk, cap)
		r := &RunReconciler{Client: c, Now: func() time.Time { return now }}
		for _, lambda := range []float64{0, .009377950574569315, .34520484120736006, .7139978433413979, 10} {
			_ = unstructured.SetNestedField(risk.Object, lambda, "status", "lambdaPerHour")
			if err := c.Update(context.Background(), risk); err != nil {
				t.Fatal(err)
			}
			initial, _, err := initialCloudDecision(context.Background(), c, run, s, func() time.Time { return now })
			if err != nil {
				t.Fatal(err)
			}
			operating, _, err := r.operatingCloudDecision(context.Background(), run, work, cap, s, WorkloadObservation{SelectedCluster: "aws1", Running: true, Runtime: p.RuntimeSnapshot{WorldSize: 4}})
			if err != nil || initial.OnDemandWorkers != od || operating.OnDemandWorkers != od || operating.SpotWorkers != 4-od || operating.LambdaPerHour != lambda || operating.Reason != "fixed_worker_composition" {
				t.Fatal(od, lambda, initial, operating, err)
			}
		}
	}
}

func TestCheckpointSelectionModesAndSafetyCap(t *testing.T) {
	run, s, cm, risk, now := cloudPolicyFixture()
	_, work := initialObjects("Execute")
	cap := named("TrainingCapacity", run.GetNamespace(), initialCapacityName(run))
	cap.SetUID("cap-uid")
	setOwner(cap, run)
	_ = unstructured.SetNestedField(cap.Object, cm.Data["nodeProvisionSpec.json"], "status", "templateJSON")
	cap.Object["spec"] = encode(CapacitySpec{RunRef: ObjectRef{Name: run.GetName(), UID: string(run.GetUID())}, Allocations: []Allocation{{Name: "worker", Market: "spot", State: "Retain"}}})
	_ = unstructured.SetNestedField(run.Object, "cap-uid", "status", "initialCapacityUID")
	_ = unstructured.SetNestedField(risk.Object, 1.0, "status", "lambdaPerHour")
	c := frameworkClient(run, work, cm, risk, cap)
	r := &FrameworkCheckpointReconciler{Client: c, Now: func() time.Time { return now }, Members: func(string) (client.Reader, error) { return c, nil }}
	for _, tc := range []struct {
		mode          string
		seconds, want int64
	}{{"Fixed", 1800, 1800}, {"Fixed", 7200, 3600}, {"Adaptive", 1800, 30}, {"", 1800, 30}} {
		s.CheckpointMode = tc.mode
		s.CheckpointSeconds = tc.seconds
		got, ev, err := r.selectInterval(context.Background(), run, work, p.NewObject("FluidCRMigration"), s, WorkloadObservation{SelectedCluster: "aws1"}, now)
		if err != nil || got != tc.want {
			t.Fatal(tc, got, ev, err)
		}
	}
	s.CheckpointMode = "typo"
	if _, _, err := r.selectInterval(context.Background(), run, work, p.NewObject("FluidCRMigration"), s, WorkloadObservation{}, now); err == nil {
		t.Fatal("unknown mode accepted")
	}
	for _, od := range []int64{-1, 5} {
		s.CheckpointMode = "Fixed"
		s.ResourcePolicy.FixedOnDemand = &od
		if s.Validate() == nil {
			t.Fatal("invalid composition", od)
		}
	}
}
