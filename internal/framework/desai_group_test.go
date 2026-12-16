package framework

import (
	"context"
	p "github.com/GProjectdev/HybridSpotVM_ManagementSystem/internal/policy"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"strings"
	"testing"
	"time"
)

func TestDesaiGroupDefaultBootstrap(t *testing.T) {
	run, s, cm, risk, now := cloudPolicyFixture()
	s.ResourcePolicy = ResourcePolicySpec{}
	s.WorldSize = 4
	s.Cloud.MaxWorkers = 8
	if s.ResourcePolicy.method() != p.DesaiGroupMethod {
		t.Fatal("new default missing")
	}
	for _, lambda := range []float64{0, .1, .3} {
		_ = unstructured.SetNestedField(risk.Object, lambda, "status", "lambdaPerHour")
		d, _, err := initialCloudDecision(context.Background(), frameworkClient(run, cm, risk), run, s, func() time.Time { return now })
		want := int64(4)
		if lambda > .23 {
			want = 0
		}
		if err != nil || d.CostEvaluated || d.SpotWorkers != want || d.VMPolicyStage != "ThroughputOnlyBootstrap" {
			t.Fatal(d, err)
		}
	}
}

func TestDesaiGroupResidenceFromProgress(t *testing.T) {
	run, _, cap, _, s, _, now := transitionFixture()
	s.ResourcePolicy = ResourcePolicySpec{OnDemandSeconds: 600}
	cap.Object["spec"] = encode(CapacitySpec{Allocations: []Allocation{{Name: "new", Market: "on-demand", State: "Retain"}}})
	_ = unstructured.SetNestedField(run.Object, stamp(now.Add(-time.Hour)), "status", "trainingStartedAt")
	_ = unstructured.SetNestedMap(run.Object, map[string]interface{}{"t": map[string]interface{}{"targetAllocations": []interface{}{"new"}, "progressObservedAt": stamp(now.Add(-300 * time.Second))}}, "status", "verifiedTransitions")
	for _, delta := range []time.Duration{0, 301 * time.Second} {
		d := p.Decision{SpotWorkers: 1}
		applyGroupResidence(run, cap, s, p.PolicyInput{}, p.RuntimeSnapshot{}, p.RiskSnapshot{}, &d, now.Add(delta))
		if delta == 0 && (d.SpotWorkers != 0 || d.OnDemandWorkers != 1) || delta > 0 && d.SpotWorkers != 1 {
			t.Fatal(d)
		}
	}
}

