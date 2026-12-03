package framework

import (
	"context"
	"math"
	"time"

	"github.com/GProjectdev/HybridSpotVM_ManagementSystem/internal/management"
	p "github.com/GProjectdev/HybridSpotVM_ManagementSystem/internal/policy"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// A completed, UID-bound transition plus freshly measured iteration timing and
// a durable checkpoint from the CURRENT Pod world are required. Missing data
// stays absent; it is never converted into zero loss or borrowed from a run.
func (r *RunReconciler) groupEconomics(ctx context.Context, run, work *unstructured.Unstructured, s RunSpec, o WorkloadObservation) (p.GroupEconomics, map[string]interface{}) {
	e := p.GroupEconomics{MaxAgeSeconds: s.ResourcePolicy.recoveryMaxAge()}
	proof := map[string]interface{}{"ready": false, "reason": "verified_recovery_unavailable"}
	m, ok, _ := unstructured.NestedMap(run.Object, "status", "policyRecovery")
	if !ok {
		return e, proof
	}
	u := &unstructured.Unstructured{Object: m}
	at, err := time.Parse(time.RFC3339Nano, str(u, "observedAt"))
	if err != nil || at.After(r.now()) || r.now().Sub(at).Seconds() > float64(e.MaxAgeSeconds) || str(u, "runUID") != string(run.GetUID()) || str(u, "workloadUID") != string(work.GetUID()) || str(u, "workloadTemplateSHA256") != workloadTemplateSHA(work) || str(u, "targetCluster") != o.SelectedCluster || integer(u, "worldSize") != s.WorldSize {
		return e, proof
	}
	t := named("TrainingTransition", run.GetNamespace(), str(u, "transitionName"))
	if r.Get(ctx, client.ObjectKeyFromObject(t), t) != nil || !owned(t, run) || string(t.GetUID()) != str(u, "transitionUID") || str(t, "status", "phase") != "Completed" || !t.GetDeletionTimestamp().IsZero() {
		return e, proof
	}
	req := object("migration.dcnlab.com/v1alpha1", "RestoreRequest")
	req.SetNamespace(run.GetNamespace())
	req.SetName(t.GetName() + "-restore")
	if r.Get(ctx, client.ObjectKeyFromObject(req), req) != nil || !owned(req, t) || string(req.GetUID()) != str(u, "requestUID") || management.ValidateVerifiedGroupRestore(req) != nil || str(req, "spec", "groupRestore", "operationUID") != string(t.GetUID()) {
		return e, proof
	}
	seconds, ok, _ := unstructured.NestedFloat64(m, "recoverySeconds")
	if !ok || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds <= 0 {
		return e, proof
	}
	verifiedAt, err := time.Parse(time.RFC3339Nano, str(req, "status", "verification", "verifiedAt"))
	created := t.GetCreationTimestamp().Time
	if err != nil || created.IsZero() || verifiedAt.Before(created) || verifiedAt.After(at) || math.Abs(at.Sub(created).Seconds()-seconds) > 1 || str(t, "spec", "workloadUID") != string(work.GetUID()) || str(t, "spec", "targetCluster") != o.SelectedCluster || integer(t, "spec", "worldSize") != s.WorldSize {
		return e, proof
	}
	rt := o.Runtime
	proof["reason"] = "aligned_iteration_timing_unavailable"
	iterAt, err := time.Parse(time.RFC3339Nano, rt.IterationObservedAt)
	if !o.Running || rt.WorldSize != s.WorldSize || rt.ReadyRanks != s.WorldSize || err != nil || iterAt.After(r.now()) || r.now().Sub(iterAt) > time.Minute || rt.IterationMethod != "optimizer-update-window-v1" || rt.IterationAggregation != "max-rank-mean" || rt.IterationRankCount != s.WorldSize || rt.IterationSamples <= 0 || rt.IterationEndStep-rt.IterationStartStep != rt.IterationSamples || rt.IterationEndStep > rt.GlobalStep || rt.IterationTimeSeconds <= 0 || math.IsNaN(rt.IterationTimeSeconds) || math.IsInf(rt.IterationTimeSeconds, 0) {
		return e, proof
	}
	progress := &unstructured.Unstructured{Object: rt.CheckpointProgress}
	proof["reason"] = "current_durable_progress_unavailable"
	step, found, _ := unstructured.NestedInt64(progress.Object, "commonStep")
	pausedAt, err := time.Parse(time.RFC3339Nano, str(progress, "observedAt"))
	if !found || step < 0 || step > rt.GlobalStep || err != nil || pausedAt.After(r.now()) || str(progress, "checkpointID") == "" || str(progress, "checkpointID") != rt.CheckpointID || str(progress, "workloadUID") != string(work.GetUID()) || str(progress, "memberWorkloadUID") != o.MemberWorkloadUID || integer(progress, "worldSize") != s.WorldSize {
		return e, proof
	}
	ids, _, _ := unstructured.NestedStringMap(progress.Object, "pods")
	if int64(len(ids)) != s.WorldSize || int64(len(rt.Pods)) != s.WorldSize {
		return e, proof
	}
	for _, pod := range rt.Pods {
		if pod.UID == "" || ids[pod.Name] != pod.UID {
			return e, proof
		}
	}
	archives := p.NewList("FluidCRMigration")
	if r.List(ctx, archives, client.InNamespace(run.GetNamespace()), client.MatchingLabels{RunUIDLabel: string(run.GetUID()), p.LabelRole: "checkpoint-archive"}) != nil {
		return e, proof
	}
	input := p.PolicyInput{Namespace: run.GetNamespace(), PolicyUID: run.GetUID(), SourceCluster: o.SelectedCluster, TargetWorkers: s.WorldSize, WorkloadRef: p.WorkloadRef{APIVersion: "apps/v1", Kind: "StatefulSet", Name: work.GetName(), UID: work.GetUID()}}
	for i := range archives.Items {
		cp := &archives.Items[i]
		if !owned(cp, run) || cp.GetAnnotations()["training.dcnlab.com/checkpoint-id"] != rt.CheckpointID {
			continue
		}
		pods, durableAt, err := management.ValidateGroupCheckpointEvidence(cp, input)
		if err != nil || durableAt.After(r.now()) || pausedAt.After(durableAt.Add(time.Second)) {
			continue
		}
		matched := true
		for _, raw := range pods {
			pod := raw.(map[string]interface{})
			if ids[pod["sourcePod"].(string)] != pod["sourcePodUID"] {
				matched = false
			}
		}
		if !matched {
			continue
		}
		e.Ready, e.WastedSeconds, e.RecoverySeconds = true, float64(rt.GlobalStep-step)*rt.IterationTimeSeconds, seconds
		e.ObservedAt, e.Source = stamp(at), "verified-transition-latency-and-durable-step-progress-v2"
		proof = map[string]interface{}{"ready": true, "source": e.Source, "transitionUID": string(t.GetUID()), "requestUID": string(req.GetUID()), "recoveryObservedAt": stamp(at), "recoverySeconds": seconds, "recoveryMeaning": "transition-request-to-all-rank-progress-proxy", "archiveUID": string(cp.GetUID()), "checkpointID": rt.CheckpointID, "checkpointStep": step, "currentStep": rt.GlobalStep, "iterationSeconds": rt.IterationTimeSeconds, "iterationObservedAt": rt.IterationObservedAt, "wastedSeconds": e.WastedSeconds, "durableAt": stamp(durableAt), "worldSize": s.WorldSize}
		return e, proof
	}
	return e, proof
}

// Hold starts with verified training progress, not with allocation request time.
// Whole-group return is withheld if any active OD allocation remains resident.
func applyGroupResidence(run, cap *unstructured.Unstructured, s RunSpec, in p.PolicyInput, rt p.RuntimeSnapshot, risk p.RiskSnapshot, d *p.Decision, now time.Time) {
	if s.ResourcePolicy.FixedOnDemand != nil || d.ProvisioningBlocked {
		return
	}
	active := activeAllocationNames(run, cap)
	var cs CapacitySpec
	if cap == nil || decodeSpec(cap, &cs) != nil {
		return
	}
	markets := map[string]string{}
	for _, a := range cs.Allocations {
		markets[a.Name] = a.Market
	}
	until := time.Time{}
	for _, name := range active {
		if markets[name] != "on-demand" {
			continue
		}
		start, err := time.Parse(time.RFC3339Nano, str(run, "status", "trainingStartedAt"))
		if err != nil {
			start = now
		}
		history, _, _ := unstructured.NestedMap(run.Object, "status", "verifiedTransitions")
		for _, raw := range history {
			v, ok := raw.(map[string]interface{})
			if !ok {
				continue
			}
			names, _, _ := unstructured.NestedStringSlice(v, "targetAllocations")
			at, e := time.Parse(time.RFC3339Nano, str(&unstructured.Unstructured{Object: v}, "progressObservedAt"))
			if e != nil {
				continue
			}
			for _, target := range names {
				if target == name && at.After(start) {
					start = at
				}
			}
		}
		hold := start.Add(time.Duration(s.ResourcePolicy.residenceSeconds()) * time.Second)
		if hold.After(until) {
			until = hold
		}
	}
	if until.IsZero() || !now.Before(until) {
		return
	}
	d.OnDemandHoldUntil = stamp(until)
	if d.SpotWorkers > 0 {
		d.OnDemandWorkers, d.SpotWorkers, d.Reason = s.WorldSize, 0, "group_on_demand_minimum_residency"
		d.CheckpointIntervalSeconds, d.IntervalCostEvaluated, d.IntervalSource = p.CheckpointIntervalDecision(in.Checkpoint, risk, rt, 0, now)
	}
}
