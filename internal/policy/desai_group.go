package policy

import (
	"fmt"
	"math"
	"time"
)

// DesaiGroupMethod applies equations 6/7 to one indivisible DDP recovery group.
// Lambda is a declared group proxy: neither divide by trace request size nor
// multiply it by world size. It does not certify a measured interruption hazard.
const DesaiGroupMethod = "desai-group-v2"

type GroupEconomics struct {
	Ready                          bool
	WastedSeconds, RecoverySeconds float64
	ObservedAt                     string
	MaxAgeSeconds                  int64
	Source                         string
}

type DesaiGroupDecision struct {
	ThroughputRatio         float64 `json:"throughputRatio"`
	InterruptionProbability float64 `json:"interruptionProbability"`
	ThroughputTriggered     bool    `json:"throughputTriggered"`
	CostTriggered           bool    `json:"costTriggered"`
	GroupLossUSD            float64 `json:"groupLossUSD"`
	ExpectedLossUSD         float64 `json:"expectedLossUSD"`
	OnDemandResidenceUSD    float64 `json:"onDemandResidenceUSD"`
	OnDemandSeconds         int64   `json:"onDemandSeconds"`
}

func validateDesaiGroup(in PolicyInput) error {
	if in.TargetWorkers < 1 || in.TargetWorkers > 128 || in.MinOnDemand < 0 || in.MinOnDemand > in.TargetWorkers || !finite(in.Alpha) || in.Alpha <= 0 || in.Alpha > 1 || in.ForecastSeconds < 1 || in.ForecastSeconds > 86400 || in.Economics.OnDemandDurationSeconds < 0 || in.Economics.OnDemandDurationSeconds > 86400 {
		return fmt.Errorf("invalid whole-group policy input")
	}
	return nil
}

func decideDesaiGroup(in PolicyInput, rt RuntimeSnapshot, risk RiskSnapshot, now time.Time) Decision {
	seconds := in.Economics.OnDemandDurationSeconds
	if seconds == 0 {
		seconds = 3600
	}
	x := risk.LambdaPerHour * float64(in.ForecastSeconds) / 3600
	g := &DesaiGroupDecision{ThroughputRatio: math.Exp(-x), InterruptionProbability: -math.Expm1(-x), OnDemandSeconds: seconds}
	g.ThroughputTriggered = g.ThroughputRatio < in.Alpha
	d := Decision{DesiredWorkers: in.TargetWorkers, Alpha: in.Alpha, ForecastHorizonSeconds: in.ForecastSeconds, LambdaPerHour: risk.LambdaPerHour,
		VMPolicySource: "desai-equations-6-7-indivisible-group-v2", VMPolicyStage: "ThroughputOnlyBootstrap", DecisionStage: "ThroughputOnlyBootstrap", Reason: "group_throughput_all_spot", DesaiGroup: g}
	if !finite(risk.SpotPricePerHour) || risk.SpotPricePerHour <= 0 || !finite(risk.OnDemandPricePerHour) || risk.OnDemandPricePerHour <= 0 {
		d.ProvisioningBlocked, d.Reason = true, "prices_unavailable"
		return d
	}
	d.PriceEvaluated = true
	n := float64(in.TargetWorkers)
	g.OnDemandResidenceUSD = n * risk.OnDemandPricePerHour * float64(seconds) / 3600
	e := in.GroupEconomics
	at, err := time.Parse(time.RFC3339Nano, e.ObservedAt)
	maxAge := e.MaxAgeSeconds
	if maxAge == 0 {
		maxAge = 3600
	}
	if e.Ready && e.Source != "" && err == nil && maxAge > 0 && !at.After(now) && now.Sub(at).Seconds() <= float64(maxAge) && finite(e.WastedSeconds) && e.WastedSeconds >= 0 && finite(e.RecoverySeconds) && e.RecoverySeconds > 0 {
		g.GroupLossUSD = n * (e.WastedSeconds*risk.SpotPricePerHour + e.RecoverySeconds*risk.OnDemandPricePerHour) / 3600
		g.ExpectedLossUSD = g.InterruptionProbability * g.GroupLossUSD
		if finite(g.GroupLossUSD) && finite(g.ExpectedLossUSD) && finite(g.OnDemandResidenceUSD) {
			d.CostEvaluated, d.EconomicsSource = true, e.Source
			d.VMPolicyStage, d.DecisionStage = "MeasuredGroupLossAndThroughput", "MeasuredGroupLossAndThroughput"
			g.CostTriggered = g.ExpectedLossUSD > g.OnDemandResidenceUSD
		}
	}
	d.SpotWorkers = in.TargetWorkers
	if g.ThroughputTriggered {
		d.SpotWorkers, d.Reason = 0, "group_throughput_below_alpha"
	}
	if g.CostTriggered {
		d.SpotWorkers, d.Reason = 0, "group_expected_loss_exceeds_od_residence"
	}
	if risk.SpotPricePerHour >= risk.OnDemandPricePerHour {
		d.SpotWorkers, d.Reason = 0, "spot_price_not_cheaper"
	}
	// A mandatory OD floor implies all OD for an indivisible group. Explicit
	// fixed composition remains an operator override, not an algorithmic mixture.
	if in.MinOnDemand > 0 {
		d.SpotWorkers, d.Reason = 0, "group_required_od_floor"
	}
	if in.FixedOnDemand != nil {
		d.SpotWorkers = in.TargetWorkers - *in.FixedOnDemand
		d.Reason, d.VMPolicyStage = "fixed_worker_composition", "StaticCompositionControl"
	}
	d.OnDemandWorkers = in.TargetWorkers - d.SpotWorkers
	in.Checkpoint.GroupHazard = true
	d.CheckpointIntervalSeconds, d.IntervalCostEvaluated, d.IntervalSource = CheckpointIntervalDecision(in.Checkpoint, risk, rt, d.SpotWorkers, now)
	return d
}
