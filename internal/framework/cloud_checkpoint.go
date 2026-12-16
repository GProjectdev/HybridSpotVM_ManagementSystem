package framework

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	p "github.com/GProjectdev/HybridSpotVM_ManagementSystem/internal/policy"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// selectInterval only selects the interval. The reconciler still requires
// current all-rank progress, ownership, storage isolation and no active transition.
func (r *FrameworkCheckpointReconciler) selectInterval(ctx context.Context, run, work, schedule *unstructured.Unstructured, s RunSpec, o WorkloadObservation, now time.Time) (int64, map[string]interface{}, error) {
	if err := s.Validate(); err != nil {
		return 0, nil, err
	}
	interval, err := CheckpointInterval(s.CheckpointSeconds, 0, false, false)
	if s.CheckpointMode == "Fixed" {
		return interval, map[string]interface{}{"intervalSource": "fixed-user-periodic-interval", "requestedSeconds": s.CheckpointSeconds, "safetyMaximumSeconds": int64(MaximumCheckpointSeconds), "selectedSeconds": interval}, err
	}
	if o.SelectedCluster == s.Cloud.Cluster && s.Cloud.Allowed {
		return r.cloudInterval(ctx, run, work, schedule, s, o, now)
	}
	return interval, map[string]interface{}{"intervalSource": "user-interval-on-premise", "selectedSeconds": interval}, err
}

func (r *FrameworkCheckpointReconciler) cloudInterval(ctx context.Context, run, work, schedule *unstructured.Unstructured, s RunSpec, o WorkloadObservation, now time.Time) (int64, map[string]interface{}, error) {
	cap := named("TrainingCapacity", run.GetNamespace(), initialCapacityName(run))
	if err := r.Get(ctx, key(run.GetNamespace(), cap.GetName()), cap); err != nil {
		return 0, nil, err
	}
	if !owned(cap, run) || string(cap.GetUID()) != str(run, "status", "initialCapacityUID") || str(cap, "spec", "runRef", "uid") != string(run.GetUID()) {
		return 0, nil, fmt.Errorf("current capacity identity not verified")
	}
	var cs CapacitySpec
	if decodeSpec(activeCapacityView(run, cap), &cs) != nil {
		return 0, nil, fmt.Errorf("invalid capacity")
	}
	spot := int64(0)
	for _, a := range cs.Allocations {
		if a.State == "Retire" {
			continue
		}
		if a.Market == "spot" {
			spot++
		}
	}
	cp := p.CheckpointPolicy{GroupHazard: s.ResourcePolicy.method() == p.DesaiGroupMethod, Resume: true, MinIntervalSeconds: 1, MaxIntervalSeconds: min(s.CheckpointSeconds, MaximumCheckpointSeconds)}
	reader, err := r.Members(o.SelectedCluster)
	if err != nil {
		return 0, nil, err
	}
	costs, measured, costReason := latestCheckpointCosts(ctx, reader, schedule, run, work, o, now, p.CheckpointCostMaxAge(cp))
	if measured {
		cp.MeasuredCosts = costs
	}
	meta := map[string]interface{}{"actualSpotWorkers": spot, "costSource": costReason, "costMeasured": measured}
	if measured {
		meta["measuredCosts"] = encode(costs)
	}
	if spot == 0 {
		meta["intervalSource"] = "user-interval-no-spot"
		return cp.MaxIntervalSeconds, meta, nil
	}
	riskObject := p.NewObject("SpotRiskProfile")
	err = r.Get(ctx, key(run.GetNamespace(), s.Cloud.RiskProfileRef), riskObject)
	risk := p.ReadRiskStatus(riskObject)
	at, timeErr := time.Parse(time.RFC3339Nano, risk.ObservedAt)
	// Compare profile identity with the immutable Capacity template, without
	// invoking VM policy or checking price readiness.
	var template map[string]interface{}
	templateErr := json.Unmarshal([]byte(str(cap, "status", "templateJSON")), &template)
	expected := &unstructured.Unstructured{Object: map[string]interface{}{"spec": template}}
	marketOK := templateErr == nil && risk.Provider == "AWS" && risk.Region != "" && risk.Region == str(expected, "spec", "region") && risk.AvailabilityZone != "" && risk.AvailabilityZone == str(expected, "spec", "awsConfig", "availabilityZone") && risk.InstanceType != "" && risk.InstanceType == str(expected, "spec", "instanceType")
	now = r.now()
	if err != nil || timeErr != nil || at.After(now) || !marketOK || riskObject.GetUID() == "" || !riskObject.GetDeletionTimestamp().IsZero() || !p.RiskFreshForPolicy(p.PolicyInput{}, risk, now) {
		meta["intervalSource"] = "risk-unavailable-conservative-fallback"
		meta["riskError"] = "fresh matching risk evidence unavailable; prices are independent"
		return min(int64(60), cp.MaxIntervalSeconds), meta, nil
	}
	interval, evaluated, source := p.CheckpointIntervalDecision(cp, risk, o.Runtime, spot, now)
	meta["riskEvidence"] = map[string]interface{}{"riskUID": string(riskObject.GetUID()), "riskResourceVersion": riskObject.GetResourceVersion(), "lambdaPerHour": risk.LambdaPerHour, "groupHazard": cp.GroupHazard}
	meta["intervalSource"], meta["intervalCostEvaluated"] = source, evaluated
	interval, err = CheckpointInterval(s.CheckpointSeconds, interval, true, true)
	return interval, meta, err
}