func TestDesaiGroupEconomicsRequiresDurableCurrentWorldAndVerifiedRecovery(t *testing.T) {
	for _, scenario := range []string{"valid", "no-record", "wrong-transition", "failed-transition", "unverified", "stale-recovery", "wrong-workload", "wrong-pod", "missing-export", "no-paused-step", "unhealthy", "stale-iteration"} {
		t.Run(scenario, func(t *testing.T) {
			run, work, _, tr, s, _, now := transitionFixture()
			tr.Object["status"] = map[string]interface{}{"phase": "Completed"}
			tr.SetCreationTimestamp(metav1.NewTime(now.Add(-400 * time.Second)))
			req := object("migration.dcnlab.com/v1alpha1", "RestoreRequest")
			req.SetNamespace("ns")
			req.SetName("t-restore")
			req.SetUID("req")
			req.SetGeneration(1)
			setOwner(req, tr)
			runtimeRef := map[string]interface{}{"name": "runtime", "uid": "rt"}
			req.Object["spec"] = map[string]interface{}{"groupRestore": map[string]interface{}{"operationUID": "transition"}, "checkpointRef": map[string]interface{}{"checkpointID": "restore-cp"}, "sourceCluster": "aws1", "targetCluster": "aws1", "trainingRuntimeRef": runtimeRef}
			req.Object["status"] = map[string]interface{}{"observedGeneration": int64(1), "phase": "Verified", "verification": map[string]interface{}{"requestUID": "req", "operation": "transition", "checkpointID": "restore-cp", "sourceCluster": "aws1", "targetCluster": "aws1", "trainingRuntimeRef": runtimeRef, "verifiedAt": stamp(now.Add(-100 * time.Second)), "sourceFenced": true, "sourceFence": map[string]interface{}{"fenced": true, "operation": "transition", "evidenceID": "receipt", "observedAt": stamp(now.Add(-200 * time.Second))}}}
			recovery := map[string]interface{}{"runUID": string(run.GetUID()), "workloadUID": string(work.GetUID()), "workloadTemplateSHA256": workloadTemplateSHA(work), "worldSize": s.WorldSize, "targetCluster": "aws1", "transitionName": "t", "transitionUID": "transition", "requestUID": "req", "observedAt": stamp(now.Add(-90 * time.Second)), "recoverySeconds": float64(310)}
			_ = unstructured.SetNestedMap(run.Object, recovery, "status", "policyRecovery")
			proof := map[string]interface{}{"commonStep": int64(10), "observedAt": stamp(now.Add(-40 * time.Second)), "checkpointID": "round-1", "worldSize": int64(1), "workloadUID": string(work.GetUID()), "memberWorkloadUID": "member", "pods": map[string]interface{}{"a-0": "pod"}}
			o := WorkloadObservation{Running: true, SelectedCluster: "aws1", MemberWorkloadUID: "member", Runtime: p.RuntimeSnapshot{WorldSize: 1, ReadyRanks: 1, GlobalStep: 20, CheckpointID: "round-1", CheckpointProgress: proof, Pods: []p.PodRuntime{{Name: "a-0", UID: "pod"}}, IterationTimeSeconds: 2, IterationObservedAt: stamp(now), IterationMethod: "optimizer-update-window-v1", IterationAggregation: "max-rank-mean", IterationRankCount: 1, IterationSamples: 5, IterationStartStep: 15, IterationEndStep: 20}}
			cp := p.NewObject("FluidCRMigration")
			cp.SetName("archive")
			cp.SetNamespace("ns")
			cp.SetUID("archive")
			cp.SetGeneration(1)
			setOwner(cp, run)
			cp.SetLabels(map[string]string{RunUIDLabel: string(run.GetUID()), p.LabelPolicyUID: string(run.GetUID()), p.LabelRole: "checkpoint-archive"})
			cp.SetAnnotations(map[string]string{"training.dcnlab.com/checkpoint-id": "round-1"})
			cp.Object["spec"] = map[string]interface{}{"workloadRef": map[string]interface{}{"apiVersion": "apps/v1", "kind": "StatefulSet", "name": work.GetName(), "uid": string(work.GetUID())}}
			sha := strings.Repeat("a", 64)
			file := map[string]interface{}{"sha256": sha, "filePath": "/checkpoint.tar", "containerName": "trainer", "durableRef": "file-store:ns/sha256/" + sha, "exportedAt": stamp(now.Add(-20 * time.Second)), "checkpointID": "round-1"}
			cp.Object["status"] = map[string]interface{}{"clusters": []interface{}{map[string]interface{}{"clusterName": "aws1", "observedGeneration": int64(1), "phase": "Completed", "completionTime": stamp(now.Add(-10 * time.Second)), "pods": []interface{}{map[string]interface{}{"podName": "a-0", "podUID": "pod", "nodeName": "node", "phase": "Resumed", "rank": int64(0), "checkpointID": "round-1", "checkpointFiles": []interface{}{file}}}}}}
			switch scenario {
			case "no-record":
				unstructured.RemoveNestedField(run.Object, "status", "policyRecovery")
			case "wrong-transition":
				tr.SetUID("wrong")
			case "failed-transition":
				tr.Object["status"] = map[string]interface{}{"phase": "Failed"}
			case "unverified":
				req.Object["status"] = map[string]interface{}{"phase": "Prepared"}
			case "stale-recovery":
				_ = unstructured.SetNestedField(run.Object, stamp(now.Add(-2*time.Hour)), "status", "policyRecovery", "observedAt")
			case "wrong-workload":
				_ = unstructured.SetNestedField(run.Object, "other", "status", "policyRecovery", "workloadUID")
			case "wrong-pod":
				o.Runtime.Pods[0].UID = "replacement"
			case "missing-export":
				delete(file, "exportedAt")
			case "no-paused-step":
				o.Runtime.CheckpointProgress = nil
			case "unhealthy":
				o.Running = false
			case "stale-iteration":
				o.Runtime.IterationObservedAt = stamp(now.Add(-time.Hour))
			}
			r := &RunReconciler{Client: frameworkClient(run, work, tr, req, cp), Now: func() time.Time { return now }}
			e, receipt := r.groupEconomics(context.Background(), run, work, s, o)
			if e.Ready != (scenario == "valid") {
				t.Fatal(e, receipt)
			}
			if e.Ready && (e.WastedSeconds != 20 || e.RecoverySeconds != 310) {
				t.Fatal(e)
			}
		})
	}
}
